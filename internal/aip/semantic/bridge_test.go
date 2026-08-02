package semantic

import (
	"testing"

	"reasonix/internal/aip/contract"
)

func TestFromContractDoesNotInventBehaviorFromGenericIntent(t *testing.T) {
	_, err := FromContract(contract.IntentDraft{ID: "intent-1", RawRequest: "change behavior", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "new behavior"}}}, nil, nil, Implementation{Kind: "repository_change", Repository: []RepositoryChange{{ID: "change-1", TargetBehavior: []string{"req-1"}, AllowedPaths: []string{"app.go"}}}})
	if err == nil {
		t.Fatal("generic intent was compiled without explicit behavior cases")
	}
}

func TestFromAcceptanceBundleRequiresExplicitBehaviorCases(t *testing.T) {
	_, err := FromAcceptanceBundle(contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "behavior"}}}, contract.AcceptanceBundle{Frozen: true}, Implementation{Kind: "repository_change", Repository: []RepositoryChange{{ID: "change", TargetBehavior: []string{"req-1"}, AllowedPaths: []string{"app.go"}}}})
	if err == nil {
		t.Fatal("generic acceptance bundle became a semantic program")
	}
}

func TestFromAcceptanceBundleCompilesExplicitCases(t *testing.T) {
	bundle := contract.AcceptanceBundle{Frozen: true,
		BehaviorCases: []contract.BehaviorCase{{ID: "case-1", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "input", When: "call", Then: "output"}},
		Criteria:      []contract.AcceptanceCriterion{{ID: "criterion-1", RequirementIDs: []string{"req-1"}, Kind: "behavior", Description: "behavior holds", Expected: "output"}},
	}
	result, err := FromAcceptanceBundle(contract.IntentDraft{ID: "intent-1", RawRequest: "implement behavior", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "behavior"}}}, bundle, Implementation{Kind: "repository_change", Repository: []RepositoryChange{{ID: "change-1", TargetBehavior: []string{"req-1"}, AllowedPaths: []string{"app.go"}}}})
	if err != nil || result.Program.ID == "" || result.Program.Requirement.Status != Frozen {
		t.Fatalf("explicit bundle rejected: %v %+v", err, result)
	}
}

func TestFromAcceptanceBundlePreservesFrozenInteractionSemantics(t *testing.T) {
	bundle := contract.AcceptanceBundle{Frozen: true,
		BehaviorCases: []contract.BehaviorCase{{ID: "case-1", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "login page", When: "submit empty form", Then: "required message"}},
		Criteria:      []contract.AcceptanceCriterion{{ID: "criterion-1", RequirementIDs: []string{"req-1"}, Kind: "interaction", Description: "required message appears", Expected: "required"}},
		InteractionCases: []contract.InteractionCase{{
			ID: "login-feedback", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"case-1"}, PlanID: "web-plan",
			Actions:    []contract.InteractionAction{{ID: "open", Kind: contract.InteractionNavigate, Path: "/login"}},
			Assertions: []contract.InteractionAssertion{{ID: "message", Kind: contract.InteractionContains, Selector: contract.InteractionSelector{Role: "alert"}, Property: "text", Expected: "required"}},
		}},
		ObservationPlans: []contract.ObservationPlan{{ID: "web-plan", Target: contract.ObservationWeb, StartCommandID: "serve", CaseIDs: []string{"login-feedback"}, ManualFallback: true}},
	}
	result, err := FromAcceptanceBundle(
		contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "show login validation"}}},
		bundle,
		Implementation{Kind: "repository_change", Repository: []RepositoryChange{{ID: "change", TargetBehavior: []string{"req-1"}, AllowedPaths: []string{"app.go"}}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Program.Acceptance.InteractionCases) != 1 || len(result.Program.Acceptance.ObservationPlans) != 1 {
		t.Fatalf("interaction semantics were lost: %+v", result.Program.Acceptance)
	}
}
