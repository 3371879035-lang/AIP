package aipcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/native"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/smokefixture"
	"reasonix/internal/control"
)

// runNativeSmoke keeps the bounded 004/005/006 fixtures on the same native
// GraphRunner used by normal AIP requests. The fixture changes only the model
// provider and checker, never the scheduler, isolation, or evidence path.
func runNativeSmoke(ctx context.Context, home string, options runOptions, streams IO) int {
	started := time.Now().UTC()
	sourceRoot, request, err := prepareSmokeSource(home, options.smokeCase)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix smoke:", err)
		return 1
	}
	descriptor, err := smokefixture.Definition(options.smokeCase)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix smoke:", err)
		return 1
	}
	before, err := aipruntime.SnapshotProject(sourceRoot, nil)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix smoke:", err)
		return 1
	}

	var factory adapter.ControllerFactory
	var scripted *smokefixture.ScriptedProvider
	if options.worker == "mock" {
		factory, scripted = smokefixture.NewScriptedFactory(descriptor)
	} else {
		factory = legacyAIPFactory{}
	}
	workerKind := options.worker
	if workerKind == "mock" {
		workerKind = "reasonix"
	}
	model := strings.TrimSpace(options.model)
	if model == "" {
		// The normal interactive controller resolves its configured default.
		// Diagnostic GraphRunner construction is explicit, so retain the pinned
		// experiment model rather than passing an empty forecast identity.
		model = "deepseek-v4-flash"
	}
	coordinator := &native.Coordinator{
		// Keep the session root shallow on Windows. GraphRunner creates its own
		// per-run directory and then an isolated git workspace beneath it.
		Factory: factory, ProjectRoot: sourceRoot, SessionDir: home, StoreHome: home,
		Budget: options.budget, MaxModelCalls: 24, MaxSteps: 24, Model: model,
		WorkerKind: workerKind, ToolchainsDir: discoverToolchainsDir(), DisableSandbox: !options.sandbox,
	}
	if options.checker == "mechanical" {
		coordinator.Checker = mechanicalChecker{}
	}
	if scripted != nil {
		coordinator.SyntheticProvider = scripted.Name()
	}
	parentSession := filepath.Join(home, "graph-smoke-"+options.smokeCase+"-"+started.Format("20060102T150405")+".jsonl")
	runErr := coordinator.Run(ctx, control.AIPRunRequest{
		RawInput: request, WorkspaceRoot: sourceRoot, SessionPath: parentSession, Interactive: false,
	})
	status := coordinator.Status()
	after, snapshotErr := aipruntime.SnapshotProject(sourceRoot, nil)
	if snapshotErr != nil && runErr == nil {
		runErr = snapshotErr
	}
	if after.SHA256 != "" && before.SHA256 != after.SHA256 && runErr == nil {
		runErr = errors.New("native graph smoke modified its source fixture before acceptance")
	}
	sessionDir := findSessionDir(home, status.RunID)
	if runErr == nil {
		if sessionDir == "" {
			runErr = errors.New("native graph smoke did not persist a session directory")
		} else if _, stateErr := os.Stat(filepath.Join(sessionDir, "graph-state.json")); stateErr != nil {
			runErr = fmt.Errorf("native graph smoke did not persist graph state: %w", stateErr)
		} else if manifest := readModelCallManifest(sessionDir); len(manifest.Calls) == 0 {
			runErr = errors.New("native graph smoke recorded zero model-role calls")
		}
	}

	modified := "no"
	if before.SHA256 != after.SHA256 {
		modified = "yes"
	}
	fmt.Fprintf(streams.Out, "AIP graph smoke: %s\nCase: %s\nState: %s\nStage: %s\nSource project modified: %s\nArtifacts: %s\n", status.RunID, options.smokeCase, status.State, status.Stage, modified, sessionDir)
	if runErr != nil || status.State != contract.StateReady || before.SHA256 != after.SHA256 {
		if runErr != nil {
			fmt.Fprintln(streams.Err, "AIP graph smoke stopped:", runErr)
		} else {
			fmt.Fprintln(streams.Err, "AIP graph smoke did not reach ready; see", sessionDir)
		}
		return 1
	}
	return 0
}

func smokeVerificationCommands() []aipruntime.CommandSpec {
	return []aipruntime.CommandSpec{{
		ID: "python-unittest", Command: "python -B -m unittest discover -v",
		Timeout: 2 * time.Minute, EnforceSandbox: true,
	}}
}

func applySmokeVerificationCommands(discovery *aipruntime.Discovery) {
	commands := smokeVerificationCommands()
	trusted := make([]scope.TrustedCommand, 0, len(commands))
	ids := make([]string, 0, len(commands))
	for _, command := range commands {
		trusted = append(trusted, scope.TrustedCommand{ID: command.ID, Command: command.Command})
		ids = append(ids, command.ID)
	}
	discovery.Commands = commands
	discovery.Trusted.Commands = trusted
	discovery.Candidate.CommandIDs = ids
}

func prepareSmokeSource(home, caseID string) (string, string, error) {
	definition, err := smokefixture.Definition(caseID)
	if err != nil {
		return "", "", err
	}
	base := filepath.Join(home, "smoke-sources")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", "", err
	}
	root, err := os.MkdirTemp(base, caseID+"-")
	if err != nil {
		return "", "", err
	}
	if _, err := smokefixture.Write(root, caseID); err != nil {
		return "", "", err
	}
	return root, definition.Request, nil
}

type smokeMockWorker struct{ caseID string }

func (w smokeMockWorker) Execute(_ context.Context, request aipruntime.WorkerRequest) (aipruntime.WorkerResult, error) {
	definition, err := smokefixture.Definition(w.caseID)
	if err != nil {
		return aipruntime.WorkerResult{}, fmt.Errorf("mock worker supports smoke cases only: %w", err)
	}
	if err := os.WriteFile(
		filepath.Join(request.WorkspaceRoot, definition.ImplementationPath),
		[]byte(definition.CorrectedSource),
		0o644,
	); err != nil {
		return aipruntime.WorkerResult{}, err
	}
	return aipruntime.WorkerResult{
		SessionID: "mock-worker-" + w.caseID, CallID: fmt.Sprintf("mock-%s-%d", w.caseID, request.Attempt),
		Transcript: fmt.Sprintf("{\"role\":\"mock-worker\",\"case\":%q,\"attempt\":%d}\n", w.caseID, request.Attempt),
	}, nil
}

func smokeLanguage(caseID string) string {
	if strings.TrimSpace(caseID) == "" {
		return "unknown"
	}
	return "python"
}

func smokeTaskType(caseID string) string {
	switch caseID {
	case "004":
		return "small-code-change"
	case "005":
		return "bug-fix-with-test"
	case "006":
		return "refactor-boundary"
	default:
		return "code-change"
	}
}
