package runtime

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

type hiddenCounterexampleObserver struct{ runs atomic.Int32 }

func (o *hiddenCounterexampleObserver) Preflight(context.Context, observation.Request) (observation.PreflightResult, error) {
	return observation.PreflightResult{Observer: "counterexample-fixture", Version: "1", Ready: true}, nil
}
func (o *hiddenCounterexampleObserver) Start(context.Context, observation.Request) (observation.Session, error) {
	run := o.runs.Add(1)
	return observation.Session{ID: "hidden", Target: semantic.TargetWeb, ProcessID: int(200 + run), Observer: "counterexample-fixture", ObserverVersion: "1", AutomationAvailable: true}, nil
}
func (o *hiddenCounterexampleObserver) Execute(_ context.Context, session observation.Session, interaction semantic.InteractionCase) (observation.CaseReceipt, error) {
	// Run 1 is the frozen public baseline. Thereafter public observations are
	// even runs and pass; hidden counterexample observations are odd and fail.
	passed := session.ProcessID > 201 && session.ProcessID%2 == 0
	return observation.CaseReceipt{CaseID: interaction.ID, Passed: passed, Assertions: []observation.AssertionReceipt{{AssertionID: "result", Passed: passed, Actual: "missing", Expected: "visible"}}}, nil
}
func (o *hiddenCounterexampleObserver) Collect(context.Context, observation.Session) (observation.Collection, error) {
	return observation.Collection{}, nil
}
func (o *hiddenCounterexampleObserver) Stop(context.Context, observation.Session) error { return nil }

func TestHiddenInteractionCatchesPublicFalseGreenWithoutLeakingOverlaySource(t *testing.T) {
	observer := &hiddenCounterexampleObserver{}
	request := interactionExecutionRequest(t, observer)
	publicBaselineHash, err := observationOutcomeSHA256([]observation.Receipt{{
		PlanID: "web", Target: semantic.TargetWeb, Status: observation.StatusFailed, StopReason: "observation-failed",
		Cases: []observation.CaseReceipt{{CaseID: "status", Passed: false, Assertions: []observation.AssertionReceipt{{AssertionID: "result", Passed: false, Actual: "missing", Expected: "visible"}}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	request.AcceptancePlan.ObservationBaselineSHA256 = publicBaselineHash
	hidden := []contract.InteractionCase{{
		ID: "hidden-empty", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"boundary"}, PlanID: "web",
		Actions:    []contract.InteractionAction{{ID: "secret-open", Kind: contract.InteractionNavigate, Path: "/secret-edge"}},
		Assertions: []contract.InteractionAssertion{{ID: "secret-status", Kind: contract.InteractionContains, Selector: contract.InteractionSelector{Role: "status"}, Expected: "SECRET_EXPECTED_TEXT"}},
	}}
	hash, err := hiddenOverlaySHA256(nil, hidden)
	if err != nil {
		t.Fatal(err)
	}
	request.HiddenOverlay = FrozenHiddenOverlay{SHA256: hash, InteractionCases: hidden, ObservationBaselineSHA256: "frozen-hidden-baseline"}
	worker := &hiddenBlindWorker{}
	request.Worker = worker
	result, err := Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "repeated-failure" || len(result.Attempts) != 2 || result.Attempts[0].HiddenPassed || len(result.Attempts[0].HiddenObservations) != 1 {
		t.Fatalf("hidden runtime counterexample result = %+v", result)
	}
	for _, workerRequest := range worker.requests {
		encoded, _ := contract.CanonicalJSON(workerRequest)
		if strings.Contains(string(encoded), "/secret-edge") || strings.Contains(string(encoded), "SECRET_EXPECTED_TEXT") {
			t.Fatalf("worker received hidden interaction source: %s", encoded)
		}
	}
}

func TestHiddenInteractionCanProvideActualPassingEvidence(t *testing.T) {
	request := interactionExecutionRequest(t, &transitionHarnessObserver{})
	hidden := []contract.InteractionCase{{
		ID: "hidden-status", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"boundary"}, PlanID: "web",
		Actions:    []contract.InteractionAction{{ID: "secret-open", Kind: contract.InteractionNavigate, Path: "/hidden-edge"}},
		Assertions: []contract.InteractionAssertion{{ID: "secret-status", Kind: contract.InteractionExists, Selector: contract.InteractionSelector{Role: "status"}}},
	}}
	hash, err := hiddenOverlaySHA256(nil, hidden)
	if err != nil {
		t.Fatal(err)
	}
	request.HiddenOverlay = FrozenHiddenOverlay{SHA256: hash, InteractionCases: hidden, ObservationBaselineSHA256: "frozen-hidden-baseline"}
	result, err := Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.State != contract.StateReady || len(result.Attempts) != 1 || !result.Attempts[0].HiddenPassed || result.Attempts[0].HiddenVerification != HiddenVerificationPassed || result.Receipt.HiddenVerification != HiddenVerificationPassed || !result.Receipt.HarnessVerified {
		t.Fatalf("passing hidden interaction did not become real evidence: %+v", result)
	}
}

func TestHiddenInteractionCanReferenceCriticOwnedBehaviorAtExecutionPrecheck(t *testing.T) {
	request := interactionExecutionRequest(t, &transitionHarnessObserver{})
	hiddenBehaviors := []contract.BehaviorCase{{
		ID: "critic-boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary,
		Given: "the interaction is repeated", When: "the action completes", Then: "the state changes exactly once",
	}}
	hiddenInteractions := []contract.InteractionCase{{
		ID: "hidden-repeat", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"critic-boundary"}, PlanID: "web",
		Actions:    []contract.InteractionAction{{ID: "secret-open", Kind: contract.InteractionNavigate, Path: "/hidden-repeat"}},
		Assertions: []contract.InteractionAssertion{{ID: "secret-status", Kind: contract.InteractionExists, Selector: contract.InteractionSelector{Role: "status"}}},
	}}
	hash, err := hiddenOverlaySHA256(nil, hiddenInteractions, hiddenBehaviors)
	if err != nil {
		t.Fatal(err)
	}
	request.HiddenOverlay = FrozenHiddenOverlay{
		SHA256: hash, Cases: hiddenBehaviors, InteractionCases: hiddenInteractions,
		ObservationBaselineSHA256: "frozen-hidden-baseline",
	}
	worker := &hiddenBlindWorker{}
	request.Worker = worker
	result, err := Execute(context.Background(), request)
	if err != nil {
		t.Fatalf("critic-owned hidden behavior was lost before execution: %v", err)
	}
	if result.State != contract.StateReady || !result.Receipt.HarnessVerified {
		t.Fatalf("critic-owned hidden behavior did not reach verified execution: %+v", result)
	}
	for _, workerRequest := range worker.requests {
		encoded, _ := contract.CanonicalJSON(workerRequest)
		if strings.Contains(string(encoded), "critic-boundary") || strings.Contains(string(encoded), "/hidden-repeat") {
			t.Fatalf("worker received critic-owned hidden semantics: %s", encoded)
		}
	}
}

func TestHiddenInteractionCannotInjectExternalNavigation(t *testing.T) {
	request := interactionExecutionRequest(t, &transitionHarnessObserver{})
	hidden := []contract.InteractionCase{{
		ID: "unsafe", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"boundary"}, PlanID: "web",
		Actions:    []contract.InteractionAction{{ID: "leave", Kind: contract.InteractionNavigate, Path: "https://example.com"}},
		Assertions: []contract.InteractionAssertion{{ID: "status", Kind: contract.InteractionExists, Selector: contract.InteractionSelector{Role: "status"}}},
	}}
	hash, err := hiddenOverlaySHA256(nil, hidden)
	if err != nil {
		t.Fatal(err)
	}
	request.HiddenOverlay = FrozenHiddenOverlay{SHA256: hash, InteractionCases: hidden, ObservationBaselineSHA256: "baseline"}
	if _, err := Execute(context.Background(), request); err == nil || !strings.Contains(err.Error(), "navigate requires a relative web path") {
		t.Fatalf("unsafe hidden interaction was accepted: %v", err)
	}
}
