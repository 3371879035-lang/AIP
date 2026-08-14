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

func TestL2ReplanRecordRejectsChangedInputsAndUnsupportedActions(t *testing.T) {
	publication := L3OutcomePublication{EvidenceIDs: []string{"harness"}}
	critic := L2CriticRecord{Recommendation: "replan_l2", EvidenceIDs: []string{"harness"}}
	arbitration := L1ArbitrationRecord{Decision: "replan_l2", Reason: "replan", EvidenceIDs: []string{"harness"}}
	valid := L2ReplanRecord{
		PublicationHash: HashJSONOrEmpty(publication), CriticHash: HashJSONOrEmpty(critic), ArbitrationHash: HashJSONOrEmpty(arbitration),
		Action: "retry_l3", Reason: "L3 can repair the implementation", EvidenceIDs: []string{"harness"},
	}
	if err := ValidateL2ReplanRecord(valid, publication, critic, arbitration); err != nil {
		t.Fatalf("valid record rejected: %v", err)
	}
	valid.Action = "revise_acceptance"
	if err := ValidateL2ReplanRecord(valid, publication, critic, arbitration); err == nil {
		t.Fatal("L2 replan gained authority to revise frozen acceptance")
	}
}
