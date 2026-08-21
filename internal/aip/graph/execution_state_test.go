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

func TestExecutionAuthoritiesRestoreFromSnapshot(t *testing.T) {
	ledger := NewBuilderAttemptLedgerFromSnapshot(BuilderAttemptLedgerSnapshot{
		Version: ExecutionStateVersion,
		Limit:   3,
		Reservations: []BuilderAttemptReservation{
			{Attempt: 1, Reason: "initial"},
			{Attempt: 2, Reason: "repair"},
		},
	})
	reservation, ok := ledger.Reserve("final-repair")
	if !ok || reservation.Attempt != 3 || ledger.Remaining() != 0 {
		t.Fatalf("restored ledger lost monotonic authority: reservation=%#v snapshot=%#v", reservation, ledger.Snapshot())
	}

	checkpoint := CandidateCheckpoint{Version: ExecutionStateVersion, Attempt: 2, CumulativePatchSHA256: "patch", ChangedPaths: []string{"b.go", "a.go"}}
	store := NewCandidateCheckpointStoreFromSnapshot(&checkpoint)
	restored, ok := store.Current()
	if !ok || restored.Attempt != 2 || restored.CumulativePatchSHA256 != "patch" || len(restored.ChangedPaths) != 2 {
		t.Fatalf("restored checkpoint lost candidate authority: %#v", restored)
	}
}
