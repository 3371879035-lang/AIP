package state_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/execution"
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
		ID: "finding-1", Condition: "the report exists", Required: true, Status: outcome.FindingPass,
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
	completed, err := workGovernor.CompleteRun(run, acceptance.ID(), time.Unix(102, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := outcomeGovernor.OfferCandidate("delivery-1", completed, finished, candidate, acceptance, nil)
	if err != nil {
		t.Fatal(err)
	}
	completed, err = workGovernor.AttachOutcome(completed, acceptance.ID(), delivery.ID())
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a process ending after the retry-safe Delivery write but before
	// the authoritative Run commit.
	if err := store.SaveDeliveryCandidate(ctx, run, finished, acceptance, delivery); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishRunOutcome(ctx, run, completed, finished, acceptance, delivery); err != nil {
		t.Fatal(err)
	}
	loadedRun, err := store.LoadRun(workGovernor, "run-1")
	if err != nil || loadedRun.Status() != work.RunCompleted || len(loadedRun.DeliveryRecordIDs()) != 1 {
		t.Fatalf("LoadRun = %#v, %v", loadedRun, err)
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
	planned, err := outcomeGovernor.PlanApplication(loadedDelivery, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDelivery(ctx, loadedDelivery, planned); err != nil {
		t.Fatal(err)
	}
	delivered, err := outcomeGovernor.ConfirmDelivery(planned)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDelivery(ctx, planned, delivered); err != nil {
		t.Fatal(err)
	}
	loadedDelivery, err = store.LoadDelivery(outcomeGovernor, workGovernor, "run-1", "delivery-1")
	if err != nil || loadedDelivery.Status() != outcome.Delivered || loadedDelivery.Strength() != outcome.Verified {
		t.Fatalf("LoadDelivery successor = %#v, %v", loadedDelivery, err)
	}
}

func TestStoreLoadsAuthenticatedEvidenceByHistoricalAttempt(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt1, grant := newRecords(t, "run-1")
	store := state.NewStore(t.TempDir())
	if err := store.SaveInitialWork(ctx, contract, run, attempt1, grant); err != nil {
		t.Fatal(err)
	}
	outcomeGovernor := outcome.NewGovernor()

	failed1, _ := governor.FailAttempt(run, attempt1, "same edit failed", time.Unix(101, 0).UTC())
	blocked1, _ := governor.BlockRun(run, "execution did not finish", time.Unix(101, 0).UTC())
	if err := store.SaveFailureAndBlock(ctx, run, attempt1, failed1, blocked1); err != nil {
		t.Fatal(err)
	}
	firstEvidence, err := outcomeGovernor.RecordExecutionFact(
		"failure-1", contract, blocked1, failed1, execution.NewExecutionErrorFact(assertionError("same edit failed")),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEvidence(ctx, contract, blocked1, failed1, firstEvidence); err != nil {
		t.Fatal(err)
	}

	run2, attempt2, _ := governor.ResumeRun(blocked1, time.Unix(102, 0).UTC())
	if err := store.SaveResumption(ctx, blocked1, run2, attempt2); err != nil {
		t.Fatal(err)
	}
	failed2, _ := governor.FailAttempt(run2, attempt2, "same edit failed", time.Unix(103, 0).UTC())
	blocked2, _ := governor.BlockRun(run2, "execution did not finish", time.Unix(103, 0).UTC())
	if err := store.SaveFailureAndBlock(ctx, run2, attempt2, failed2, blocked2); err != nil {
		t.Fatal(err)
	}
	secondEvidence, err := outcomeGovernor.RecordExecutionFact(
		"failure-2", contract, blocked2, failed2, execution.NewExecutionErrorFact(assertionError("same edit failed")),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEvidence(ctx, contract, blocked2, failed2, secondEvidence); err != nil {
		t.Fatal(err)
	}
	diagnosis := outcome.RepairDiagnosis{
		Scope: outcome.RepairLocal, Explanation: "the same bounded edit failed", NextStep: "rebuild that edit",
		FailureFingerprint: "sha256:abc", AttemptIDs: []string{failed1.ID(), failed2.ID()},
		Metrics: outcome.PatchMetrics{SameFailureCount: 2}, EvidenceIDs: []string{firstEvidence.ID(), secondEvidence.ID()},
	}
	diagnosisEvidence, err := outcomeGovernor.RecordRepairDiagnosis("diagnosis-1", contract, blocked2, failed2, diagnosis)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEvidence(ctx, contract, blocked2, failed2, diagnosisEvidence); err != nil {
		t.Fatal(err)
	}

	loadedFirst, err := store.LoadAttemptEvidence(outcomeGovernor, governor, run.ID(), 1)
	if err != nil || len(loadedFirst) != 1 || loadedFirst[0].ID() != "failure-1" {
		t.Fatalf("Attempt 1 Evidence = %+v, %v", loadedFirst, err)
	}
	loadedSecond, err := store.LoadAttemptEvidence(outcomeGovernor, governor, run.ID(), 2)
	if err != nil || len(loadedSecond) != 2 {
		t.Fatalf("Attempt 2 Evidence = %+v, %v", loadedSecond, err)
	}
	loadedDiagnosis, ok := loadedSecond[0].RepairDiagnosis()
	if !ok {
		loadedDiagnosis, ok = loadedSecond[1].RepairDiagnosis()
	}
	if !ok || loadedDiagnosis.Scope != outcome.RepairLocal || loadedDiagnosis.AttemptIDs[0] != failed1.ID() {
		t.Fatalf("restored diagnosis = %+v, %v", loadedDiagnosis, ok)
	}
}

type assertionError string

func (e assertionError) Error() string { return string(e) }
