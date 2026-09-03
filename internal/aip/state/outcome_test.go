package state_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

func TestStorePersistsIndependentOutcomeRecords(t *testing.T) {
	ctx := context.Background()
	workGovernor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	store := state.NewStore(t.TempDir())
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "input.txt"), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "result.txt"), []byte("result"), 0o600); err != nil {
		t.Fatal(err)
	}
	finished, err := workGovernor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAttempt(ctx, run, attempt, finished); err != nil {
		t.Fatal(err)
	}

	outcomeGovernor := outcome.NewGovernor()
	finding, err := outcomeGovernor.RecordHarnessFinding("evidence-1", contract, run, finished, outcome.Finding{
		ID: "finding-1", Condition: "requested behavior", Required: true, Status: outcome.FindingPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEvidence(ctx, contract, run, finished, finding); err != nil {
		t.Fatal(err)
	}
	acceptance, err := outcomeGovernor.Evaluate("acceptance-1", contract, run, finished, []outcome.EvidenceRecord{finding})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAcceptance(ctx, contract, run, finished, acceptance, []outcome.EvidenceRecord{finding}); err != nil {
		t.Fatal(err)
	}
	delivery, err := outcomeGovernor.OfferCandidate("delivery-1", run, finished, candidate, acceptance, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDeliveryCandidate(ctx, run, finished, acceptance, delivery); err != nil {
		t.Fatal(err)
	}

	loadedEvidence, err := store.LoadEvidence(outcomeGovernor, workGovernor, "run-1", "evidence-1")
	if err != nil || loadedEvidence.CandidateHash() != finished.CandidateHash() {
		t.Fatalf("LoadEvidence = %#v, %v", loadedEvidence, err)
	}
	loadedAcceptance, err := store.LoadAcceptance(outcomeGovernor, workGovernor, "run-1", "acceptance-1")
	if err != nil || loadedAcceptance.Strength() != outcome.Verified {
		t.Fatalf("LoadAcceptance = %#v, %v", loadedAcceptance, err)
	}
	loadedDelivery, err := store.LoadDelivery(outcomeGovernor, workGovernor, "run-1", "delivery-1")
	if err != nil || loadedDelivery.Status() != outcome.DeliveryCandidate {
		t.Fatalf("LoadDelivery = %#v, %v", loadedDelivery, err)
	}
	delivered, err := outcomeGovernor.ConfirmDelivery(loadedDelivery)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDelivery(ctx, loadedDelivery, delivered); err != nil {
		t.Fatal(err)
	}
	loadedDelivery, err = store.LoadDelivery(outcomeGovernor, workGovernor, "run-1", "delivery-1")
	if err != nil || loadedDelivery.Status() != outcome.Delivered || loadedDelivery.Strength() != outcome.Verified {
		t.Fatalf("LoadDelivery successor = %#v, %v", loadedDelivery, err)
	}
}
