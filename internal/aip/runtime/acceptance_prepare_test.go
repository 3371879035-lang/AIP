package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

type generatedFailureVerifier struct{ patch []byte }

func (v generatedFailureVerifier) Prepare(_ context.Context, input VerifierInput) (VerifierResult, error) {
	return VerifierResult{
		SessionID: "independent-verifier",
		Plan: contract.AcceptancePlan{
			IntentID: input.Intent.ID, Mode: contract.VerificationGeneratedFailure, CommandID: "acceptance",
			Cases: []contract.BehaviorCase{
				{ID: "positive", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorPositive, Given: "bad", When: "implementation runs", Then: "good"},
				{ID: "boundary", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorBoundary, Given: "good", When: "implementation runs", Then: "good"},
			},
		},
		PublicPatch: v.patch,
		Transcript:  "verifier raw evidence",
	}, nil
}

type greenfieldVerifier struct {
	patch       []byte
	sawBoundary *bool
}

func (v greenfieldVerifier) Prepare(ctx context.Context, input VerifierInput) (VerifierResult, error) {
	*v.sawBoundary = input.Greenfield
	return (generatedFailureVerifier{patch: v.patch}).Prepare(ctx, input)
}

type commandOracleVerifier struct {
	sawOracle *bool
}

func (v commandOracleVerifier) Prepare(_ context.Context, input VerifierInput) (VerifierResult, error) {
	*v.sawOracle = slices.Equal(input.CommandOracleIDs, []string{"acceptance"})
	return VerifierResult{
		SessionID: "independent-command-oracle-verifier",
		Plan: contract.AcceptancePlan{
			IntentID: input.Intent.ID, Mode: contract.VerificationExistingFailure, CommandID: "acceptance",
			Cases: []contract.BehaviorCase{
				{ID: "positive", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorPositive, Given: "the requested artifact is absent", When: "the frozen command oracle runs", Then: "the requested artifact contract is not yet satisfied"},
				{ID: "boundary", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorBoundary, Given: "the source input remains unchanged", When: "the frozen command oracle runs", Then: "the generated artifact matches the source facts"},
			},
		},
	}, nil
}

type commandOracleCaptureVerifier struct {
	oracleIDs *[]string
}

func (v commandOracleCaptureVerifier) Prepare(_ context.Context, input VerifierInput) (VerifierResult, error) {
	*v.oracleIDs = append([]string(nil), input.CommandOracleIDs...)
	return VerifierResult{}, errors.New("capture-stop")
}

type interactionFailureVerifier struct{}

func (interactionFailureVerifier) Prepare(_ context.Context, input VerifierInput) (VerifierResult, error) {
	return VerifierResult{
		SessionID: "independent-ui-verifier",
		Plan: contract.AcceptancePlan{
			IntentID: input.Intent.ID, Mode: contract.VerificationGeneratedFailure, CommandID: "acceptance",
			Cases: []contract.BehaviorCase{
				{ID: "positive", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorPositive, Given: "page", When: "opened", Then: "status appears"},
				{ID: "boundary", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorBoundary, Given: "empty state", When: "opened", Then: "status remains readable"},
			},
			InteractionCases: []contract.InteractionCase{{
				ID: "status", RequirementIDs: []string{"req-001"}, BehaviorIDs: []string{"positive", "boundary"}, PlanID: "web",
				Actions:    []contract.InteractionAction{{ID: "open", Kind: contract.InteractionNavigate, Path: "/"}},
				Assertions: []contract.InteractionAssertion{{ID: "visible", Kind: contract.InteractionExists, Selector: contract.InteractionSelector{Role: "status"}}},
			}},
			ObservationPlans: []contract.ObservationPlan{{ID: "web", Target: contract.ObservationWeb, StartCommandID: "serve", CaseIDs: []string{"status"}, ManualFallback: true}},
		},
	}, nil
}

type mixedObservationVerifier struct{}

func (mixedObservationVerifier) Prepare(_ context.Context, input VerifierInput) (VerifierResult, error) {
	return VerifierResult{
		SessionID: "independent-mixed-ui-verifier",
		Plan: contract.AcceptancePlan{
			IntentID: input.Intent.ID, Mode: contract.VerificationGeneratedFailure, CommandID: "acceptance",
			Cases: []contract.BehaviorCase{
				{ID: "requested-change", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorPositive, Given: "old behavior", When: "the new action runs", Then: "the requested result appears"},
				{ID: "preserved-state", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorRegression, Given: "the app starts", When: "the initial state is observed", Then: "the existing initial state remains"},
			},
			InteractionCases: []contract.InteractionCase{
				{ID: "change", RequirementIDs: []string{"req-001"}, BehaviorIDs: []string{"requested-change"}, PlanID: "change-plan", Actions: []contract.InteractionAction{{ID: "act", Kind: contract.InteractionInvoke, Selector: contract.InteractionSelector{AutomationID: "Action"}}}, Assertions: []contract.InteractionAssertion{{ID: "changed", Kind: contract.InteractionEquals, Selector: contract.InteractionSelector{AutomationID: "Display"}, Property: "text", Expected: "new"}}},
				{ID: "preserve", RequirementIDs: []string{"req-001"}, BehaviorIDs: []string{"preserved-state"}, PlanID: "preserve-plan", Assertions: []contract.InteractionAssertion{{ID: "initial", Kind: contract.InteractionEquals, Selector: contract.InteractionSelector{AutomationID: "Display"}, Property: "text", Expected: "initial"}}},
			},
			ObservationPlans: []contract.ObservationPlan{
				{ID: "change-plan", Target: contract.ObservationWindows, StartCommandID: "start", CaseIDs: []string{"change"}},
				{ID: "preserve-plan", Target: contract.ObservationWindows, StartCommandID: "start", CaseIDs: []string{"preserve"}},
			},
		},
	}, nil
}

type mixedBaselineObserver struct{ harnessObserver }

func (mixedBaselineObserver) Execute(_ context.Context, _ observation.Session, interaction semantic.InteractionCase) (observation.CaseReceipt, error) {
	passed := interaction.ID == "preserve"
	return observation.CaseReceipt{
		CaseID: interaction.ID, Passed: passed,
		Assertions: []observation.AssertionReceipt{{AssertionID: interaction.Assertions[0].ID, Kind: string(interaction.Assertions[0].Kind), Passed: passed}},
	}, nil
}

type dualOracleVerifier struct{ patch []byte }

func (v dualOracleVerifier) Prepare(ctx context.Context, input VerifierInput) (VerifierResult, error) {
	result, err := (interactionFailureVerifier{}).Prepare(ctx, input)
	result.PublicPatch = append([]byte(nil), v.patch...)
	return result, err
}

type emptyInteractionPlanVerifier struct{}

func (emptyInteractionPlanVerifier) Prepare(_ context.Context, input VerifierInput) (VerifierResult, error) {
	return VerifierResult{
		SessionID: "invalid-ui-verifier",
		Plan: contract.AcceptancePlan{
			IntentID: input.Intent.ID, Mode: contract.VerificationGeneratedFailure, CommandID: "acceptance",
			Cases: []contract.BehaviorCase{
				{ID: "positive", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorPositive, Given: "valid login", When: "submitted", Then: "welcome appears"},
				{ID: "boundary", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorBoundary, Given: "missing input", When: "submitted", Then: "required message appears"},
			},
			ObservationPlans: []contract.ObservationPlan{{ID: "web", Target: contract.ObservationWeb, StartCommandID: "serve", CaseIDs: nil}},
		},
		PublicPatch: []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n+# behavior acceptance\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n"),
	}, nil
}

type startTrackingObserver struct {
	harnessObserver
	started *bool
}

func (o startTrackingObserver) Start(ctx context.Context, request observation.Request) (observation.Session, error) {
	*o.started = true
	return o.harnessObserver.Start(ctx, request)
}

type callTrackingVerifier struct{ called *bool }

func (v callTrackingVerifier) Prepare(context.Context, VerifierInput) (VerifierResult, error) {
	*v.called = true
	return VerifierResult{}, errors.New("must not be called")
}

type blockedPreflightObserver struct{ harnessObserver }

func (blockedPreflightObserver) Preflight(context.Context, observation.Request) (observation.PreflightResult, error) {
	return observation.PreflightResult{Observer: "missing-tool", Version: "1", Ready: false}, errors.New("missing tool")
}

type actionFailureObserver struct{ harnessObserver }

func (actionFailureObserver) Execute(_ context.Context, _ observation.Session, interaction semantic.InteractionCase) (observation.CaseReceipt, error) {
	return observation.CaseReceipt{
		CaseID: interaction.ID, Passed: false, StopReason: "interaction-action-failed",
		Actions: []observation.ActionReceipt{{ActionID: interaction.Actions[0].ID, Kind: string(interaction.Actions[0].Kind), Passed: false, Error: "selector missing"}},
	}, nil
}

type assertionFailureObserver struct{ harnessObserver }

func (assertionFailureObserver) Execute(_ context.Context, _ observation.Session, interaction semantic.InteractionCase) (observation.CaseReceipt, error) {
	return observation.CaseReceipt{
		CaseID: interaction.ID, Passed: false, StopReason: "interaction-assertion-failed",
		Assertions: []observation.AssertionReceipt{{AssertionID: interaction.Assertions[0].ID, Kind: string(interaction.Assertions[0].Kind), Passed: false, Error: "selector missing"}},
	}, nil
}

func TestPrepareAcceptanceFreezesCasesAndProvesGeneratedFailure(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	patch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n+# generated acceptance\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n")
	intent := contract.IntentDraft{ID: "intent-1", RawRequest: "make app good", Goal: "make app good", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "app becomes good"}}}
	scope := contract.ScopeProposal{ID: "scope-1", ProjectRoot: workspace.Root, WritePaths: []string{"app.txt"}, CommandIDs: []string{"acceptance"}, Risk: contract.ScopeLow}
	result, err := PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: intent, Scope: scope, Workspace: workspace,
		Commands:         []CommandSpec{{ID: "acceptance", Command: "git diff --exit-code -- test.ps1"}},
		Verifier:         generatedFailureVerifier{patch: patch},
		AllowedTestPaths: []string{"test.ps1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Plan.Frozen || result.PlanSHA256 == "" || len(result.Plan.Cases) != 2 || len(result.PublicPatch) == 0 {
		t.Fatalf("frozen acceptance evidence = %+v", result)
	}
	if result.OriginalBaseline[0].ExitCode != 0 || result.FrozenBaseline[0].ExitCode == 0 {
		t.Fatalf("generated failure was not proven: before=%+v frozen=%+v", result.OriginalBaseline, result.FrozenBaseline)
	}
}

func TestPrepareAcceptanceRequiresObservationWhenUserVisibleRuntimeEvidenceIsMandatory(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	patch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n+# generated acceptance\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n")
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent:    contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "the page shows the requested result"}}},
		Scope:     contract.ScopeProposal{ID: "scope-1", ProjectRoot: workspace.Root, WritePaths: []string{"app.txt"}, CommandIDs: []string{"acceptance", "serve"}},
		Workspace: workspace,
		Commands:  []CommandSpec{{ID: "acceptance", Command: "git diff --exit-code -- test.ps1"}},
		Verifier:  generatedFailureVerifier{patch: patch}, AllowedTestPaths: []string{"test.ps1"},
		RequireObservation: true,
		ObservationStarts:  map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "fixture-server", BaseURL: "http://127.0.0.1:4312"}},
		Observers:          map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWeb: harnessObserver{fail: true}},
	})
	if err == nil || !strings.Contains(err.Error(), "verifier-observation-required") {
		t.Fatalf("command-only acceptance authorized a required UI task: %v", err)
	}
}

func TestPrepareAcceptanceRejectsPublicPatchAlongsideRequiredObservation(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	patch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n+# redundant source oracle\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n")
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent:    contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "the page shows the requested result"}}},
		Scope:     contract.ScopeProposal{ID: "scope-1", ProjectRoot: workspace.Root, WritePaths: []string{"app.txt"}, CommandIDs: []string{"acceptance", "serve"}},
		Workspace: workspace,
		Commands:  []CommandSpec{{ID: "acceptance", Command: "git diff --exit-code -- test.ps1"}},
		Verifier:  dualOracleVerifier{patch: patch}, AllowedTestPaths: []string{"test.ps1"},
		RequireObservation: true,
		ObservationStarts:  map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "fixture-server", BaseURL: "http://127.0.0.1:4312"}},
		Observers:          map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWeb: harnessObserver{fail: true}},
	})
	if err == nil || !strings.Contains(err.Error(), "verifier-observation-public-test-forbidden") {
		t.Fatalf("required observation accepted a second model-authored public oracle: %v", err)
	}
}

func TestPrepareAcceptanceRejectsGeneratedFailureWhenOldBaselineAlreadyFails(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	intent := contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "app becomes good"}}}
	scope := contract.ScopeProposal{ID: "scope-1", ProjectRoot: workspace.Root, WritePaths: []string{"app.txt"}, CommandIDs: []string{"acceptance"}, Risk: contract.ScopeLow}
	artifacts := filepath.Join(t.TempDir(), "evidence")
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: intent, Scope: scope, Workspace: workspace,
		Commands:         []CommandSpec{{ID: "acceptance", Command: testCommand()}},
		Verifier:         generatedFailureVerifier{patch: []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n+# generated acceptance\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n")},
		AllowedTestPaths: []string{"test.ps1"},
		ArtifactsDir:     artifacts,
	})
	if err == nil {
		t.Fatal("generated_failure accepted an already failing baseline")
	}
	for _, name := range []string{"original-baseline.json", "verifier-candidate.json", "verifier.jsonl", "verifier-candidate.diff"} {
		if _, statErr := os.Stat(filepath.Join(artifacts, name)); statErr != nil {
			t.Fatalf("rejected verifier evidence %s was not preserved: %v", name, statErr)
		}
	}
}

func TestPrepareAcceptanceAllowsIndependentGeneratedFailureForGreenfieldTask(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	testPath := "tests/test_feature.sh"
	command := "sh tests/test_feature.sh"
	content := "test -f feature.txt"
	if goruntime.GOOS == "windows" {
		testPath = "tests/test_feature.ps1"
		command = "powershell -NoProfile -File tests/test_feature.ps1"
		content = "if (-not (Test-Path 'feature.txt')) { exit 1 }"
	}
	patch := []byte(fmt.Sprintf("diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1 @@\n+%s\n", testPath, testPath, testPath, content))
	sawBoundary := false
	intent := contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "create the requested feature"}}}
	// A new deliverable may update its README without becoming an existing-code
	// change. The generated test remains verifier-owned rather than appearing in
	// the implementation scope.
	scope := contract.ScopeProposal{ID: "scope-1", ProjectRoot: workspace.Root, WritePaths: []string{"README.md"}, CreatePaths: []string{"feature.txt"}, CommandIDs: []string{"acceptance"}, Risk: contract.ScopeLow}
	result, err := PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: intent, Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "acceptance", Command: command}},
		Verifier: greenfieldVerifier{patch: patch, sawBoundary: &sawBoundary}, AllowedTestPaths: []string{testPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawBoundary || result.Plan.Mode != contract.VerificationGeneratedFailure || len(result.PublicTestPaths) != 1 || result.PublicTestPaths[0] != testPath {
		t.Fatalf("greenfield acceptance boundary was not frozen independently: saw=%v result=%+v", sawBoundary, result)
	}
	if result.OriginalBaseline[0].ExitCode == 0 || result.FrozenBaseline[0].ExitCode == 0 {
		t.Fatalf("greenfield red evidence was not preserved: original=%+v frozen=%+v", result.OriginalBaseline, result.FrozenBaseline)
	}
}

func TestPrepareAcceptanceAllowsIndependentCommandOracleForGreenfieldTask(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	command := `sh -c "test -f output/summary.json"`
	if goruntime.GOOS == "windows" {
		command = `powershell -NoProfile -Command "if (-not (Test-Path 'output/summary.json')) { exit 1 }"`
	}
	sawOracle := false
	result, err := PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "generate a summary artifact from the source data without modifying it"}}},
		Scope: contract.ScopeProposal{
			ID: "scope-1", ProjectRoot: workspace.Root,
			CreatePaths: []string{"summarize_tasks.py", "output/summary.json"}, CommandIDs: []string{"acceptance"}, Risk: contract.ScopeLow,
		},
		Workspace: workspace,
		Commands:  []CommandSpec{{ID: "acceptance", Command: command, EnforceSandbox: false}},
		Verifier:  commandOracleVerifier{sawOracle: &sawOracle},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawOracle || result.Plan.Mode != contract.VerificationExistingFailure || result.Plan.BaselineFingerprint == "" || len(result.PublicPatch) != 0 {
		t.Fatalf("greenfield command oracle was not frozen independently: saw=%v result=%+v", sawOracle, result)
	}
}

func TestIndependentCommandOracleIDsExcludeDirectCreatedFileExecution(t *testing.T) {
	root := t.TempDir()
	scope := contract.ScopeProposal{CreatePaths: []string{"output/result.data"}}
	commands := []CommandSpec{
		{ID: "independent", Command: `project-check --condition=requested-state`},
		{ID: "missing-public-source", Command: "project-check checks/public.case"},
		{ID: "direct-product", Command: "project-check output/result.data"},
	}
	baseline := []CommandResult{
		{ID: "independent", ExitCode: 1},
		{ID: "missing-public-source", ExitCode: 1},
		{ID: "direct-product", ExitCode: 1},
	}
	if got := independentCommandOracleIDs(root, scope, commands, baseline, []string{"checks/public.case"}); !slices.Equal(got, []string{"independent"}) {
		t.Fatalf("independent command oracle IDs = %v, want [independent]", got)
	}
}

func TestPrepareAcceptanceDoesNotPromoteMissingPublicSourceFailureToCommandOracle(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	testPath := "checks/public.case"
	command := "sh " + testPath
	if goruntime.GOOS == "windows" {
		command = "powershell -NoProfile -File " + testPath
	}
	oracleIDs := []string{"not-captured"}
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "produce the requested observable result"}}},
		Scope: contract.ScopeProposal{
			ID: "scope-1", ProjectRoot: workspace.Root,
			CreatePaths: []string{"output/result.data"}, CommandIDs: []string{"acceptance"}, Risk: contract.ScopeLow,
		},
		Workspace:        workspace,
		Commands:         []CommandSpec{{ID: "acceptance", Command: command}},
		Verifier:         commandOracleCaptureVerifier{oracleIDs: &oracleIDs},
		AllowedTestPaths: []string{testPath},
	})
	if err == nil || !strings.Contains(err.Error(), "verifier-error: capture-stop") {
		t.Fatalf("capture verifier did not receive the prepared boundary: %v", err)
	}
	if len(oracleIDs) != 0 {
		t.Fatalf("missing public source failure was promoted to command oracle: %v", oracleIDs)
	}
}

func TestPrepareAcceptanceRejectsGeneratedFailureWithUnavailableExternalDependency(t *testing.T) {
	source := makeSourceRepo(t)
	runnerPath := filepath.Join(source, "verify-feature.ps1")
	command := "powershell -NoProfile -File verify-feature.ps1"
	runner := "if (Test-Path 'tests/test_feature.py') { [Console]::Error.WriteLine(\"ModuleNotFoundError: No module named 'torch'\"); exit 1 }\nexit 0\n"
	if goruntime.GOOS != "windows" {
		runnerPath = filepath.Join(source, "verify-feature.sh")
		command = "sh verify-feature.sh"
		runner = "if [ -f tests/test_feature.py ]; then echo \"ModuleNotFoundError: No module named 'torch'\" >&2; exit 1; fi\nexit 0\n"
	}
	if err := os.WriteFile(runnerPath, []byte(runner), 0o700); err != nil {
		t.Fatal(err)
	}
	gitTest(t, source, "add", filepath.Base(runnerPath))
	gitTest(t, source, "commit", "-qm", "add feature verifier runner")
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	patch := []byte("diff --git a/tests/test_feature.py b/tests/test_feature.py\nnew file mode 100644\n--- /dev/null\n+++ b/tests/test_feature.py\n@@ -0,0 +1 @@\n+import torch\n")
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent:    contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "create a local feature"}}},
		Scope:     contract.ScopeProposal{ID: "scope-1", ProjectRoot: workspace.Root, CreatePaths: []string{"feature.py"}, CommandIDs: []string{"acceptance"}, Risk: contract.ScopeLow},
		Workspace: workspace,
		Commands:  []CommandSpec{{ID: "acceptance", Command: command}},
		Verifier:  generatedFailureVerifier{patch: patch}, AllowedTestPaths: []string{"tests/test_feature.py"},
	})
	if err == nil || !strings.Contains(err.Error(), "verifier-acceptance-unavailable-dependency: torch") {
		t.Fatalf("generated acceptance froze an unavailable external dependency: %v", err)
	}
}

func TestGeneratedAcceptanceUnavailableDependencyAllowsScopeOwnedPythonModule(t *testing.T) {
	scope := contract.ScopeProposal{CreatePaths: []string{"memory_recall/model.py"}}
	if got := generatedAcceptanceUnavailableDependency(CommandResult{ExitCode: 1, Stderr: "ModuleNotFoundError: No module named 'memory_recall'"}, scope); got != "" {
		t.Fatalf("scope-owned module was treated as an unavailable dependency: %q", got)
	}
	if got := generatedAcceptanceUnavailableDependency(CommandResult{ExitCode: 1, Stderr: "ModuleNotFoundError: No module named 'torch'"}, scope); got != "torch" {
		t.Fatalf("external dependency detection = %q, want torch", got)
	}
}

func TestGreenfieldAcceptanceScopeAllowsDocumentationButRejectsExistingCodeWrite(t *testing.T) {
	root := t.TempDir()
	greenfield, err := greenfieldAcceptanceScope(root, contract.ScopeProposal{
		CreatePaths: []string{"img2pdf.py"},
		WritePaths:  []string{"README.md", "docs/usage.md"},
	})
	if err != nil || !greenfield {
		t.Fatalf("documentation update changed greenfield detection: greenfield=%v err=%v", greenfield, err)
	}

	greenfield, err = greenfieldAcceptanceScope(root, contract.ScopeProposal{
		CreatePaths: []string{"new_feature.py"},
		WritePaths:  []string{"existing_app.py"},
	})
	if err != nil || greenfield {
		t.Fatalf("existing implementation write incorrectly retained greenfield status: greenfield=%v err=%v", greenfield, err)
	}

	if _, err := greenfieldAcceptanceScope(root, contract.ScopeProposal{
		CreatePaths: []string{"new_feature.py"},
		WritePaths:  []string{"../README.md"},
	}); err == nil {
		t.Fatal("escaping documentation write was accepted")
	}
}

func TestPrepareAcceptanceRejectsGreenfieldPatchThatDoesNotReachSelectedRunner(t *testing.T) {
	source := makeSourceRepo(t)
	runnerPath := filepath.Join(source, "runner.sh")
	command := "sh runner.sh"
	if goruntime.GOOS == "windows" {
		runnerPath = filepath.Join(source, "runner.ps1")
		command = "powershell -NoProfile -File runner.ps1"
	}
	if err := os.WriteFile(runnerPath, []byte("exit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	testPath := "tests/test_feature.txt"
	patch := []byte("diff --git a/tests/test_feature.txt b/tests/test_feature.txt\nnew file mode 100644\n--- /dev/null\n+++ b/tests/test_feature.txt\n@@ -0,0 +1 @@\n+generated acceptance\n")
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent:    contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "create the requested feature"}}},
		Scope:     contract.ScopeProposal{ID: "scope-1", ProjectRoot: workspace.Root, CreatePaths: []string{"feature.txt", testPath}, CommandIDs: []string{"acceptance"}, Risk: contract.ScopeLow},
		Workspace: workspace,
		Commands:  []CommandSpec{{ID: "acceptance", Command: command}},
		Verifier:  greenfieldVerifier{patch: patch, sawBoundary: new(bool)}, AllowedTestPaths: []string{testPath},
	})
	if err == nil || !strings.Contains(err.Error(), "verifier-test-not-collected") {
		t.Fatalf("unchanged runner failure was accepted as generated red evidence: %v", err)
	}
}

func TestPrepareAcceptanceFreezesPublicObservationOnlyAfterBaselineFailure(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	intent := contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "status is visible"}}}
	result, err := PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: intent, Scope: contract.ScopeProposal{ID: "scope", ProjectRoot: workspace.Root}, Workspace: workspace,
		Commands: []CommandSpec{{ID: "acceptance", Command: "git diff --exit-code -- app.txt"}},
		Verifier: interactionFailureVerifier{}, ArtifactsDir: filepath.Join(t.TempDir(), "evidence"),
		ObservationStarts: map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "fixture-server", BaseURL: "http://127.0.0.1:4312"}},
		Observers:         map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWeb: harnessObserver{fail: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Plan.Frozen || result.Plan.ObservationBaselineSHA256 == "" || len(result.BaselineObservations) != 1 || result.BaselineObservations[0].Passed {
		t.Fatalf("observation baseline was not frozen: %+v", result)
	}
}

func TestPrepareAcceptanceRejectsObservationThatAlreadyPasses(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "status is visible"}}},
		Scope:  contract.ScopeProposal{ID: "scope", ProjectRoot: workspace.Root}, Workspace: workspace,
		Commands: []CommandSpec{{ID: "acceptance", Command: "git diff --exit-code -- app.txt"}}, Verifier: interactionFailureVerifier{},
		ObservationStarts: map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "fixture-server", BaseURL: "http://127.0.0.1:4312"}},
		Observers:         map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWeb: harnessObserver{}},
	})
	if err == nil || !strings.Contains(err.Error(), "verifier-observation-did-not-fail") {
		t.Fatalf("passing baseline observation was frozen: %v", err)
	}
}

func TestPrepareAcceptanceAllowsGeneratedFailureWithPassingPreservationObservation(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "change behavior while preserving initial state"}}},
		Scope:  contract.ScopeProposal{ID: "scope", ProjectRoot: workspace.Root}, Workspace: workspace,
		Commands: []CommandSpec{{ID: "acceptance", Command: "git diff --exit-code -- app.txt"}}, Verifier: mixedObservationVerifier{},
		ObservationStarts: map[string]observation.StartSpec{"start": {CommandID: "start", Executable: "fixture-app"}},
		Observers:         map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWindows: mixedBaselineObserver{}},
	})
	if err != nil {
		t.Fatalf("mixed red/green generated acceptance was rejected: %v", err)
	}
	if len(result.BaselineObservations) != 2 || result.BaselineObservations[0].Passed || !result.BaselineObservations[1].Passed {
		t.Fatalf("mixed observation evidence was not preserved: %+v", result.BaselineObservations)
	}
}

func TestPrepareAcceptanceRejectsBaselineFailureCausedByBrokenAction(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "status is visible"}}},
		Scope:  contract.ScopeProposal{ID: "scope", ProjectRoot: workspace.Root}, Workspace: workspace,
		Commands: []CommandSpec{{ID: "acceptance", Command: "git diff --exit-code -- app.txt"}}, Verifier: interactionFailureVerifier{},
		ObservationStarts: map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "fixture-server", BaseURL: "http://127.0.0.1:4312"}},
		Observers:         map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWeb: actionFailureObserver{}},
	})
	if err == nil || !strings.Contains(err.Error(), "verifier-observation-setup-invalid") {
		t.Fatalf("broken interaction setup was frozen as a behavior failure: %v", err)
	}
}

func TestPrepareAcceptanceRejectsBaselineFailureCausedByBrokenAssertion(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "status is visible"}}},
		Scope:  contract.ScopeProposal{ID: "scope", ProjectRoot: workspace.Root}, Workspace: workspace,
		Commands: []CommandSpec{{ID: "acceptance", Command: "git diff --exit-code -- app.txt"}}, Verifier: interactionFailureVerifier{},
		ObservationStarts: map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "fixture-server", BaseURL: "http://127.0.0.1:4312"}},
		Observers:         map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWeb: assertionFailureObserver{}},
	})
	if err == nil || !strings.Contains(err.Error(), "verifier-observation-setup-invalid") || !strings.Contains(err.Error(), "assertion=") {
		t.Fatalf("broken interaction assertion was frozen as a behavior failure: %v", err)
	}
}

func TestPrepareAcceptanceRejectsInvalidObservationPlanBeforeStartingApplication(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	started := false
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "show requested login result"}}},
		Scope:  contract.ScopeProposal{ID: "scope", ProjectRoot: workspace.Root}, Workspace: workspace,
		Commands: []CommandSpec{{ID: "acceptance", Command: "git diff --exit-code -- app.txt"}},
		Verifier: emptyInteractionPlanVerifier{}, AllowedTestPaths: []string{"test.ps1"},
		ObservationStarts: map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "fixture-server", BaseURL: "http://127.0.0.1:4312"}},
		Observers: map[semantic.InteractionTarget]observation.RuntimeObserver{
			semantic.TargetWeb: startTrackingObserver{harnessObserver: harnessObserver{}, started: &started},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "verifier-acceptance-invalid") {
		t.Fatalf("invalid verifier plan was not rejected at the semantic boundary: %v", err)
	}
	if started {
		t.Fatal("runtime started the application before validating verifier acceptance semantics")
	}
}

func TestPrepareAcceptancePreflightsObserverBeforeVerifierModelCall(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	called := false
	_, err = PrepareAcceptance(context.Background(), AcceptancePreparationRequest{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "status is visible"}}},
		Scope:  contract.ScopeProposal{ID: "scope", ProjectRoot: workspace.Root}, Workspace: workspace,
		Commands:          []CommandSpec{{ID: "acceptance", Command: "git diff --exit-code -- app.txt"}},
		Verifier:          callTrackingVerifier{called: &called},
		ObservationStarts: map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "missing", BaseURL: "http://127.0.0.1:4312"}},
		Observers:         map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWeb: blockedPreflightObserver{}},
	})
	if err == nil || !strings.Contains(err.Error(), "runtime-observer-preflight-failed") || called {
		t.Fatalf("observer preflight did not stop verifier: err=%v called=%v", err, called)
	}
}
