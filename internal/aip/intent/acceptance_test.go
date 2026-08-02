package intent

import (
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
)

func TestValidateAcceptancePlanRejectsRequirementWithoutBehaviorCase(t *testing.T) {
	plan := contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure,
		CommandID: "test", Frozen: true,
		Cases: []contract.BehaviorCase{{
			ID: "case-1", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive,
			Given: "input", When: "call", Then: "output",
		}},
	}
	err := ValidateAcceptancePlan([]contract.Requirement{{ID: "req-2", Description: "other behavior"}}, plan)
	if err == nil {
		t.Fatal("acceptance plan accepted a requirement without a behavior case")
	}
}

func TestValidateAcceptancePlanRequiresBoundaryForGeneratedBehavior(t *testing.T) {
	plan := contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure,
		CommandID: "test", Frozen: true,
		Cases: []contract.BehaviorCase{
			{ID: "case-positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "input", When: "call", Then: "output"},
		},
	}
	err := ValidateAcceptancePlan([]contract.Requirement{{ID: "req-1", Description: "behavior"}}, plan)
	if err == nil {
		t.Fatal("generated behavior accepted without a boundary or negative case")
	}
}

func TestValidateAcceptancePlanCountsRegressionForPreservationConstraint(t *testing.T) {
	plan := contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure,
		CommandID: "test", Frozen: true,
		Cases: []contract.BehaviorCase{
			{ID: "case-positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "source", When: "inspect", Then: "has no dependencies"},
			{ID: "case-regression", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorRegression, Given: "changed source", When: "inspect", Then: "still has no dependencies"},
		},
	}
	if err := ValidateAcceptancePlan([]contract.Requirement{{ID: "req-1", Description: "keep dependency-free"}}, plan); err != nil {
		t.Fatalf("preservation regression was not accepted as adverse coverage: %v", err)
	}
}

func TestValidateAcceptancePlanAllowsRegressionOnlyPreservationAlongsideGeneratedBehavior(t *testing.T) {
	plan := contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure,
		CommandID: "test", Frozen: true,
		Cases: []contract.BehaviorCase{
			{ID: "moved-positive", RequirementIDs: []string{"req-move"}, Kind: contract.BehaviorPositive, Given: "old method", When: "refactored", Then: "top-level function exists"},
			{ID: "moved-negative", RequirementIDs: []string{"req-move"}, Kind: contract.BehaviorNegative, Given: "refactored source", When: "class is inspected", Then: "old method is absent"},
			{ID: "dependency-regression", RequirementIDs: []string{"req-deps"}, Kind: contract.BehaviorRegression, Given: "original imports", When: "changed source is inspected", Then: "no dependency was added"},
		},
	}
	requirements := []contract.Requirement{
		{ID: "req-move", Description: "move the method to module scope"},
		{ID: "req-deps", Description: "do not add dependencies"},
	}
	if err := ValidateAcceptancePlan(requirements, plan); err != nil {
		t.Fatalf("regression-only preservation constraint was rejected: %v", err)
	}
}

func TestValidateAcceptancePlanRejectsGeneratedFailureWithOnlyRegressions(t *testing.T) {
	plan := contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure,
		CommandID: "test", Frozen: true,
		Cases: []contract.BehaviorCase{
			{ID: "regression", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorRegression, Given: "old source", When: "tests run", Then: "old behavior remains"},
		},
	}
	if err := ValidateAcceptancePlan([]contract.Requirement{{ID: "req-1", Description: "new behavior"}}, plan); err == nil {
		t.Fatal("generated-failure plan with no positive behavior was accepted")
	}
}

func TestValidateAcceptanceDraftRejectsObservationPlanWithoutCases(t *testing.T) {
	plan := contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure, CommandID: "test",
		Cases: []contract.BehaviorCase{
			{ID: "case-positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "valid login", When: "submitted", Then: "welcome is shown"},
			{ID: "case-boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "missing input", When: "submitted", Then: "required message is shown"},
		},
		ObservationPlans: []contract.ObservationPlan{{
			ID: "web", Target: contract.ObservationWeb, StartCommandID: "serve", CaseIDs: nil,
		}},
	}
	err := ValidateAcceptanceDraft([]contract.Requirement{{ID: "req-1", Description: "show the requested login result"}}, plan)
	if err == nil || !strings.Contains(err.Error(), "requires a trusted command id and cases") {
		t.Fatalf("draft accepted an observation plan with no executable cases: %v", err)
	}
}

func TestValidateAcceptancePlanRejectsUnfrozenManualPlanAsReadyInput(t *testing.T) {
	plan := contract.AcceptancePlan{IntentID: "intent-1", Mode: contract.VerificationManual}
	if err := ValidateAcceptancePlan([]contract.Requirement{{ID: "req-1", Description: "manual"}}, plan); err == nil {
		t.Fatal("unfrozen manual acceptance plan was accepted")
	}
}

func TestValidateAcceptancePlanAcceptsExistingFailureAndRegressionOnly(t *testing.T) {
	for _, mode := range []contract.VerificationMode{contract.VerificationExistingFailure, contract.VerificationRegressionOnly} {
		plan := contract.AcceptancePlan{
			IntentID: "intent-1", Mode: mode, CommandID: "test", Frozen: true,
			BaselineFingerprint: "baseline-failure",
			Cases: []contract.BehaviorCase{{
				ID: "case-1", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorRegression,
				Given: "existing code", When: "run test", Then: "behavior remains stable",
			}},
		}
		if err := ValidateAcceptancePlan([]contract.Requirement{{ID: "req-1", Description: "behavior"}}, plan); err != nil {
			t.Fatalf("mode %s rejected: %v", mode, err)
		}
	}
}

func TestFreezeAcceptancePlanProducesStableHashAndRejectsMutation(t *testing.T) {
	plan := contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure,
		CommandID: "test",
		Cases: []contract.BehaviorCase{
			{ID: "case-boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "call", Then: "safe"},
			{ID: "case-positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "input", When: "call", Then: "output"},
		},
	}
	requirements := []contract.Requirement{{ID: "req-1", Description: "behavior"}}
	frozen, hash, err := FreezeAcceptancePlan(requirements, plan)
	if err != nil {
		t.Fatal(err)
	}
	if !frozen.Frozen || hash == "" {
		t.Fatalf("freeze result = %+v hash=%q", frozen, hash)
	}
	if err := ValidateFrozenAcceptancePlan(requirements, frozen, hash); err != nil {
		t.Fatal(err)
	}
	frozen.Cases[0].Then = "changed"
	if err := ValidateFrozenAcceptancePlan(requirements, frozen, hash); err == nil {
		t.Fatal("mutated acceptance plan retained the original hash")
	}
}

func TestValidateAcceptanceEvidenceRejectsFalseGreen(t *testing.T) {
	plan, _, err := FreezeAcceptancePlan([]contract.Requirement{{ID: "req-1", Description: "new behavior"}}, contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure, CommandID: "behavior-test",
		Cases: []contract.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "input", When: "call", Then: "new output"},
			{ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "call", Then: "safe output"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The legacy suite is green, but the behavior-specific acceptance test was
	// not run and therefore supplies no baseline failure evidence.
	err = ValidateAcceptanceEvidence(plan, AcceptanceEvidence{
		Baseline: []CommandEvidence{{ID: "legacy", ExitCode: 0}},
		After:    []CommandEvidence{{ID: "legacy", ExitCode: 0}},
	})
	if err == nil {
		t.Fatal("false-green result was accepted as verified")
	}
}

func TestValidateAcceptanceEvidenceAcceptsGeneratedFailureAfterFix(t *testing.T) {
	plan, _, err := FreezeAcceptancePlan([]contract.Requirement{{ID: "req-1", Description: "new behavior"}}, contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure, CommandID: "behavior-test",
		Cases: []contract.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "input", When: "call", Then: "new output"},
			{ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "call", Then: "safe output"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = ValidateAcceptanceEvidence(plan, AcceptanceEvidence{
		Baseline: []CommandEvidence{{ID: "behavior-test", ExitCode: 1}},
		After:    []CommandEvidence{{ID: "behavior-test", ExitCode: 0}},
	})
	if err != nil {
		t.Fatalf("valid behavior evidence rejected: %v", err)
	}
}

func TestFreezeAcceptancePlanRejectsUnsafeInteractionBeforeWorker(t *testing.T) {
	_, _, err := FreezeAcceptancePlan([]contract.Requirement{{ID: "req-1", Description: "show validation"}}, contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure, CommandID: "test",
		Cases: []contract.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "login", When: "submit", Then: "validation"},
			{ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "empty", When: "submit", Then: "required"},
		},
		InteractionCases: []contract.InteractionCase{{
			ID: "login", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"positive"}, PlanID: "web",
			Actions:    []contract.InteractionAction{{ID: "escape", Kind: contract.InteractionNavigate, Path: "https://example.com"}},
			Assertions: []contract.InteractionAssertion{{ID: "message", Kind: contract.InteractionExists, Selector: contract.InteractionSelector{Role: "alert"}}},
		}},
		ObservationPlans: []contract.ObservationPlan{{ID: "web", Target: contract.ObservationWeb, StartCommandID: "serve", CaseIDs: []string{"login"}}},
	})
	if err == nil {
		t.Fatal("unsafe interaction plan was frozen")
	}
}
