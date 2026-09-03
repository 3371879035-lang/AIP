package outcome_test

import (
	"testing"

	"reasonix/internal/aip/outcome"
)

func TestAcceptanceRejectsEvidenceFromAnotherRunLineage(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	foreign := newSucceededChain(t, "run-1")
	record, err := governor.RecordHarnessFinding("evidence-1", foreign.contract, foreign.run, foreign.attempt, outcome.Finding{
		ID: "finding-1", Condition: "condition", Required: true, Status: outcome.FindingPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, []outcome.EvidenceRecord{record}); err == nil {
		t.Fatal("Acceptance consumed Evidence from another Run lineage")
	}
}

func TestAcceptanceRequiresHarnessEvidence(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	if _, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, nil); err == nil {
		t.Fatal("Acceptance accepted an empty Evidence set")
	}
}
