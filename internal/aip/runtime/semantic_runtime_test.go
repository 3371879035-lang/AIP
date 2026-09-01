package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/semantic"
)

func TestWorkerTaskViewIsDerivedFromFrozenCanonicalProgram(t *testing.T) {
	compiled, plan, scope := canonicalRuntimeFixture(t)
	view, err := NewWorkerTaskView(compiled, plan, scope)
	if err != nil {
		t.Fatal(err)
	}
	if view.SemanticSHA256 != compiled.SemanticSHA256 || view.RequirementRevisionID != compiled.Program.Requirement.ID || len(view.BehaviorCases) != 2 {
		t.Fatalf("worker task view = %+v", view)
	}
	if len(view.WritePaths) != 1 || view.WritePaths[0] != "app.py" || view.HiddenOverlaySHA256 != "" {
		t.Fatalf("worker view leaked or widened authority: %+v", view)
	}
}

func TestWorkerTaskViewCarriesOnlyPublicInteractionContract(t *testing.T) {
	compiled, plan, scope := interactionRuntimeFixture(t)
	view, err := NewWorkerTaskView(compiled, plan, scope)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.InteractionCases) != 1 || len(view.ObservationPlans) != 1 {
		t.Fatalf("public interaction semantics missing: %+v", view)
	}
	if view.HiddenOverlaySHA256 != "" {
		t.Fatalf("hidden evidence leaked into worker view: %+v", view)
	}
}

func TestWorkerPromptViewIsCompactAndDoesNotExposeTaskAuditFields(t *testing.T) {
	compiled, plan, scope := canonicalRuntimeFixture(t)
	task, err := NewWorkerTaskView(compiled, plan, scope)
	if err != nil {
		t.Fatal(err)
	}
	task.Requirements[0].SourceRefs = []string{"private-source-record"}
	task.Requirements[0].DecisionIDs = []string{"private-decision-record"}
	task.HiddenOverlaySHA256 = "hidden-overlay-identity"
	view, err := NewWorkerPromptView(task, []CommandSpec{{ID: "test", Command: "go test ./..."}})
	if err != nil {
		t.Fatal(err)
	}
	if view.SHA256 == "" || view.TaskViewSHA256 != task.SHA256 || len(view.Requirements) != len(task.Requirements) || len(view.BehaviorCases) != len(task.BehaviorCases) || len(view.Assertions) != len(task.Assertions) {
		t.Fatalf("incomplete builder projection: %+v", view)
	}
	encoded, err := contract.CanonicalJSON(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private-source-record", "private-decision-record", "hidden-overlay-identity", "interaction_cases", "observation_plans"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("builder prompt view leaked %q: %s", forbidden, encoded)
		}
	}
	if len(view.Commands) != 1 || view.Commands[0].Command != "go test ./..." {
		t.Fatalf("trusted command projection = %+v", view.Commands)
	}
}

func TestVerificationReceiptCannotClaimVerifiedWithoutHarnessEvidence(t *testing.T) {
	compiled, plan, scope := canonicalRuntimeFixture(t)
	view, err := NewWorkerTaskView(compiled, plan, scope)
	if err != nil {
		t.Fatal(err)
	}
	request := ExecutionRequest{TaskView: view, AcceptancePlan: &plan}
	failed := BuildVerificationReceipt(request, ExecutionResult{State: contract.StateReady, StopReason: "verified"})
	if failed.HarnessVerified {
		t.Fatalf("empty execution evidence produced a verified receipt: %+v", failed)
	}
	passed := BuildVerificationReceipt(request, ExecutionResult{
		State: contract.StatePostcheck, StopReason: "verification-passed", FinalSHA256: "diff-hash",
		Attempts: []AttemptResult{{ScopeValid: true, TechnicalPass: true, Commands: []CommandResult{{ID: "test", ExitCode: 0}}}},
	})
	if !passed.HarnessVerified || passed.HiddenVerification != HiddenVerificationNotApplicable || passed.SemanticSHA256 != compiled.SemanticSHA256 || passed.PublicTestPatchSHA256 != plan.PublicTestPatchSHA256 {
		t.Fatalf("verified receipt = %+v", passed)
	}
}

func TestVerificationReceiptAllowsOnlyHostReadOnlyRuntimeWithoutADiff(t *testing.T) {
	compiled, plan, scope := canonicalRuntimeFixture(t)
	view, err := NewWorkerTaskView(compiled, plan, scope)
	if err != nil {
		t.Fatal(err)
	}
	request := ExecutionRequest{TaskView: view, AcceptancePlan: &plan}
	readOnly := BuildVerificationReceipt(request, ExecutionResult{
		State: contract.StateReady, StopReason: "verified", NoSourceChanges: true,
		Attempts: []AttemptResult{{
			WorkerSession: "host-read-only-runtime", WorkerCall: "read-only-runtime",
			ScopeValid: true, TechnicalPass: true, Commands: []CommandResult{{ID: "probe", ExitCode: 0}},
		}},
	})
	if !readOnly.HarnessVerified {
		t.Fatalf("verified Host read-only runtime was rejected without a diff: %+v", readOnly)
	}

	ordinary := BuildVerificationReceipt(request, ExecutionResult{
		State: contract.StateReady, StopReason: "verified", NoSourceChanges: true,
		Attempts: []AttemptResult{{
			WorkerSession: "worker-session", WorkerCall: "worker-call",
			ScopeValid: true, TechnicalPass: true, Commands: []CommandResult{{ID: "probe", ExitCode: 0}},
		}},
	})
	if ordinary.HarnessVerified {
		t.Fatalf("ordinary empty candidate bypassed the diff gate: %+v", ordinary)
	}

	checkpoint := &graph.CandidateCheckpoint{
		Version: graph.ExecutionStateVersion, Attempt: 1, PatchArtifact: "attempt-1.patch",
		CumulativePatchSHA256: noSourceChangesSHA256, VerificationStatus: "pending",
	}
	hostObserved := BuildVerificationReceipt(request, ExecutionResult{
		State: contract.StateReady, StopReason: "verified", NoSourceChanges: true,
		Attempts: []AttemptResult{{
			Attempt: 1, WorkerSession: "worker-session", WorkerCall: "worker-call",
			ScopeValid: true, TechnicalPass: true, Commands: []CommandResult{{ID: "probe", ExitCode: 0}},
			CandidateCheckpoint: checkpoint,
		}},
	})
	if !hostObserved.HarnessVerified {
		t.Fatalf("Host-observed no-change candidate was rejected after mechanical verification: %+v", hostObserved)
	}
}

func TestVerificationReceiptDoesNotMisstateAbsentHiddenChecks(t *testing.T) {
	compiled, plan, scope := canonicalRuntimeFixture(t)
	view, err := NewWorkerTaskView(compiled, plan, scope)
	if err != nil {
		t.Fatal(err)
	}
	request := ExecutionRequest{TaskView: view, AcceptancePlan: &plan}
	receipt := BuildVerificationReceipt(request, ExecutionResult{State: contract.StateReady, StopReason: "verified", FinalSHA256: "diff-hash",
		Attempts: []AttemptResult{{ScopeValid: true, TechnicalPass: true, Commands: []CommandResult{{ID: "test", ExitCode: 0}}, HiddenVerification: HiddenVerificationNotApplicable}},
	})
	if receipt.HiddenVerification != HiddenVerificationNotApplicable || !receipt.HarnessVerified {
		t.Fatalf("absent hidden verification must be not-applicable, receipt = %+v", receipt)
	}

	request.HiddenOverlay = FrozenHiddenOverlay{Patch: []byte("hidden test")}
	receipt = BuildVerificationReceipt(request, ExecutionResult{State: contract.StateReady, StopReason: "verified", FinalSHA256: "diff-hash",
		Attempts: []AttemptResult{{ScopeValid: true, TechnicalPass: true, Commands: []CommandResult{{ID: "test", ExitCode: 0}}, HiddenVerification: HiddenVerificationNotRun}},
	})
	if receipt.HiddenVerification != HiddenVerificationNotRun || receipt.HarnessVerified {
		t.Fatalf("unrun hidden verification cannot support ready, receipt = %+v", receipt)
	}
}

func TestRepositoryIndexLinksSymbolsAndAdjacentTestsDeterministically(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"parser.py":      "def parse_value(value):\n    return value\n",
		"test_parser.py": "from parser import parse_value\n\ndef test_parse_value():\n    assert parse_value('x') == 'x'\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	first, err := BuildRepositoryIndex(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	second, err := BuildRepositoryIndex(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if first.SHA256 == "" || first.SHA256 != second.SHA256 || len(first.Symbols) == 0 || len(first.TestFiles) != 1 || first.TestFiles[0] != "test_parser.py" {
		t.Fatalf("repository index is incomplete or unstable: %+v / %+v", first, second)
	}
	if tests := first.AdjacentTests["parser.py"]; len(tests) != 1 || tests[0] != "test_parser.py" {
		t.Fatalf("adjacent tests = %v", tests)
	}
}

func canonicalRuntimeFixture(t *testing.T) (semantic.CompileResult, contract.AcceptancePlan, contract.ScopeProposal) {
	t.Helper()
	intent := contract.IntentDraft{ID: "intent-1", RawRequest: "normalize", Goal: "normalize", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "normalize value"}}}
	bundle := contract.AcceptanceBundle{IntentID: intent.ID, Frozen: true,
		BehaviorCases: []contract.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "A", When: "normalize", Then: "a"},
			{ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "empty string", When: "normalize", Then: "returns an empty string"},
		},
		Criteria: []contract.AcceptanceCriterion{{ID: "assert-1", RequirementIDs: []string{"req-1"}, Kind: "command", CommandID: "test", Description: "tests pass", Expected: "exit 0"}},
	}
	implementation := semantic.Implementation{Kind: "repository_change", Repository: []semantic.RepositoryChange{{ID: "change", TargetBehavior: []string{"req-1"}, ReadPaths: []string{"app.py", "test_app.py"}, WritePaths: []string{"app.py"}, Effects: []string{"filesystem"}}}}
	compiled, err := semantic.FromAcceptanceBundle(intent, bundle, implementation)
	if err != nil {
		t.Fatal(err)
	}
	plan := contract.AcceptancePlan{IntentID: intent.ID, Mode: contract.VerificationGeneratedFailure, CommandID: "test", PublicTestPatchSHA256: "public-hash", HiddenOverlaySHA256: "hidden-hash", Frozen: true, Cases: bundle.BehaviorCases}
	scope := contract.ScopeProposal{ID: "scope", ReadPaths: []string{"app.py", "test_app.py"}, WritePaths: []string{"app.py"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	return compiled, plan, scope
}

func interactionRuntimeFixture(t *testing.T) (semantic.CompileResult, contract.AcceptancePlan, contract.ScopeProposal) {
	t.Helper()
	compiled, plan, scope := canonicalRuntimeFixture(t)
	intent := contract.IntentDraft{ID: "intent-ui", RawRequest: "show validation", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "show validation"}}}
	interactions := []contract.InteractionCase{{
		ID: "login", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"positive"}, PlanID: "web",
		Actions:    []contract.InteractionAction{{ID: "open", Kind: contract.InteractionNavigate, Path: "/login"}},
		Assertions: []contract.InteractionAssertion{{ID: "message", Kind: contract.InteractionExists, Selector: contract.InteractionSelector{Role: "alert"}}},
	}}
	plans := []contract.ObservationPlan{{ID: "web", Target: contract.ObservationWeb, StartCommandID: "serve", CaseIDs: []string{"login"}, ManualFallback: true}}
	bundle := contract.AcceptanceBundle{
		IntentID: intent.ID, Frozen: true, BehaviorCases: plan.Cases, InteractionCases: interactions, ObservationPlans: plans,
		Criteria: []contract.AcceptanceCriterion{{ID: "assert", RequirementIDs: []string{"req-1"}, Kind: "interaction", Description: "message appears", Expected: "exists"}},
	}
	implementation := compiled.Program.Implementation
	compiled, err := semantic.FromAcceptanceBundle(intent, bundle, implementation)
	if err != nil {
		t.Fatal(err)
	}
	plan.IntentID = intent.ID
	plan.InteractionCases = interactions
	plan.ObservationPlans = plans
	scope.CommandIDs = []string{"serve", "test"}
	return compiled, plan, scope
}
