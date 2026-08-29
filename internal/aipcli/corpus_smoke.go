//go:build aipdev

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
	"reasonix/internal/aip/corpusfixture"
	"reasonix/internal/aip/native"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/selfhostfixture"
	"reasonix/internal/config"
	"reasonix/internal/control"
)

const corpusExperimentVersion = "aip.corpus-experiment/v1"

type corpusSmokeOptions struct {
	caseID        string
	worker        string
	model         string
	budget        contract.Money
	aiderBin      string
	frozenSupport bool
}

type recordedScriptedProvider interface {
	Name() string
	Prompts() []string
}

type materializedCorpusCase struct {
	ID                 string
	Request            string
	DevelopmentOnly    bool
	ExternalEvidence   bool
	UpstreamRepository string
	UpstreamCommit     string
	License            string
	SourceSHA256       string
	UpstreamTestSHA256 string
	LicenseSHA256      string
	PriorArt           string
	NewScriptedFactory func() (adapter.ControllerFactory, recordedScriptedProvider)
}

func corpusModelIdentityFromConfig(cfg *config.Config, options corpusSmokeOptions) (semanticModelIdentity, error) {
	if options.worker == "mock" {
		return semanticModelIdentity{Model: strings.TrimSpace(options.model)}, nil
	}
	return configuredModelIdentity(cfg, options.model, "corpus-smoke")
}

type corpusExperimentSummary struct {
	Version            string                     `json:"version"`
	CaseID             string                     `json:"case_id"`
	DevelopmentOnly    bool                       `json:"development_only"`
	ExternalEvidence   bool                       `json:"external_evidence"`
	Worker             string                     `json:"worker"`
	Model              string                     `json:"model"`
	Budget             contract.Money             `json:"budget"`
	Request            string                     `json:"request"`
	UpstreamRepository string                     `json:"upstream_repository,omitempty"`
	UpstreamCommit     string                     `json:"upstream_commit,omitempty"`
	License            string                     `json:"license,omitempty"`
	SourceSHA256       string                     `json:"source_sha256,omitempty"`
	UpstreamTestSHA256 string                     `json:"upstream_test_sha256,omitempty"`
	LicenseSHA256      string                     `json:"license_sha256,omitempty"`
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
	EvidenceFiles      []string                   `json:"evidence_files,omitempty"`
	ModelCalls         adapter.ModelCallManifest  `json:"model_calls"`
	WorkerRun          contract.WorkerRunManifest `json:"worker_run"`
	StartedAt          string                     `json:"started_at"`
	FinishedAt         string                     `json:"finished_at"`
	PriorArt           string                     `json:"prior_art"`
	SupportRoles       string                     `json:"support_roles"`
}

func parseCorpusSmokeOptions(args []string, stderr io.Writer) (corpusSmokeOptions, int) {
	caseArg := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		caseArg, args = strings.TrimSpace(args[0]), args[1:]
	}
	fs := flag.NewFlagSet("aip corpus-smoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	worker := fs.String("worker", "mock", "mock, reasonix, or aider")
	model := fs.String("model", "deepseek-v4-flash", "configured AIP model")
	budgetCNY := fs.Float64("budget-cny", 0.30, "whole-session budget in CNY")
	aiderBin := fs.String("aider-bin", "", "pinned Aider v0.86.0 executable")
	frozenSupport := fs.Bool("frozen-support", false, "freeze semantic and acceptance support roles for paired worker comparison")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(stderr, "usage: aip corpus-smoke <case-id> --worker mock|reasonix|aider")
		return corpusSmokeOptions{}, 2
	}
	validPositionals := true
	if caseArg == "" {
		validPositionals = fs.NArg() == 1
		if validPositionals {
			caseArg = strings.TrimSpace(fs.Arg(0))
		}
	} else {
		validPositionals = fs.NArg() == 0
	}
	caseID := caseArg
	validCase := caseID == string(corpusfixture.CSRF) || caseID == string(corpusfixture.Quiver) || caseID == selfhostfixture.CaseID
	validWorker := *worker == "mock" || *worker == "reasonix" || *worker == "aider"
	if !validPositionals || !validCase || !validWorker || *budgetCNY <= 0 {
		fmt.Fprintln(stderr, "corpus-smoke requires a fixed case ID, valid worker, and positive CNY budget")
		return corpusSmokeOptions{}, 2
	}
	return corpusSmokeOptions{
		caseID: caseID, worker: *worker, model: strings.TrimSpace(*model),
		budget: contract.Money{Amount: *budgetCNY, Currency: "CNY"}, aiderBin: strings.TrimSpace(*aiderBin),
		frozenSupport: *frozenSupport,
	}, 0
}

func runCorpusSmoke(ctx context.Context, home string, options corpusSmokeOptions, streams IO) int {
	started := time.Now().UTC()
	experimentRoot := corpusExperimentRoot(home, started, options.caseID, options.worker, randomNonce())
	sourceRoot := filepath.Join(experimentRoot, "src")
	descriptor, err := materializeCorpusCase(sourceRoot, options.caseID)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip corpus-smoke:", err)
		return 1
	}
	before, err := aipruntime.SnapshotProject(sourceRoot, nil)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip corpus-smoke:", err)
		return 1
	}
	var cfg *config.Config
	if options.worker != "mock" {
		cfg, err = config.LoadForRootReadOnly(sourceRoot)
		if err != nil {
			fmt.Fprintln(streams.Err, "aip corpus-smoke:", err)
			return 1
		}
	}
	modelIdentity, err := corpusModelIdentityFromConfig(cfg, options)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip corpus-smoke:", err)
		return 1
	}

	var factory adapter.ControllerFactory
	var scripted recordedScriptedProvider
	if options.worker == "mock" || options.frozenSupport {
		factory, scripted = descriptor.NewScriptedFactory()
	}
	if options.worker != "mock" && options.frozenSupport {
		factory = pairedCorpusFactory{semantic: factory, runtime: diagnosticAIPFactory{}}
	} else if options.worker != "mock" {
		factory = diagnosticAIPFactory{}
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
	if scripted != nil && options.worker == "mock" {
		coordinator.SyntheticProvider = scripted.Name()
	}
	parentSession := filepath.Join(experimentRoot, "p.jsonl")
	runErr := coordinator.Run(ctx, control.AIPRunRequest{
		RawInput: descriptor.Request, WorkspaceRoot: sourceRoot, SessionPath: parentSession,
		Interactive: true, Ask: semanticExperimentAsk,
		Runtime: newDiagnosticRuntimePort(factory, modelIdentity.Model, parentSession, coordinator.MaxSteps),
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
	summary := corpusExperimentSummary{
		Version: corpusExperimentVersion, CaseID: descriptor.ID, DevelopmentOnly: descriptor.DevelopmentOnly,
		ExternalEvidence: descriptor.ExternalEvidence, Worker: options.worker, Model: modelIdentity.Model,
		Budget: options.budget, Request: descriptor.Request, UpstreamRepository: descriptor.UpstreamRepository,
		UpstreamCommit: descriptor.UpstreamCommit, License: descriptor.License, SourceSHA256: descriptor.SourceSHA256,
		UpstreamTestSHA256: descriptor.UpstreamTestSHA256, LicenseSHA256: descriptor.LicenseSHA256,
		SourceRoot: sourceRoot, SourceBeforeSHA256: before.SHA256, SourceAfterSHA256: after.SHA256,
		SourceModified: before.SHA256 != after.SHA256, RunID: status.RunID, State: status.State,
		Stage: status.Stage, StopReason: status.StopReason, SessionDir: sessionDir,
		SemanticSHA256: compiled.SemanticSHA256, AuditSHA256: compiled.AuditSHA256,
		GraphSHA256: compiled.GraphSHA256, CoverageSHA256: compiled.CoverageSHA256,
		EvidenceFiles: listEvidenceFiles(sessionDir), ModelCalls: readModelCallManifest(sessionDir),
		WorkerRun: readWorkerRunManifest(sessionDir), StartedAt: started.Format(time.RFC3339Nano),
		FinishedAt: time.Now().UTC().Format(time.RFC3339Nano), PriorArt: descriptor.PriorArt,
		SupportRoles: corpusSupportRoleMode(options),
	}
	if runErr != nil {
		summary.RunError = runErr.Error()
	}
	summaryPath := filepath.Join(experimentRoot, "experiment-summary.json")
	if err := writeJSONFile(summaryPath, summary); err != nil {
		fmt.Fprintln(streams.Err, "aip corpus-smoke:", err)
		return 1
	}

	fmt.Fprintf(streams.Out, "AIP corpus experiment: %s\nCase: %s\nWorker: %s\nState: %s\nSemantic hash: %s\nSource project modified: %t\nArtifacts: %s\n",
		status.RunID, descriptor.ID, options.worker, status.State, summary.SemanticSHA256, summary.SourceModified, experimentRoot)
	if runErr != nil || status.State != contract.StateReady || summary.SourceModified || summary.SemanticSHA256 == "" || !summary.WorkerRun.HarnessVerified {
		if runErr != nil {
			fmt.Fprintln(streams.Err, "AIP corpus experiment stopped:", runErr)
		} else {
			fmt.Fprintln(streams.Err, "AIP corpus experiment did not produce harness-verified evidence; see", summaryPath)
		}
		return 1
	}
	return 0
}

func materializeCorpusCase(root, caseID string) (materializedCorpusCase, error) {
	if caseID == selfhostfixture.CaseID {
		descriptor, err := selfhostfixture.Write(root)
		if err != nil {
			return materializedCorpusCase{}, err
		}
		return materializedCorpusCase{
			ID: descriptor.ID, Request: descriptor.Request, DevelopmentOnly: true, ExternalEvidence: false,
			PriorArt: "Frozen pre-v1.3 AIP semantic hash snapshot; development evidence only",
			NewScriptedFactory: func() (adapter.ControllerFactory, recordedScriptedProvider) {
				factory, provider := selfhostfixture.NewScriptedFactory(descriptor)
				return factory, provider
			},
		}, nil
	}

	descriptor, err := corpusfixture.Write(root, corpusfixture.CaseID(caseID))
	if err != nil {
		return materializedCorpusCase{}, err
	}
	return materializedCorpusCase{
		ID: string(descriptor.ID), Request: descriptor.Request, ExternalEvidence: true,
		UpstreamRepository: descriptor.UpstreamRepository, UpstreamCommit: descriptor.UpstreamCommit,
		License: descriptor.License, SourceSHA256: descriptor.SourceSHA256,
		UpstreamTestSHA256: descriptor.UpstreamTestSHA256, LicenseSHA256: descriptor.LicenseSHA256,
		PriorArt: "Aider refactor-benchmark pinned at c90dfb67d829f4da2759955a69111fc5f3b0e0fd; Apache-2.0 benchmark metadata retained",
		NewScriptedFactory: func() (adapter.ControllerFactory, recordedScriptedProvider) {
			factory, provider := corpusfixture.NewScriptedFactory(descriptor)
			return factory, provider
		},
	}, nil
}

func corpusExperimentRoot(home string, started time.Time, caseID, worker, nonce string) string {
	caseCode := map[string]string{string(corpusfixture.CSRF): "c", string(corpusfixture.Quiver): "q", selfhostfixture.CaseID: "s"}[caseID]
	workerCode := map[string]string{"mock": "m", "reasonix": "r", "aider": "a"}[worker]
	if caseCode == "" {
		caseCode = "x"
	}
	if workerCode == "" {
		workerCode = "x"
	}
	if len(nonce) > 8 {
		nonce = nonce[:8]
	}
	return filepath.Join(home, "cx", started.UTC().Format("20060102T150405")+"-"+caseCode+workerCode+"-"+nonce)
}

func readWorkerRunManifest(sessionDir string) contract.WorkerRunManifest {
	if strings.TrimSpace(sessionDir) == "" {
		return contract.WorkerRunManifest{}
	}
	data, err := os.ReadFile(filepath.Join(sessionDir, "worker-run-manifest.json"))
	if err != nil {
		return contract.WorkerRunManifest{}
	}
	var manifest contract.WorkerRunManifest
	_ = json.Unmarshal(data, &manifest)
	return manifest
}
