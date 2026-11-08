package outcome_test

import (
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

func TestDeliveryUpdatesPreservePreviousApplicationSnapshots(t *testing.T) {
	current, governor, initial, _ := deliveryForApply(t)
	changes, err := work.CandidateChanges(current.run, current.attempt, current.candidate)
	if err != nil {
		t.Fatal(err)
	}
	planned, err := governor.PlanApplication(initial, changes)
	if err != nil {
		t.Fatal(err)
	}
	if len(planned.ApplicationItems()) == 0 {
		t.Fatal("fixture needs an application item")
	}
	prepared, err := governor.PrepareApplicationItem(planned, 0, filepath.Join(t.TempDir(), "backup"))
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := governor.RecordApplicationItem(prepared, 0, outcome.ApplicationConflicted, "destination changed")
	if err != nil {
		t.Fatal(err)
	}
	if planned.ApplicationItems()[0].BackupPath != "" || prepared.ApplicationItems()[0].State != outcome.ApplicationPending || prepared.ApplicationItems()[0].Detail != "" {
		t.Fatal("updating progress mutated a previous snapshot")
	}
	exposed := recorded.ApplicationItems()
	exposed[0].Detail = "changed by caller"
	if recorded.ApplicationItems()[0].Detail != "destination changed" {
		t.Fatal("returned items expose mutable record storage")
	}
	for i, pair := range [][2]outcome.DeliveryRecord{{initial, planned}, {planned, prepared}, {prepared, recorded}} {
		if err := outcome.ValidateDeliverySuccessor(pair[0], pair[1]); err != nil {
			t.Fatalf("transition %d lost its authenticated predecessor: %v", i, err)
		}
	}
}

func TestCandidateDeliveryPreservesVerificationStrength(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	finding, err := governor.RecordHarnessFinding("evidence-1", current.contract, current.run, current.attempt, outcome.Finding{
		ID: "finding-1", Condition: "target environment check", Required: true, Status: outcome.FindingUnavailable,
	})
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, []outcome.EvidenceRecord{finding})
	if err != nil {
		t.Fatal(err)
	}
	if acceptance.Strength() != outcome.Unverified {
		t.Fatalf("Strength = %s", acceptance.Strength())
	}
	if _, err := governor.OfferCandidate("delivery-1", current.run, current.attempt, current.candidate, acceptance, nil); err == nil {
		t.Fatal("unverified candidate was offered without explicit limits")
	}
	delivery, err := governor.OfferCandidate(
		"delivery-1", current.run, current.attempt, current.candidate, acceptance,
		[]string{"target environment behavior is not verified"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if delivery.Status() != outcome.DeliveryCandidate || delivery.Strength() != outcome.Unverified {
		t.Fatalf("Delivery = %s/%s", delivery.Status(), delivery.Strength())
	}
	if _, err := governor.ConfirmDelivery(delivery); err == nil {
		t.Fatal("unplanned Delivery was confirmed")
	}
	planned, err := governor.PlanApplication(delivery, nil)
	if err != nil {
		t.Fatal(err)
	}
	delivered, err := governor.ConfirmDelivery(planned)
	if err != nil {
		t.Fatal(err)
	}
	if delivered.Status() != outcome.Delivered || delivered.Strength() != outcome.Unverified {
		t.Fatalf("confirmed Delivery upgraded facts: %s/%s", delivered.Status(), delivered.Strength())
	}
	if err := outcome.ValidateDeliverySuccessor(planned, delivered); err != nil {
		t.Fatalf("ValidateDeliverySuccessor: %v", err)
	}
}

func TestDeliveryRejectsCandidateChangedAfterAttemptWasSealed(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	finding, err := governor.RecordHarnessFinding("evidence-1", current.contract, current.run, current.attempt, outcome.Finding{
		ID: "finding-1", Condition: "the report exists", Required: true, Status: outcome.FindingPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, []outcome.EvidenceRecord{finding})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(current.candidate.WorkspacePath(), "late-change.txt"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := governor.OfferCandidate("delivery-1", current.run, current.attempt, current.candidate, acceptance, nil); err == nil {
		t.Fatal("Delivery accepted a candidate changed after Attempt sealing")
	}
}

func TestDeliveryRejectsAcceptanceFromAnotherRunLineage(t *testing.T) {
	governor := outcome.NewGovernor()
	current := newSucceededChain(t, "run-1")
	foreign := newSucceededChain(t, "run-1")
	finding, err := governor.RecordHarnessFinding("evidence-1", foreign.contract, foreign.run, foreign.attempt, outcome.Finding{
		ID: "finding-1", Condition: "the report exists", Required: true, Status: outcome.FindingPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := governor.Evaluate("acceptance-1", foreign.contract, foreign.run, foreign.attempt, []outcome.EvidenceRecord{finding})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := governor.OfferCandidate("delivery-1", current.run, current.attempt, current.candidate, acceptance, nil); err == nil {
		t.Fatal("Delivery accepted an Acceptance from another Run lineage")
	}
}
