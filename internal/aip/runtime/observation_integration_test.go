package runtime

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

type transitionHarnessObserver struct {
	runs        atomic.Int32
	manualAfter bool
}

func (o *transitionHarnessObserver) Preflight(context.Context, observation.Request) (observation.PreflightResult, error) {
	return observation.PreflightResult{Observer: "fixture", Version: "1", Ready: true}, nil
}
func (o *transitionHarnessObserver) Start(context.Context, observation.Request) (observation.Session, error) {
	run := o.runs.Add(1)
	return observation.Session{ID: "observe", Target: semantic.TargetWeb, ProcessID: int(100 + run), Observer: "fixture", ObserverVersion: "1", AutomationAvailable: true}, nil
}
func (o *transitionHarnessObserver) Execute(_ context.Context, session observation.Session, interaction semantic.InteractionCase) (observation.CaseReceipt, error) {
	baseline := session.ProcessID == 101
	return observation.CaseReceipt{CaseID: interaction.ID, Passed: !baseline && !o.manualAfter, ManualReview: !baseline && o.manualAfter}, nil
}
func (o *transitionHarnessObserver) Collect(context.Context, observation.Session) (observation.Collection, error) {
	return observation.Collection{}, nil
}
func (o *transitionHarnessObserver) Stop(context.Context, observation.Session) error { return nil }

type harnessObserver struct {
	manual bool
	fail   bool
}

func (o harnessObserver) Preflight(context.Context, observation.Request) (observation.PreflightResult, error) {
	return observation.PreflightResult{Observer: "fixture", Version: "1", Ready: true}, nil
}
func (o harnessObserver) Start(context.Context, observation.Request) (observation.Session, error) {
	return observation.Session{ID: "observe", Target: semantic.TargetWeb, ProcessID: 101, Observer: "fixture", ObserverVersion: "1", AutomationAvailable: true}, nil
}
func (o harnessObserver) Execute(_ context.Context, _ observation.Session, interaction semantic.InteractionCase) (observation.CaseReceipt, error) {
	return observation.CaseReceipt{CaseID: interaction.ID, Passed: !o.manual && !o.fail, ManualReview: o.manual}, nil
}
func (o harnessObserver) Collect(context.Context, observation.Session) (observation.Collection, error) {
	return observation.Collection{}, nil
}
func (o harnessObserver) Stop(context.Context, observation.Session) error { return nil }

func TestExecuteRequiresRuntimeObservationBeforeReady(t *testing.T) {
	request := interactionExecutionRequest(t, &transitionHarnessObserver{})
	result, err := Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.State != contract.StateReady || len(result.Attempts) != 1 || len(result.Attempts[0].Observations) != 1 {
		t.Fatalf("observed execution = %+v", result)
	}
	if !result.Attempts[0].Observations[0].Passed || !result.Receipt.HarnessVerified || len(result.Receipt.Observations) != 1 {
		t.Fatalf("observation evidence missing from receipt: %+v", result.Receipt)
	}
}

func TestExecuteCannotBecomeReadyWhenObservationNeedsHumanReview(t *testing.T) {
	request := interactionExecutionRequest(t, &transitionHarnessObserver{manualAfter: true})
	result, err := Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.State != contract.StateNeedsHumanReview || result.StopReason != "manual-observation-required" || result.Receipt.HarnessVerified {
		t.Fatalf("manual observation became ready: %+v", result)
	}
}

func TestObservationContractAllowsAvailableStartWhenFrozenProgramDoesNotUseObservation(t *testing.T) {
	request := ExecutionRequest{
		TaskView: WorkerTaskView{},
		ObservationStarts: map[string]observation.StartSpec{
			"serve": {CommandID: "serve", Executable: "fixture-server", BaseURL: "http://127.0.0.1:4312"},
		},
	}
	if err := validateObservationContract(request, contract.ScopeProposal{CommandIDs: []string{"serve"}}); err != nil {
		t.Fatalf("unused runtime observation capability blocked a command-only Program: %v", err)
	}
}

func TestObservationContractAllowsAdditionalUnreferencedStartCapability(t *testing.T) {
	request := interactionExecutionRequest(t, &transitionHarnessObserver{})
	request.ObservationStarts["unused"] = observation.StartSpec{CommandID: "unused", Executable: "fixture-server", BaseURL: "http://127.0.0.1:4313"}
	request.Scope.CommandIDs = append(request.Scope.CommandIDs, "unused")
	request.AuthorityScope = request.Scope
	if err := validateObservationContract(request, request.Scope); err != nil {
		t.Fatalf("an unreferenced observation capability changed frozen Program semantics: %v", err)
	}
}

func interactionExecutionRequest(t *testing.T, observer observation.RuntimeObserver) ExecutionRequest {
	t.Helper()
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	behaviors := []contract.BehaviorCase{
		{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "bad", When: "fix", Then: "good"},
		{ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "UI", When: "observe", Then: "status visible"},
	}
	contractInteractions := []contract.InteractionCase{{
		ID: "status", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"boundary"}, PlanID: "web",
		Actions:    []contract.InteractionAction{{ID: "open", Kind: contract.InteractionNavigate, Path: "/"}},
		Assertions: []contract.InteractionAssertion{{ID: "visible", Kind: contract.InteractionExists, Selector: contract.InteractionSelector{Role: "status"}}},
	}}
	contractPlans := []contract.ObservationPlan{{ID: "web", Target: contract.ObservationWeb, StartCommandID: "serve", CaseIDs: []string{"status"}, ManualFallback: true}}
	semanticInteractions := []semantic.InteractionCase{{
		ID: "status", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"boundary"}, PlanID: "web",
		Actions:    []semantic.InteractionAction{{ID: "open", Kind: semantic.ActionNavigate, Path: "/"}},
		Assertions: []semantic.InteractionAssertion{{ID: "visible", Kind: semantic.AssertionExists, Selector: semantic.InteractionSelector{Role: "status"}}},
	}}
	semanticPlans := []semantic.ObservationPlan{{ID: "web", Target: semantic.TargetWeb, StartCommandID: "serve", CaseIDs: []string{"status"}, ManualFallback: true}}
	scope := contract.ScopeProposal{ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, CommandIDs: []string{"serve", "test"}, Risk: contract.ScopeLow}
	program := contract.Program{
		Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "fix and observe",
		Requirements:  []contract.Requirement{{ID: "req-1", Description: "fix and observe"}},
		Capabilities:  []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}, CommandIDs: []string{"serve", "test"}}},
		Tasks:         deterministicTasks([]string{"req-1"}, "cap"),
		Assertions:    []contract.Assertion{{ID: "assert", RequirementIDs: []string{"req-1"}, Kind: "command", CommandID: "test", Description: "test passes"}},
		FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 1, StopOnRepeat: true, StopOnScope: true, StopOnBudget: true},
	}
	plan := contract.AcceptancePlan{
		IntentID: "intent", Mode: contract.VerificationGeneratedFailure, CommandID: "test", Frozen: true,
		Cases: behaviors, InteractionCases: contractInteractions, ObservationPlans: contractPlans,
	}
	baselineHash, err := observationOutcomeSHA256([]observation.Receipt{{
		PlanID: "web", Target: semantic.TargetWeb, Status: observation.StatusFailed, StopReason: "observation-failed",
		Cases: []observation.CaseReceipt{{CaseID: "status", Passed: false}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	plan.ObservationBaselineSHA256 = baselineHash
	return ExecutionRequest{
		Program: program, TaskView: WorkerTaskView{InteractionCases: semanticInteractions, ObservationPlans: semanticPlans},
		Scope: scope, AuthorityScope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "test", Command: "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -File test.ps1", EnforceSandbox: false}},
		Worker:   editingWorker{path: "app.txt", content: "good\n"}, AcceptancePlan: &plan, CheckerMode: CheckerModeMechanicalSkip,
		ObservationStarts: map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "fixture-server", BaseURL: "http://127.0.0.1:4312"}},
		Observers:         map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWeb: observer},
		ArtifactsDir:      t.TempDir(),
	}
}

func TestObservationOutcomeHashIgnoresVolatileActionArtifactsButTracksAssertions(t *testing.T) {
	left := observation.Receipt{
		PlanID: "web", Target: semantic.TargetWeb, Status: observation.StatusFailed, StopReason: "observation-failed",
		Cases: []observation.CaseReceipt{{
			CaseID: "login", Passed: false,
			Actions:    []observation.ActionReceipt{{ActionID: "open", Kind: "navigate", Passed: true, Actual: `{"snapshot":"run-a.yml"}`}},
			Assertions: []observation.AssertionReceipt{{AssertionID: "message", Kind: "equals", Passed: false, Actual: "Access denied", Expected: "Welcome"}},
		}},
	}
	right := left
	right.Cases = append([]observation.CaseReceipt(nil), left.Cases...)
	right.Cases[0].Actions = []observation.ActionReceipt{{ActionID: "open", Kind: "navigate", Passed: true, Actual: `{"snapshot":"run-b.yml"}`}}
	leftHash, err := observationOutcomeSHA256([]observation.Receipt{left})
	if err != nil {
		t.Fatal(err)
	}
	rightHash, err := observationOutcomeSHA256([]observation.Receipt{right})
	if err != nil {
		t.Fatal(err)
	}
	if leftHash != rightHash {
		t.Fatalf("volatile action artifacts changed outcome hash: %s != %s", leftHash, rightHash)
	}
	right.Cases[0].Assertions = []observation.AssertionReceipt{{AssertionID: "message", Kind: "equals", Passed: false, Actual: "Other", Expected: "Welcome"}}
	changedHash, err := observationOutcomeSHA256([]observation.Receipt{right})
	if err != nil {
		t.Fatal(err)
	}
	if changedHash == leftHash {
		t.Fatal("semantic assertion result did not change outcome hash")
	}
}
