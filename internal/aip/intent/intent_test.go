package intent

import (
	"testing"

	"reasonix/internal/aip/contract"
)

func TestReadinessReturnsOneHighImpactQuestion(t *testing.T) {
	draft := contract.IntentDraft{
		ID: "intent-1", Goal: "organize old files without deleting anything",
		ObservableOutcomes: []string{"show what each file contains and where it belongs"},
		Requirements:       []contract.IntentRequirement{{ID: "req-001", Description: "classify files read-only"}},
		Unknowns: []contract.IntentUnknown{
			{ID: "unknown-scope", Question: "Which folder should be inspected first?", Impact: contract.ImpactHigh, Reason: "changes data access", Options: []contract.GuidanceOption{{Label: "One folder", Outcome: "inspect one folder", Tradeoff: "narrow evidence", Recommended: true}, {Label: "Whole disk", Outcome: "inspect all files", Tradeoff: "broad access"}}},
			{ID: "unknown-format", Question: "Which report format?", Impact: contract.ImpactLow},
		},
	}
	result := CheckReadiness(draft, contract.AcceptanceBundle{})
	if result.Ready || result.Question == nil || result.Question.ID != "unknown-scope" {
		t.Fatalf("readiness = %+v", result)
	}
	if len(result.BlockingReasons) != 1 {
		t.Fatalf("blocking reasons = %v", result.BlockingReasons)
	}
}

func TestReadinessRequiresEveryRequirementToHaveCriterion(t *testing.T) {
	draft := contract.IntentDraft{
		ID: "intent-2", Goal: "fix retry parsing", ObservableOutcomes: []string{"2m returns 120"},
		Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "parse minutes"}, {ID: "req-002", Description: "preserve seconds"}},
	}
	bundle := contract.AcceptanceBundle{IntentID: draft.ID, Frozen: true, Criteria: []contract.AcceptanceCriterion{{ID: "criterion-1", RequirementIDs: []string{"req-001"}, Kind: "command", CommandID: "pytest", Description: "minutes test passes"}}}
	result := CheckReadiness(draft, bundle)
	if result.Ready || len(result.BlockingReasons) != 1 || result.BlockingReasons[0] != "requirement req-002 has no acceptance criterion" {
		t.Fatalf("readiness = %+v", result)
	}

	bundle.Criteria = append(bundle.Criteria, contract.AcceptanceCriterion{ID: "criterion-2", RequirementIDs: []string{"req-002"}, Kind: "command", CommandID: "pytest", Description: "seconds regression passes"})
	result = CheckReadiness(draft, bundle)
	if !result.Ready || len(result.BlockingReasons) != 0 {
		t.Fatalf("ready result = %+v", result)
	}
}

func TestApplyGuidanceResolvesOnlySelectedUnknown(t *testing.T) {
	draft := contract.IntentDraft{ID: "intent-3", Unknowns: []contract.IntentUnknown{{ID: "u1", Impact: contract.ImpactHigh}, {ID: "u2", Impact: contract.ImpactHigh}}}
	decision := contract.GuidanceDecision{IntentID: draft.ID, QuestionID: "u1", Selected: "One folder", Source: "user"}
	updated, err := ApplyGuidance(draft, decision)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Unknowns) != 1 || updated.Unknowns[0].ID != "u2" || len(updated.Decisions) != 1 {
		t.Fatalf("updated draft = %+v", updated)
	}
}
