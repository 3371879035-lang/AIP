package graph

import "testing"

func TestSecondFailureRequiresConsistentRepairScope(t *testing.T) {
	publication := L3OutcomePublication{Attempt: 2, StopReason: "verification-failed", EvidenceIDs: []string{"harness"}}
	tests := []struct {
		name   string
		scope  RepairScope
		action string
		ok     bool
	}{
		{name: "local", scope: RepairLocal, action: "retry_l3", ok: true},
		{name: "structural", scope: RepairStructural, action: "replan_l2", ok: true},
		{name: "non-code", scope: RepairNonCode, action: "ask_user", ok: true},
		{name: "semantic", scope: RepairSemantic, action: "stop", ok: true},
		{name: "unknown", scope: RepairUnknown, action: "inspect_runtime", ok: true},
		{name: "no-change", scope: RepairNoChange, action: "stop", ok: true},
		{name: "missing", action: "retry_l3", ok: false},
		{name: "mismatch", scope: RepairStructural, action: "retry_l3", ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			evidenceSufficient := true
			if tc.scope == RepairUnknown {
				evidenceSufficient = false
			}
			record := L2CriticRecord{
				PublicationHash: HashJSONOrEmpty(publication), Recommendation: tc.action, EvidenceIDs: []string{"harness"},
				Assessment: &FailureEvidenceAssessment{
					FailureClass: FailureImplementation, RepairScope: tc.scope, EvidenceSufficient: evidenceSufficient,
					RecommendedAction: tc.action, CodeChangeRequired: tc.scope == RepairLocal || tc.scope == RepairStructural,
					EvidenceIDs: []string{"harness"},
				},
			}
			err := ValidateL2CriticRecord(record, publication)
			if (err == nil) != tc.ok {
				t.Fatalf("ValidateL2CriticRecord() error=%v want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestSecondFailureFallbackCannotAuthorizeFinalCodeAttempt(t *testing.T) {
	publication := L3OutcomePublication{
		Attempt: 2, StopReason: "verification-failed", EvidenceIDs: []string{"harness"},
		Commands: []PublicCommandEvidence{{ID: "test", Stderr: "AssertionError: output differs"}},
	}
	assessment := FallbackFailureEvidenceAssessment(publication, "retry_l3")
	if assessment.RepairScope != RepairUnknown || assessment.RecommendedAction != "inspect_runtime" || assessment.CodeChangeRequired {
		t.Fatalf("fallback authorized a third write without isolated diagnosis: %#v", assessment)
	}
}
