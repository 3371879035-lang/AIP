package graph

import "testing"

func TestValidateArbitrationAgainstEvidenceRejectsContradictoryVerifiedStop(t *testing.T) {
	publication := L3OutcomePublication{
		StopReason: "harness-verified", TechnicalPass: true, ScopeValid: true,
		EvidenceIDs: []string{"harness"},
	}
	critic := L2CriticRecord{Recommendation: "continue_checker", EvidenceIDs: []string{"harness"}}
	stop := L1ArbitrationRecord{Decision: "stop", Reason: "task is complete; no further action is required", EvidenceIDs: []string{"harness"}}
	if err := ValidateArbitrationAgainstEvidence(stop, publication, critic); err == nil {
		t.Fatal("verified work was allowed to stop before Checker despite a continue recommendation")
	}
	proceed := stop
	proceed.Decision = "continue_checker"
	if err := ValidateArbitrationAgainstEvidence(proceed, publication, critic); err != nil {
		t.Fatalf("verified work could not proceed to Checker: %v", err)
	}
}

func TestValidateArbitrationAgainstEvidenceAllowsStopAfterHarnessFailure(t *testing.T) {
	publication := L3OutcomePublication{StopReason: "public-test-failed", EvidenceIDs: []string{"harness"}}
	critic := L2CriticRecord{Recommendation: "stop", EvidenceIDs: []string{"harness"}}
	record := L1ArbitrationRecord{Decision: "stop", Reason: "bounded attempts are exhausted", EvidenceIDs: []string{"harness"}}
	if err := ValidateArbitrationAgainstEvidence(record, publication, critic); err != nil {
		t.Fatalf("failed work could not stop: %v", err)
	}
}
