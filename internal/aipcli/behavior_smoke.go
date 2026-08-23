package aipcli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/behaviorfixture"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/native"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/config"
	"reasonix/internal/control"
)

const behaviorExperimentVersion = "aip.behavior-experiment/v1"

type behaviorSmokeOptions struct {
	kind          behaviorfixture.Kind
	worker        string
	model         string
	budget        contract.Money
	toolchainsDir string
}

func behaviorModelIdentityFromConfig(cfg *config.Config, options behaviorSmokeOptions) (semanticModelIdentity, error) {
	if options.worker == "mock" {
		return semanticModelIdentity{Model: strings.TrimSpace(options.model)}, nil
	}
	return configuredModelIdentity(cfg, options.model, "behavior-smoke")
}

type behaviorExperimentSummary struct {
	Version            string                    `json:"version"`
	Kind               behaviorfixture.Kind      `json:"kind"`
	Worker             string                    `json:"worker"`
	Model              string                    `json:"model,omitempty"`
	Budget             contract.Money            `json:"budget"`
	Request            string                    `json:"request"`
	SourceRoot         string                    `json:"source_root"`
	SourceBeforeSHA256 string                    `json:"source_before_sha256"`
	SourceAfterSHA256  string                    `json:"source_after_sha256"`
	SourceModified     bool                      `json:"source_modified"`
	RunID              string                    `json:"run_id,omitempty"`
	State              contract.State            `json:"state"`
	Stage              string                    `json:"stage,omitempty"`
	StopReason         string                    `json:"stop_reason,omitempty"`
	RunError           string                    `json:"run_error,omitempty"`
	SessionDir         string                    `json:"session_dir,omitempty"`
	EvidenceFiles      []string                  `json:"evidence_files,omitempty"`
	ModelCalls         adapter.ModelCallManifest `json:"model_calls"`
	StartedAt          string                    `json:"started_at"`
	FinishedAt         string                    `json:"finished_at"`
	PriorArt           string                    `json:"prior_art"`
}

func parseBehaviorSmokeOptions(args []string, stderr io.Writer) (behaviorSmokeOptions, int) {
	caseArg := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		caseArg = strings.ToLower(strings.TrimSpace(args[0]))
		args = args[1:]
	}
	fs := flag.NewFlagSet("aip-reasonix behavior-smoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	worker := fs.String("worker", "mock", "mock or reasonix")
	model := fs.String("model", "deepseek-v4-flash", "configured Reasonix model")
	budgetCNY := fs.Float64("budget-cny", 1.0, "whole-session budget in CNY")
	toolchainsDir := fs.String("toolchains-dir", "", "pinned observer toolchains directory")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(stderr, "usage: aip-reasonix behavior-smoke <web|windows> [--worker mock|reasonix]")
		return behaviorSmokeOptions{}, 2
	}
	if caseArg == "" && fs.NArg() == 1 {
		caseArg = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}
	if fs.NArg() > 1 || caseArg != string(behaviorfixture.Web) && caseArg != string(behaviorfixture.Windows) {
		fmt.Fprintln(stderr, "behavior-smoke supports only web and windows")
		return behaviorSmokeOptions{}, 2
	}
	if *worker != "mock" && *worker != "reasonix" || *budgetCNY <= 0 {
		fmt.Fprintln(stderr, "behavior-smoke requires worker mock|reasonix and a positive CNY budget")
		return behaviorSmokeOptions{}, 2
	}
	return behaviorSmokeOptions{
		kind: behaviorfixture.Kind(caseArg), worker: *worker, model: strings.TrimSpace(*model),
		budget: contract.Money{Amount: *budgetCNY, Currency: "CNY"}, toolchainsDir: strings.TrimSpace(*toolchainsDir),
	}, 0
}

func runBehaviorSmoke(ctx context.Context, home string, options behaviorSmokeOptions, streams IO) int {
	started := time.Now().UTC()
	experimentRoot := behaviorExperimentRoot(home, started, options.kind, options.worker, randomNonce())
	sourceRoot := filepath.Join(experimentRoot, "source")
	if err := os.MkdirAll(sourceRoot, 0o700); err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix behavior-smoke:", err)
		return 1
	}
	port := 0
	if options.kind == behaviorfixture.Web {
		var err error
		port, err = freeLoopbackPort()
		if err != nil {
			fmt.Fprintln(streams.Err, "aip-reasonix behavior-smoke:", err)
			return 1
		}
	}
	descriptor, err := behaviorfixture.Write(sourceRoot, options.kind, port)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix behavior-smoke:", err)
		return 1
	}
	before, err := aipruntime.SnapshotProject(sourceRoot, nil)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix behavior-smoke:", err)
		return 1
	}
	var cfg *config.Config
	if options.worker != "mock" {
		cfg, err = config.LoadForRootReadOnly(sourceRoot)
		if err != nil {
			fmt.Fprintln(streams.Err, "aip-reasonix behavior-smoke:", err)
			return 1
		}
	}
	modelIdentity, err := behaviorModelIdentityFromConfig(cfg, options)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix behavior-smoke:", err)
		return 1
	}

	var factory adapter.ControllerFactory
	var scripted *behaviorfixture.ScriptedProvider
	if options.worker == "mock" {
		factory, scripted = behaviorfixture.NewScriptedFactory(descriptor)
	} else {
		factory = diagnosticAIPFactory{}
	}
	toolchainsDir := options.toolchainsDir
	if toolchainsDir == "" {
		toolchainsDir = discoverToolchainsDir()
	}
	coordinator := &native.Coordinator{
		Factory: factory, ProjectRoot: sourceRoot, SessionDir: filepath.Join(experimentRoot, "sessions"),
		Budget: options.budget, MaxModelCalls: 16, MaxSteps: 16,
		Model: modelIdentity.Model, Provider: modelIdentity.Provider, Endpoint: modelIdentity.Endpoint,
		WorkerKind: "reasonix", ToolchainsDir: toolchainsDir,
	}
	if scripted != nil {
		coordinator.SyntheticProvider = scripted.Name()
	}
	parentSession := filepath.Join(experimentRoot, "diagnostic-parent.jsonl")
	runErr := coordinator.Run(ctx, control.AIPRunRequest{
		RawInput: descriptor.Request, WorkspaceRoot: sourceRoot, SessionPath: parentSession, Interactive: false,
	})
	status := coordinator.Status()
	after, snapshotErr := aipruntime.SnapshotProject(sourceRoot, nil)
	if snapshotErr != nil && runErr == nil {
		runErr = snapshotErr
	}
	if after.SHA256 != "" {
		if integrityErr := requireUnchangedSource(before.SHA256, after.SHA256); integrityErr != nil && runErr == nil {
			runErr = integrityErr
		}
	}
	if scripted != nil {
		_ = writeJSONFile(filepath.Join(experimentRoot, "scripted-role-prompts.json"), scripted.Prompts())
	}

	sessionDir := findSessionDir(experimentRoot, status.RunID)
	manifest := readModelCallManifest(sessionDir)
	summary := behaviorExperimentSummary{
		Version: behaviorExperimentVersion, Kind: options.kind, Worker: options.worker, Model: modelIdentity.Model,
		Budget: options.budget, Request: descriptor.Request, SourceRoot: sourceRoot,
		SourceBeforeSHA256: before.SHA256, SourceAfterSHA256: after.SHA256,
		SourceModified: before.SHA256 != after.SHA256, RunID: status.RunID, State: status.State,
		Stage: status.Stage, StopReason: status.StopReason, SessionDir: sessionDir,
		EvidenceFiles: listEvidenceFiles(sessionDir), ModelCalls: manifest,
		StartedAt: started.Format(time.RFC3339Nano), FinishedAt: time.Now().UTC().Format(time.RFC3339Nano),
		PriorArt: "controlled regression experiment; external search skipped because no architecture or dependency decision was introduced",
	}
	if runErr != nil {
		summary.RunError = runErr.Error()
	}
	summaryPath := filepath.Join(experimentRoot, "experiment-summary.json")
	if err := writeJSONFile(summaryPath, summary); err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix behavior-smoke:", err)
		return 1
	}

	fmt.Fprintf(streams.Out, "AIP behavior experiment: %s\nState: %s\nStage: %s\nSource project modified: %t\nArtifacts: %s\n", status.RunID, status.State, status.Stage, summary.SourceModified, experimentRoot)
	if runErr != nil || status.State != contract.StateReady || summary.SourceModified {
		if runErr != nil {
			fmt.Fprintln(streams.Err, "AIP behavior experiment stopped:", runErr)
		} else {
			fmt.Fprintln(streams.Err, "AIP behavior experiment did not reach ready; see", summaryPath)
		}
		return 1
	}
	return 0
}

func behaviorExperimentRoot(home string, started time.Time, kind behaviorfixture.Kind, worker, nonce string) string {
	kindCode := map[behaviorfixture.Kind]string{behaviorfixture.Web: "w", behaviorfixture.Windows: "n"}[kind]
	workerCode := map[string]string{"mock": "m", "reasonix": "r"}[worker]
	if kindCode == "" {
		kindCode = "x"
	}
	if workerCode == "" {
		workerCode = "x"
	}
	if len(nonce) > 8 {
		nonce = nonce[:8]
	}
	return filepath.Join(home, "bx", started.UTC().Format("20060102T150405")+"-"+kindCode+workerCode+"-"+nonce)
}

func requireUnchangedSource(before, after string) error {
	if strings.TrimSpace(before) == "" || strings.TrimSpace(after) == "" {
		return errors.New("behavior experiment source snapshot is incomplete")
	}
	if before != after {
		return errors.New("behavior experiment modified its source fixture before acceptance")
	}
	return nil
}

func freeLoopbackPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok || address.Port < 1024 {
		return 0, errors.New("could not allocate a non-privileged loopback port")
	}
	return address.Port, nil
}

func discoverToolchainsDir() string {
	if value := strings.TrimSpace(os.Getenv("AIP_TOOLCHAINS_HOME")); value != "" {
		return value
	}
	starts := []string{}
	if cwd, err := os.Getwd(); err == nil {
		starts = append(starts, cwd)
	}
	if executable, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(executable))
	}
	// Test binaries and packaged Desktop launches can start outside the source
	// tree. The compiled source location gives development builds a stable
	// final anchor without permitting a fallback to an arbitrary PATH Python.
	if _, source, _, ok := runtime.Caller(0); ok {
		starts = append(starts, filepath.Dir(source))
	}
	fallback := ""
	for _, start := range starts {
		current := filepath.Clean(start)
		for depth := 0; depth < 6; depth++ {
			candidate := filepath.Join(current, ".toolchains")
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				if hasManagedPythonToolchain(candidate) {
					return candidate
				}
				if fallback == "" {
					fallback = candidate
				}
			}
			parent := filepath.Dir(current)
			if parent == current {
				break
			}
			current = parent
		}
	}
	return fallback
}

func hasManagedPythonToolchain(root string) bool {
	name := "python"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	matches, err := filepath.Glob(filepath.Join(root, "python-*-standalone", "python", name))
	if err != nil {
		return false
	}
	for _, match := range matches {
		if info, statErr := os.Stat(match); statErr == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func findSessionDir(root, runID string) string {
	if strings.TrimSpace(runID) == "" {
		return ""
	}
	var found string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || found != "" {
			return err
		}
		if entry.IsDir() && entry.Name() == runID {
			found = path
			return filepath.SkipDir
		}
		return nil
	})
	return found
}

func listEvidenceFiles(root string) []string {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	var files []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr == nil {
			files = append(files, filepath.ToSlash(relative))
		}
		return nil
	})
	sort.Strings(files)
	return files
}

func readModelCallManifest(sessionDir string) adapter.ModelCallManifest {
	manifest := adapter.ModelCallManifest{Version: "aip.model-calls/v1", Honest: true}
	if sessionDir == "" {
		return manifest
	}
	data, err := os.ReadFile(filepath.Join(sessionDir, "model-calls.json"))
	if err == nil {
		_ = json.Unmarshal(data, &manifest)
	}
	return manifest
}

func writeJSONFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
