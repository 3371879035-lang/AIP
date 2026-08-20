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

func TestL2CriticFailureAssessmentMustMatchPublishedEvidence(t *testing.T) {
	publication := L3OutcomePublication{
		StopReason: "public-test-failed", TechnicalPass: false, ScopeValid: true,
		EvidenceIDs: []string{"harness"},
	}
	valid := L2CriticRecord{
		PublicationHash: HashJSONOrEmpty(publication), Recommendation: "inspect_runtime", EvidenceIDs: []string{"harness"},
		Assessment: &FailureEvidenceAssessment{
			FailureClass: FailureRuntimePath, EvidenceSufficient: false,
			CompetingExplanations:         []string{"candidate path mismatch", "mount mismatch"},
			MissingDiscriminatingEvidence: []string{"runtime mount receipt"},
			RecommendedAction:             "inspect_runtime", CodeChangeRequired: false, EvidenceIDs: []string{"harness"},
		},
	}
	if err := ValidateL2CriticRecord(valid, publication); err != nil {
		t.Fatalf("valid failed-attempt assessment rejected: %v", err)
	}

	missing := valid
	missing.Assessment = nil
	if err := ValidateL2CriticRecord(missing, publication); err == nil {
		t.Fatal("failed attempt reached L1 without a failure evidence assessment")
	}

	conflicting := valid
	conflicting.Recommendation = "retry_l3"
	if err := ValidateL2CriticRecord(conflicting, publication); err == nil {
		t.Fatal("critic recommendation could disagree with its assessment")
	}
}

func TestFallbackFailureEvidenceAssessmentReadsBothCommandStreams(t *testing.T) {
	publication := L3OutcomePublication{
		StopReason: "public-test-failed", EvidenceIDs: []string{"harness"},
		Commands: []PublicCommandEvidence{{
			ID: "moe-train", Stdout: "FutureWarning: old API", Stderr: "ModuleNotFoundError: No module named 'hok.common'",
		}},
	}
	assessment := FallbackFailureEvidenceAssessment(publication, "retry_l3")
	if assessment.FailureClass != FailureDependency || assessment.RecommendedAction != "research" || assessment.CodeChangeRequired {
		t.Fatalf("MoE dependency root cause was not preserved across streams: %#v", assessment)
	}

	publication.Commands[0] = PublicCommandEvidence{ID: "moe-train", Stderr: "No such file or directory: /workspace/hok"}
	assessment = FallbackFailureEvidenceAssessment(publication, "retry_l3")
	if assessment.FailureClass != FailureRuntimePath || assessment.RecommendedAction != "inspect_runtime" || assessment.EvidenceSufficient {
		t.Fatalf("runtime-path failure did not request a read-only inspection: %#v", assessment)
	}
}
