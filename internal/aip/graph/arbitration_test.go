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
	if assessment.FailureClass != FailureDependency || assessment.RecommendedAction != "ask_user" || assessment.CodeChangeRequired {
		t.Fatalf("MoE dependency root cause was not preserved across streams: %#v", assessment)
	}

	publication.Commands[0] = PublicCommandEvidence{ID: "moe-train", Stderr: "No such file or directory: /workspace/hok"}
	assessment = FallbackFailureEvidenceAssessment(publication, "retry_l3")
	if assessment.FailureClass != FailureRuntimePath || assessment.RecommendedAction != "inspect_runtime" || assessment.EvidenceSufficient {
		t.Fatalf("runtime-path failure did not request a read-only inspection: %#v", assessment)
	}
}

func TestFallbackFailureEvidenceAssessmentPrefersCandidateLifecycleOverErrorText(t *testing.T) {
	publication := L3OutcomePublication{
		Attempt: 1, StopReason: "public-test-failed", EvidenceIDs: []string{"harness"},
		TargetLifecycle: []TargetLifecycle{{
			Path: "experiment/checkpoint.py", Kind: TargetExpectedCreate,
			BaselineStatus: TargetExpectedAbsentAtBaseline, CurrentStatus: TargetCandidateDisappeared,
		}},
		Commands: []PublicCommandEvidence{{
			ID: "verify", Stderr: "ModuleNotFoundError: No module named 'checkpoint'",
		}},
	}

	assessment := FallbackFailureEvidenceAssessment(publication, "retry_l3")

	if assessment.FailureClass != FailureImplementation || assessment.RepairScope != RepairLocal || assessment.RecommendedAction != "retry_l3" || !assessment.CodeChangeRequired {
		t.Fatalf("Host-owned candidate lifecycle was overridden by generic dependency text: %#v", assessment)
	}
}

func TestApplyHostFailureOwnershipOverridesDependencyClaimForMissingCandidateTarget(t *testing.T) {
	publication := L3OutcomePublication{
		Attempt: 2, StopReason: "public-test-failed", EvidenceIDs: []string{"harness"},
		TargetLifecycle: []TargetLifecycle{{
			Path: "experiment/checkpoint.py", Kind: TargetExpectedCreate,
			BaselineStatus: TargetExpectedAbsentAtBaseline, CurrentStatus: TargetCreationMissingAfterBuilder,
		}},
	}
	record := L2CriticRecord{
		PublicationHash: HashJSONOrEmpty(publication), Recommendation: "ask_user", EvidenceIDs: []string{"harness"},
		Assessment: &FailureEvidenceAssessment{
			FailureClass: FailureDependency, RepairScope: RepairNonCode, EvidenceSufficient: true,
			RecommendedAction: "ask_user", CodeChangeRequired: false, EvidenceIDs: []string{"harness"},
		},
	}

	got := ApplyHostFailureOwnership(publication, record)

	if got.Recommendation != "retry_l3" || got.Assessment == nil || got.Assessment.FailureClass != FailureImplementation || got.Assessment.RepairScope != RepairLocal || !got.Assessment.CodeChangeRequired {
		t.Fatalf("critic dependency claim overrode Host-owned candidate lifecycle: %#v", got)
	}
	if err := ValidateL2CriticRecord(got, publication); err != nil {
		t.Fatalf("Host lifecycle ownership produced an invalid critic record: %v", err)
	}
}

func TestApplyHostFailureOwnershipStopsIntrinsicAcceptanceFailure(t *testing.T) {
	publication := L3OutcomePublication{
		StopReason:         "public-test-failed",
		AcceptancePaths:    []string{"experiments/test_probe.py"},
		WorkerChangedPaths: []string{"experiments/train.py"},
		EvidenceIDs:        []string{"harness"},
		Commands: []PublicCommandEvidence{{
			ID:     "unittest",
			Stdout: "Traceback (most recent call last):\n  File \"/workspace/experiments/test_probe.py\", line 42, in test_contract\n    cls.text\nNameError: name 'cls' is not defined",
		}},
	}
	record := L2CriticRecord{
		PublicationHash: HashJSONOrEmpty(publication),
		Findings:        []string{"L3 should repair the failing test"},
		Recommendation:  "retry_l3",
		EvidenceIDs:     []string{"harness"},
		Assessment: &FailureEvidenceAssessment{
			FailureClass: FailureImplementation, EvidenceSufficient: true,
			RecommendedAction: "retry_l3", CodeChangeRequired: true, EvidenceIDs: []string{"harness"},
		},
	}

	got := ApplyHostFailureOwnership(publication, record)
	if got.Recommendation != "stop" || got.Assessment == nil || got.Assessment.FailureClass != FailureAcceptance || got.Assessment.CodeChangeRequired {
		t.Fatalf("intrinsic acceptance failure was allowed to consume another Builder attempt: %#v", got)
	}
	if err := ValidateL2CriticRecord(got, publication); err != nil {
		t.Fatalf("Host-owned acceptance assessment is invalid: %v", err)
	}
}

func TestApplyHostFailureOwnershipDoesNotClaimWorkerFailure(t *testing.T) {
	publication := L3OutcomePublication{
		StopReason:         "public-test-failed",
		AcceptancePaths:    []string{"experiments/test_probe.py"},
		WorkerChangedPaths: []string{"experiments/train.py"},
		EvidenceIDs:        []string{"harness"},
		Commands: []PublicCommandEvidence{{
			ID:     "unittest",
			Stderr: "Traceback (most recent call last):\n  File \"/workspace/experiments/test_probe.py\", line 10, in test_contract\n  File \"/workspace/experiments/train.py\", line 8, in run\n    missing_name\nNameError: name 'missing_name' is not defined",
		}},
	}
	record := L2CriticRecord{Recommendation: "retry_l3", Assessment: &FailureEvidenceAssessment{
		FailureClass: FailureImplementation, EvidenceSufficient: true,
		RecommendedAction: "retry_l3", CodeChangeRequired: true, EvidenceIDs: []string{"harness"},
	}}

	got := ApplyHostFailureOwnership(publication, record)
	if got.Recommendation != "retry_l3" || got.Assessment.FailureClass != FailureImplementation {
		t.Fatalf("worker failure was incorrectly reassigned to frozen acceptance: %#v", got)
	}
}

func TestApplyHostFailureOwnershipDoesNotClaimUnownedHelperFailure(t *testing.T) {
	publication := L3OutcomePublication{
		StopReason:      "public-test-failed",
		AcceptancePaths: []string{"experiments/test_probe.py"},
		EvidenceIDs:     []string{"harness"},
		Commands: []PublicCommandEvidence{{
			ID:     "unittest",
			Stderr: "Traceback (most recent call last):\n  File \"/workspace/experiments/test_probe.py\", line 10, in test_contract\n  File \"/workspace/shared/helper.py\", line 8, in run\n    missing_name\nNameError: name 'missing_name' is not defined",
		}},
	}
	record := L2CriticRecord{Recommendation: "retry_l3", Assessment: &FailureEvidenceAssessment{
		FailureClass: FailureImplementation, EvidenceSufficient: true,
		RecommendedAction: "retry_l3", CodeChangeRequired: true, EvidenceIDs: []string{"harness"},
	}}

	got := ApplyHostFailureOwnership(publication, record)
	if got.Recommendation != "retry_l3" || got.Assessment.FailureClass != FailureImplementation {
		t.Fatalf("unowned helper failure was incorrectly reassigned to frozen acceptance: %#v", got)
	}
}

func TestApplyHostFailureOwnershipDoesNotOverrideAssertionFailure(t *testing.T) {
	publication := L3OutcomePublication{
		StopReason:      "public-test-failed",
		AcceptancePaths: []string{"experiments/test_probe.py"},
		EvidenceIDs:     []string{"harness"},
		Commands: []PublicCommandEvidence{{
			ID:     "unittest",
			Stdout: "Traceback (most recent call last):\n  File \"/workspace/experiments/test_probe.py\", line 42, in test_contract\n    self.assertEqual(actual, expected)\nAssertionError: 1 != 2",
		}},
	}
	record := L2CriticRecord{Recommendation: "retry_l3", Assessment: &FailureEvidenceAssessment{
		FailureClass: FailureImplementation, EvidenceSufficient: true,
		RecommendedAction: "retry_l3", CodeChangeRequired: true, EvidenceIDs: []string{"harness"},
	}}

	got := ApplyHostFailureOwnership(publication, record)
	if got.Recommendation != "retry_l3" || got.Assessment.FailureClass != FailureImplementation {
		t.Fatalf("ordinary acceptance assertion was mistaken for a broken acceptance asset: %#v", got)
	}
}
