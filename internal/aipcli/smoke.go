//go:build aipdev

package aipcli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/native"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/smokefixture"
	"reasonix/internal/config"
	"reasonix/internal/control"
)

func parseSmokeOptions(args []string, stderr io.Writer) (runOptions, int) {
	caseArg := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		caseArg = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("aip-smoke smoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	model := fs.String("model", "", "configured AIP model")
	worker := fs.String("worker", "reasonix", "reasonix or mock")
	checkerName := fs.String("checker", "reasonix", "reasonix or mechanical")
	yes := fs.Bool("yes", false, "approve scope")
	budgetCNY := fs.Float64("budget-cny", 0.10, "whole-session budget in CNY")
	budgetUSD := fs.Float64("budget-usd", 0, "deprecated whole-session budget in USD")
	sandboxed := fs.Bool("sandbox", true, "enforce OS sandbox for trusted commands")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(stderr, "usage: aip-smoke smoke <004|005|006> [flags]")
		return runOptions{}, 2
	}
	if caseArg == "" && fs.NArg() == 1 {
		caseArg = fs.Arg(0)
	}
	if caseArg == "" || fs.NArg() > 0 && fs.Arg(0) != caseArg {
		fmt.Fprintln(stderr, "usage: aip-smoke smoke <004|005|006> [flags]")
		return runOptions{}, 2
	}
	caseID := strings.TrimPrefix(caseArg, "00")
	if caseID != "4" && caseID != "5" && caseID != "6" {
		fmt.Fprintln(stderr, "smoke supports only 004, 005, and 006")
		return runOptions{}, 2
	}
	caseID = "00" + caseID
	if *worker != "reasonix" && *worker != "mock" || *checkerName != "reasonix" && *checkerName != "mechanical" || *budgetCNY <= 0 || *budgetUSD < 0 {
		fmt.Fprintln(stderr, "invalid worker, checker, or budget")
		return runOptions{}, 2
	}
	limit, legacyUSD := diagnosticBudget(*budgetCNY, *budgetUSD)
	return runOptions{model: *model, worker: *worker, checker: *checkerName, yes: *yes, budgetUSD: legacyUSD, budget: limit, sandbox: *sandboxed, smokeCase: caseID}, 0
}

func smokeModelIdentityFromConfig(cfg *config.Config, options runOptions) (semanticModelIdentity, error) {
	if options.worker == "mock" {
		return semanticModelIdentity{Model: strings.TrimSpace(options.model)}, nil
	}
	modelRef := strings.TrimSpace(options.model)
	if modelRef == "" && cfg != nil {
		modelRef = strings.TrimSpace(cfg.DefaultModel)
	}
	return configuredModelIdentity(cfg, modelRef, "smoke")
}

// runNativeSmoke keeps the bounded 004/005/006 fixtures on the same native
// GraphRunner used by normal AIP requests. The fixture changes only the model
// provider and checker, never the scheduler, isolation, or evidence path.
func runNativeSmoke(ctx context.Context, home string, options runOptions, streams IO) int {
	started := time.Now().UTC()
	sourceRoot, request, err := prepareSmokeSource(home, options.smokeCase)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip smoke:", err)
		return 1
	}
	descriptor, err := smokefixture.Definition(options.smokeCase)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip smoke:", err)
		return 1
	}
	before, err := aipruntime.SnapshotProject(sourceRoot, nil)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip smoke:", err)
		return 1
	}

	var cfg *config.Config
	if options.worker != "mock" {
		cfg, err = config.LoadForRootReadOnly(sourceRoot)
		if err != nil {
			fmt.Fprintln(streams.Err, "aip smoke:", err)
			return 1
		}
	}
	modelIdentity, err := smokeModelIdentityFromConfig(cfg, options)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip smoke:", err)
		return 1
	}

	var factory adapter.ControllerFactory
	var scripted *smokefixture.ScriptedProvider
	if options.worker == "mock" {
		factory, scripted = smokefixture.NewScriptedFactory(descriptor)
	} else {
		factory = diagnosticAIPFactory{}
	}
	workerKind := options.worker
	if workerKind == "mock" {
		workerKind = "reasonix"
	}
	coordinator := &native.Coordinator{
		// Keep the session root shallow on Windows. GraphRunner creates its own
		// per-run directory and then an isolated git workspace beneath it.
		Factory: factory, ProjectRoot: sourceRoot, SessionDir: home, StoreHome: home,
		Budget: options.budget, MaxModelCalls: 24, MaxSteps: 24,
		Model: modelIdentity.Model, Provider: modelIdentity.Provider, Endpoint: modelIdentity.Endpoint,
		WorkerKind: workerKind, ToolchainsDir: discoverToolchainsDir(), DisableSandbox: !options.sandbox,
		WindowsIsolatedFallback: standaloneWindowsIsolatedFallback(options.sandbox),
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
		Runtime: newDiagnosticRuntimePort(factory, modelIdentity.Model, parentSession, coordinator.MaxSteps),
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
