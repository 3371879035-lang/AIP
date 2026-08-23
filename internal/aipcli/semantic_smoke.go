package aipcli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/fileadvisorfixture"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/native"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/config"
	"reasonix/internal/control"
	"reasonix/internal/event"
)

const semanticExperimentVersion = "aip.semantic-experiment/v1"

type semanticSmokeOptions struct {
	profile  fileadvisorfixture.Profile
	worker   string
	model    string
	budget   contract.Money
	aiderBin string
}

type semanticModelIdentity struct {
	Provider string
	Model    string
	Endpoint string
}

func semanticModelIdentityFromConfig(cfg *config.Config, modelRef string) (semanticModelIdentity, error) {
	return configuredModelIdentity(cfg, modelRef, "semantic-smoke")
}

func configuredModelIdentity(cfg *config.Config, modelRef, caller string) (semanticModelIdentity, error) {
	if cfg == nil {
		return semanticModelIdentity{}, fmt.Errorf("%s model identity requires Reasonix config", caller)
	}
	entry, ok := cfg.ResolveModel(strings.TrimSpace(modelRef))
	if !ok {
		return semanticModelIdentity{}, fmt.Errorf("%s model %q is not configured", caller, modelRef)
	}
	endpoint := strings.TrimSpace(entry.ChatURL)
	if endpoint == "" {
		endpoint = strings.TrimSpace(entry.BaseURL)
	}
	return semanticModelIdentity{Provider: entry.Name, Model: entry.Model, Endpoint: endpoint}, nil
}

type semanticExperimentSummary struct {
	Version            string                     `json:"version"`
	CaseID             string                     `json:"case_id"`
	Profile            fileadvisorfixture.Profile `json:"profile"`
	Worker             string                     `json:"worker"`
	Model              string                     `json:"model,omitempty"`
	Budget             contract.Money             `json:"budget"`
	Request            string                     `json:"request"`
	SourceRoot         string                     `json:"source_root"`
	SourceBeforeSHA256 string                     `json:"source_before_sha256"`
	SourceAfterSHA256  string                     `json:"source_after_sha256"`
	SourceModified     bool                       `json:"source_modified"`
	RunID              string                     `json:"run_id,omitempty"`
	State              contract.State             `json:"state"`
	Stage              string                     `json:"stage,omitempty"`
	StopReason         string                     `json:"stop_reason,omitempty"`
	RunError           string                     `json:"run_error,omitempty"`
	SessionDir         string                     `json:"session_dir,omitempty"`
	SemanticSHA256     string                     `json:"semantic_sha256,omitempty"`
	AuditSHA256        string                     `json:"audit_sha256,omitempty"`
	GraphSHA256        string                     `json:"graph_sha256,omitempty"`
	CoverageSHA256     string                     `json:"coverage_sha256,omitempty"`
	FrozenTaskSHA256   string                     `json:"frozen_task_sha256,omitempty"`
	EvidenceFiles      []string                   `json:"evidence_files,omitempty"`
	ModelCalls         adapter.ModelCallManifest  `json:"model_calls"`
	StartedAt          string                     `json:"started_at"`
	FinishedAt         string                     `json:"finished_at"`
	PriorArt           string                     `json:"prior_art"`
}

func parseSemanticSmokeOptions(args []string, stderr io.Writer) (semanticSmokeOptions, int) {
	caseArg := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		caseArg = strings.ToLower(strings.TrimSpace(args[0]))
		args = args[1:]
	}
	fs := flag.NewFlagSet("aip-reasonix semantic-smoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	profile := fs.String("profile", string(fileadvisorfixture.Guided), "expert, guided, or foundational")
	worker := fs.String("worker", "mock", "mock, reasonix, or aider")
	model := fs.String("model", "deepseek-v4-flash", "configured Reasonix model")
	budgetCNY := fs.Float64("budget-cny", 1.0, "whole-session budget in CNY")
	aiderBin := fs.String("aider-bin", "", "pinned Aider v0.86.0 executable")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(stderr, "usage: aip-reasonix semantic-smoke file-advisor --profile expert|guided|foundational")
		return semanticSmokeOptions{}, 2
	}
	if caseArg == "" && fs.NArg() == 1 {
		caseArg = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}
	selectedProfile := fileadvisorfixture.Profile(strings.ToLower(strings.TrimSpace(*profile)))
	validProfile := selectedProfile == fileadvisorfixture.Expert || selectedProfile == fileadvisorfixture.Guided || selectedProfile == fileadvisorfixture.Foundational
	validWorker := *worker == "mock" || *worker == "reasonix" || *worker == "aider"
	if fs.NArg() > 1 || caseArg != "file-advisor" || !validProfile || !validWorker || *budgetCNY <= 0 {
		fmt.Fprintln(stderr, "semantic-smoke requires file-advisor, a valid profile/worker, and a positive CNY budget")
		return semanticSmokeOptions{}, 2
	}
	return semanticSmokeOptions{
		profile: selectedProfile, worker: *worker, model: strings.TrimSpace(*model),
		budget: contract.Money{Amount: *budgetCNY, Currency: "CNY"}, aiderBin: strings.TrimSpace(*aiderBin),
	}, 0
}

func runSemanticSmoke(ctx context.Context, home string, options semanticSmokeOptions, streams IO) int {
	started := time.Now().UTC()
	experimentRoot := semanticExperimentRoot(home, started, options.profile, options.worker, randomNonce())
	sourceRoot := filepath.Join(experimentRoot, "src")
	descriptor, err := fileadvisorfixture.Write(sourceRoot, options.profile)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix semantic-smoke:", err)
		return 1
	}
	before, err := aipruntime.SnapshotProject(sourceRoot, nil)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix semantic-smoke:", err)
		return 1
	}

	var factory adapter.ControllerFactory
	var scripted *fileadvisorfixture.ScriptedProvider
	modelIdentity := semanticModelIdentity{Model: options.model}
	if options.worker == "mock" {
		factory, scripted = fileadvisorfixture.NewScriptedFactory(descriptor)
	} else {
		factory = diagnosticAIPFactory{}
		cfg, configErr := config.LoadForRootReadOnly(sourceRoot)
		if configErr != nil {
			fmt.Fprintln(streams.Err, "aip-reasonix semantic-smoke:", configErr)
			return 1
		}
		modelIdentity, err = semanticModelIdentityFromConfig(cfg, options.model)
		if err != nil {
			fmt.Fprintln(streams.Err, "aip-reasonix semantic-smoke:", err)
			return 1
		}
	}
	runtimeWorker := options.worker
	if runtimeWorker == "mock" {
		runtimeWorker = "reasonix"
	}
	coordinator := &native.Coordinator{
		Factory: factory, ProjectRoot: sourceRoot, SessionDir: filepath.Join(experimentRoot, "s"),
		Budget: options.budget, MaxModelCalls: 24, MaxSteps: 16,
		Model: modelIdentity.Model, Provider: modelIdentity.Provider, Endpoint: modelIdentity.Endpoint,
		WorkerKind: runtimeWorker, ToolchainsDir: discoverToolchainsDir(), AiderBin: options.aiderBin, AiderModel: "deepseek/deepseek-v4-flash",
	}
	if scripted != nil {
		coordinator.SyntheticProvider = scripted.Name()
	}
	parentSession := filepath.Join(experimentRoot, "p.jsonl")
	runErr := coordinator.Run(ctx, control.AIPRunRequest{
		RawInput: descriptor.Request, WorkspaceRoot: sourceRoot, SessionPath: parentSession,
		Interactive: true, Ask: semanticExperimentAsk,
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
	compiled := readSemanticCompileResult(sessionDir)
	graphInstance := readSemanticGraphInstance(sessionDir)
	summary := semanticExperimentSummary{
		Version: semanticExperimentVersion, CaseID: "json-file-advisor", Profile: options.profile,
		Worker: options.worker, Model: modelIdentity.Model, Budget: options.budget, Request: descriptor.Request,
		SourceRoot: sourceRoot, SourceBeforeSHA256: before.SHA256, SourceAfterSHA256: after.SHA256,
		SourceModified: before.SHA256 != after.SHA256, RunID: status.RunID, State: status.State,
		Stage: status.Stage, StopReason: status.StopReason, SessionDir: sessionDir,
		SemanticSHA256: compiled.SemanticSHA256, AuditSHA256: compiled.AuditSHA256,
		GraphSHA256: compiled.GraphSHA256, CoverageSHA256: compiled.CoverageSHA256,
		FrozenTaskSHA256: graphInstance.FrozenTaskHash,
		EvidenceFiles:    listEvidenceFiles(sessionDir), ModelCalls: readModelCallManifest(sessionDir),
		StartedAt: started.Format(time.RFC3339Nano), FinishedAt: time.Now().UTC().Format(time.RFC3339Nano),
		PriorArt: "controlled semantic regression; no dependency or architecture decision introduced",
	}
	if runErr != nil {
		summary.RunError = runErr.Error()
	}
	summaryPath := filepath.Join(experimentRoot, "experiment-summary.json")
	if err := writeJSONFile(summaryPath, summary); err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix semantic-smoke:", err)
		return 1
	}

	fmt.Fprintf(streams.Out, "AIP semantic experiment: %s\nProfile: %s\nState: %s\nFrozen task hash: %s\nSemantic hash: %s\nAudit hash: %s\nSource project modified: %t\nArtifacts: %s\n",
		status.RunID, options.profile, status.State, summary.FrozenTaskSHA256, summary.SemanticSHA256, summary.AuditSHA256, summary.SourceModified, experimentRoot)
	if runErr != nil || status.State != contract.StateReady || summary.SourceModified || summary.FrozenTaskSHA256 == "" || summary.SemanticSHA256 == "" || summary.GraphSHA256 == "" {
		if runErr != nil {
			fmt.Fprintln(streams.Err, "AIP semantic experiment stopped:", runErr)
		} else {
			fmt.Fprintln(streams.Err, "AIP semantic experiment did not produce a verified canonical program; see", summaryPath)
		}
		return 1
	}
	return 0
}

func semanticExperimentRoot(home string, started time.Time, profile fileadvisorfixture.Profile, worker, nonce string) string {
	profileCode := map[fileadvisorfixture.Profile]string{
		fileadvisorfixture.Expert: "e", fileadvisorfixture.Guided: "g", fileadvisorfixture.Foundational: "f",
	}[profile]
	workerCode := map[string]string{"mock": "m", "reasonix": "r", "aider": "a"}[worker]
	if profileCode == "" {
		profileCode = "x"
	}
	if workerCode == "" {
		workerCode = "x"
	}
	if len(nonce) > 8 {
		nonce = nonce[:8]
	}
	return filepath.Join(home, "sx", started.UTC().Format("20060102T150405")+"-"+profileCode+workerCode+"-"+nonce)
}

func semanticExperimentAsk(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
	answers := make([]event.AskAnswer, 0, len(questions))
	for _, question := range questions {
		selected := ""
		switch question.ID {
		case "unknown-visible-outcome":
			selected = "For each supplied JSON metadata record, return a new advice dictionary with category, age_days, unused_days, unused_explanation, suggested_directory, recommendation, and actions_performed. Categories are documents, images, model-artifacts, datasets, and other. Keep, archive, and review are the only recommendations; actions_performed is always an empty list."
		case "unknown-boundary":
			selected = "Only a provided in-memory JSON record; no real files, recursive scan, UI, watcher, deletion, or movement. Classify .pdf/.doc/.docx/.txt/.md as documents; .png/.jpg/.jpeg/.webp as images; .pt/.pth/.ckpt/.safetensors/.onnx as model-artifacts; .csv/.json/.jsonl/.parquet as datasets; and every other suffix as other. Missing path or created_on, invalid dates, or missing last_opened_on require review; missing last_opened_on returns unused_days as null and explains manual review. Important records or records unused for fewer than 30 days are keep; records unused for 365 days or more are archive; other valid records are review."
		case "unknown-privacy":
			selected = "Read only the fictitious record passed to advise; persist nothing and perform no external access."
		case "unknown-reversibility":
			selected = "Return advice only; never execute file changes."
		case "unknown-acceptance":
			selected = "Pytest must cover an old document archived, a recent model artifact kept, an old important file kept, and a record without last_opened_on reviewed, while the supplied record and source fixture remain unchanged."
		default:
			if len(question.Options) > 0 {
				selected = question.Options[0].Label
			}
		}
		if selected == "" {
			return nil, fmt.Errorf("semantic experiment has no deterministic answer for %q", question.ID)
		}
		answers = append(answers, event.AskAnswer{QuestionID: question.ID, Selected: []string{selected}})
	}
	return answers, nil
}

func readSemanticCompileResult(sessionDir string) semantic.CompileResult {
	if strings.TrimSpace(sessionDir) == "" {
		return semantic.CompileResult{}
	}
	data, err := os.ReadFile(filepath.Join(sessionDir, "program-compile-manifest.json"))
	if err != nil {
		return semantic.CompileResult{}
	}
	var result semantic.CompileResult
	_ = json.Unmarshal(data, &result)
	return result
}

func readSemanticGraphInstance(sessionDir string) graph.GraphInstance {
	if strings.TrimSpace(sessionDir) == "" {
		return graph.GraphInstance{}
	}
	data, err := os.ReadFile(filepath.Join(sessionDir, "graph-state.json"))
	if err != nil {
		return graph.GraphInstance{}
	}
	var instance graph.GraphInstance
	_ = json.Unmarshal(data, &instance)
	return instance
}
