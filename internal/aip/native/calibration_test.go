package native

import (
	"testing"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestSyntheticRunCannotMasqueradeAsRealWorkerEvidence(t *testing.T) {
	coordinator := &Coordinator{WorkerKind: "reasonix", Model: "deepseek-v4-flash", SyntheticProvider: "fixture-scripted"}
	record := coordinator.buildCapabilityRecord(
		aipruntime.ExecutionResult{State: contract.StateReady, Receipt: aipruntime.VerificationReceipt{HarnessVerified: true}},
		"program-hash", "file-advisor", contract.ScopeProposal{Risk: contract.ScopeLow},
		contract.ComplexityAssessment{Level: contract.ComplexityStandard}, deliveryOutcome{},
	)
	if record.EvidenceClass != "synthetic" || record.Worker != "mock" || record.SyntheticProvider != "fixture-scripted" {
		t.Fatalf("synthetic record = %+v", record)
	}
}

func TestRealCapabilityRecordKeepsTechnicalAndUserAcceptanceSeparate(t *testing.T) {
	coordinator := &Coordinator{WorkerKind: "aider", Model: "deepseek-v4-flash"}
	record := coordinator.buildCapabilityRecord(
		aipruntime.ExecutionResult{State: contract.StateReady, Receipt: aipruntime.VerificationReceipt{HarnessVerified: true}},
		"program-hash", "bug-fix", contract.ScopeProposal{Risk: contract.ScopeLow},
		contract.ComplexityAssessment{Level: contract.ComplexityStandard}, deliveryOutcome{Decision: contract.DeliveryKeep},
	)
	if record.EvidenceClass != "real" || !record.TechnicalVerified || record.UserAcceptanceKnown || record.UserAccepted {
		t.Fatalf("real record = %+v", record)
	}
}
