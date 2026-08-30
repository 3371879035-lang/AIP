package interactioneval

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestCostLedgerReservesAndReconcilesAgainstOneHardCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cost-ledger.json")
	ledger, err := OpenCostLedger(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Reserve("trial-a", 2); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Reconcile("trial-a", 1.25, "CNY", true); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Reserve("trial-b", 8.8); !errors.Is(err, ErrEvaluationBudgetExceeded) {
		t.Fatalf("reserve error = %v, want budget exceeded", err)
	}
	got, err := OpenCostLedger(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	view := got.Snapshot()
	if view.HardCap != 10 || view.Spent != 1.25 || view.Reserved != 0 || len(view.Entries) != 2 {
		t.Fatalf("ledger = %#v", view)
	}
}

func TestCostLedgerRejectsMissingPaidUsageAndKeepsTheReservation(t *testing.T) {
	ledger, err := OpenCostLedger(filepath.Join(t.TempDir(), "cost-ledger.json"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Reserve("trial-a", 1); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Reconcile("trial-a", 0, "CNY", false); !errors.Is(err, ErrEvaluationCostMissing) {
		t.Fatalf("reconcile error = %v, want missing cost", err)
	}
	if got := ledger.Snapshot(); got.Reserved != 1 || got.Spent != 0 {
		t.Fatalf("missing cost silently changed ledger: %#v", got)
	}
}

func TestCostLedgerRejectsNonCNYReconciliation(t *testing.T) {
	ledger, err := OpenCostLedger(filepath.Join(t.TempDir(), "cost-ledger.json"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Reserve("trial-a", 1); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Reconcile("trial-a", 0.25, "USD", true); !errors.Is(err, ErrEvaluationCurrencyMismatch) {
		t.Fatalf("reconcile error = %v, want currency mismatch", err)
	}
	if got := ledger.Snapshot(); got.Reserved != 1 || got.Spent != 0 {
		t.Fatalf("currency mismatch silently changed ledger: %#v", got)
	}
}

func TestCostLedgerCannotBeReopenedWithADifferentCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cost-ledger.json")
	if _, err := OpenCostLedger(path, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCostLedger(path, 9); err == nil {
		t.Fatal("ledger cap changed across batches")
	}
}

func TestNormalizeProfessionalBudgetRequiresBatchWithinGlobalCap(t *testing.T) {
	options, err := normalizeRunOptions(RunOptions{
		Mode: RunModePreflight, Suite: SuiteProfessional, Subject: SubjectAIP,
		OutputRoot: t.TempDir(), GlobalBudgetCNY: 10, BatchBudgetCNY: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if options.BatchBudgetCNY != 2 {
		t.Fatalf("batch budget = %v", options.BatchBudgetCNY)
	}
	_, err = normalizeRunOptions(RunOptions{
		Mode: RunModePreflight, Suite: SuiteProfessional, Subject: SubjectAIP,
		OutputRoot: t.TempDir(), GlobalBudgetCNY: 5, BatchBudgetCNY: 6,
	})
	if err == nil {
		t.Fatal("batch budget above global cap was accepted")
	}
}

func TestNormalizeRunOptionsCanonicalizesExplicitCurrencyRates(t *testing.T) {
	options, err := normalizeRunOptions(RunOptions{
		Mode: RunModePreflight, OutputRoot: t.TempDir(), CurrencyRatesToCNY: map[string]float64{"$": 7.2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := options.CurrencyRatesToCNY["USD"]; got != 7.2 {
		t.Fatalf("USD rate = %v", got)
	}
	if _, err := normalizeRunOptions(RunOptions{
		Mode: RunModePreflight, OutputRoot: t.TempDir(), CurrencyRatesToCNY: map[string]float64{"USD": -1},
	}); err == nil {
		t.Fatal("negative conversion rate was accepted")
	}
}
