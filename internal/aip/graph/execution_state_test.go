package graph

import "testing"

func TestBuilderAttemptLedgerIsMonotonic(t *testing.T) {
	ledger := NewBuilderAttemptLedger(3)
	for attempt := 1; attempt <= 2; attempt++ {
		reservation, ok := ledger.Reserve("retry")
		if !ok || reservation.Attempt != attempt {
			t.Fatalf("reservation %d = %+v, ok=%t", attempt, reservation, ok)
		}
	}
	snapshot := ledger.Snapshot()
	if _, ok := ledger.Reserve("replan_l2"); !ok {
		t.Fatal("third reservation was unexpectedly rejected")
	}
	if len(snapshot.Reservations) != 2 {
		t.Fatalf("snapshot changed after a later reservation: %+v", snapshot)
	}
	if _, ok := ledger.Reserve("replan_l2"); ok || ledger.Remaining() != 0 {
		t.Fatalf("replan bypassed builder budget: %+v", ledger.Snapshot())
	}
}
