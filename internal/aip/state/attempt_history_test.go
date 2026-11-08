package state_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

func attemptHistoryFixture(t testing.TB) (*state.Store, *work.Governor, work.RunRecord, work.AttemptRecord, string) {
	t.Helper()
	ctx := context.Background()
	wg, _, contract, run, attempt, grant := newRecords(t, "run-history")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 4; i++ {
		now := attempt.StartedAt().Add(time.Second)
		failed, err := wg.FailAttempt(run, attempt, "implementation failed", now)
		if err != nil {
			t.Fatal(err)
		}
		blocked, err := wg.BlockRun(run, "implementation failed", now)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SaveFailureAndBlock(ctx, run, attempt, failed, blocked); err != nil {
			t.Fatal(err)
		}
		resumed, next, err := wg.ResumeRun(blocked, now.Add(time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SaveResumption(ctx, blocked, resumed, next); err != nil {
			t.Fatal(err)
		}
		run, attempt = resumed, next
	}
	return store, wg, run, attempt, filepath.Join(root, "runs", run.ID())
}

func TestAttemptHistoryMatchesIndividualReads(t *testing.T) {
	store, wg, run, _, _ := attemptHistoryFixture(t)
	for _, bounds := range [][2]int{{1, 4}, {2, 3}, {1, 1}, {4, 4}} {
		got, err := store.LoadAttempts(wg, run.ID(), bounds[0], bounds[1])
		if err != nil {
			t.Fatal(err)
		}
		var want []work.AttemptRecord
		for sequence := bounds[0]; sequence <= bounds[1]; sequence++ {
			attempt, err := store.LoadAttempt(wg, run.ID(), sequence)
			if err != nil {
				t.Fatal(err)
			}
			want = append(want, attempt)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("range %v differs from individual reads", bounds)
		}
		for i, attempt := range got {
			wantStatus := work.AttemptFailed
			if attempt.Sequence() == 4 {
				wantStatus = work.AttemptRunning
			}
			if attempt.Sequence() != bounds[0]+i || attempt.Status() != wantStatus {
				t.Fatalf("wrong history order or state: %+v", attempt)
			}
		}
	}
	for _, bounds := range [][2]int{{0, 1}, {-1, 1}, {2, 1}, {1, 5}} {
		if got, err := store.LoadAttempts(wg, run.ID(), bounds[0], bounds[1]); err == nil || got != nil {
			t.Fatalf("invalid range %v returned %v, %v", bounds, got, err)
		}
	}
}

func TestAttemptHistoryPreservesCommitBoundaries(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupted=%t", interrupted), func(t *testing.T) {
			store, wg, run, attempt, dir := attemptHistoryFixture(t)
			now := attempt.StartedAt().Add(time.Second)
			var closed work.AttemptRecord
			var err error
			if interrupted {
				closed, err = wg.InterruptAttempt(run, attempt, "stopped", now)
			} else {
				closed, err = wg.FailAttempt(run, attempt, "failed", now)
			}
			if err != nil {
				t.Fatal(err)
			}
			write := func(name string, record any) {
				t.Helper()
				data, err := json.MarshalIndent(record, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, name), append(data, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			check := func(want work.AttemptRecord, count int) {
				t.Helper()
				got, err := store.LoadAttempts(wg, run.ID(), 1, count)
				if err != nil || len(got) != count || !reflect.DeepEqual(got[count-1], want) {
					t.Fatalf("history must end in committed Attempt: %v, %v", got, err)
				}
			}
			write("attempt-0004-v00000000000000000002.json", closed)
			check(attempt, 4)
			pending, found, err := store.PendingAttemptClosure(wg, run)
			if err != nil || !found || !reflect.DeepEqual(pending, closed) {
				t.Fatalf("pending closure lost: %v, %v, %v", pending, found, err)
			}
			blocked, err := wg.BlockRun(run, "stopped", now)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SaveRun(context.Background(), run, blocked); err != nil {
				t.Fatal(err)
			}
			check(closed, 4)
			resumed, next, err := wg.ResumeRun(blocked, now.Add(time.Second))
			if err != nil {
				t.Fatal(err)
			}
			write("attempt-0005-v00000000000000000001.json", next)
			check(closed, 4)
			if _, err := store.LoadAttempts(wg, run.ID(), 1, 5); err == nil {
				t.Fatal("uncommitted resumption leaked into history")
			}
			if err := store.SaveResumption(context.Background(), blocked, resumed, next); err != nil {
				t.Fatal(err)
			}
			check(next, 5)
		})
	}
}

func BenchmarkAttemptHistory(b *testing.B) {
	store, wg, run, _, _ := attemptHistoryFixture(b)
	for _, batch := range []bool{false, true} {
		b.Run(fmt.Sprintf("batch=%t", batch), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if batch {
					got, err := store.LoadAttempts(wg, run.ID(), 1, 4)
					if err != nil || len(got) != 4 {
						b.Fatalf("history: %v, %v", got, err)
					}
				} else {
					for sequence := 1; sequence <= 4; sequence++ {
						if _, err := store.LoadAttempt(wg, run.ID(), sequence); err != nil {
							b.Fatal(err)
						}
					}
				}
			}
		})
	}
}

func TestAttemptHistoryRejectsCorruptOrMissingRecords(t *testing.T) {
	for _, name := range []string{
		"run-v00000000000000000001.json", "run-v00000000000000000007.json",
		"task-contract-0001.json", "attempt-0001-v00000000000000000001.json",
		"attempt-0002-v00000000000000000001.json", "attempt-0004-v00000000000000000001.json",
	} {
		for _, missing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/missing=%t", name, missing), func(t *testing.T) {
				store, wg, run, _, dir := attemptHistoryFixture(t)
				path := filepath.Join(dir, name)
				var err error
				if missing {
					err = os.Remove(path)
				} else {
					err = os.WriteFile(path, []byte(`{"invalid":true}`), 0o600)
				}
				if err != nil {
					t.Fatal(err)
				}
				if got, err := store.LoadAttempts(wg, run.ID(), 1, 4); err == nil || got != nil {
					t.Fatalf("history accepted %s: %v, %v", name, got, err)
				}
			})
		}
	}
}

func TestAttemptHistorySubsetKeepsAuthenticationScope(t *testing.T) {
	for _, tc := range []struct {
		name      string
		file      string
		first     int
		last      int
		wantError bool
	}{
		{"unrelated_attempt", "attempt-0004-v00000000000000000001.json", 2, 3, false},
		{"initial_lineage", "attempt-0001-v00000000000000000001.json", 2, 3, true},
		{"initial_contract", "task-contract-0001.json", 2, 3, true},
		{"hidden_closure", "attempt-0004-v00000000000000000002.json", 4, 4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, wg, run, _, dir := attemptHistoryFixture(t)
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(`{"invalid":true}`), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := store.LoadAttempts(wg, run.ID(), tc.first, tc.last)
			if tc.wantError {
				if err == nil || got != nil {
					t.Fatalf("returned unauthenticated history: %v, %v", got, err)
				}
			} else if err != nil || len(got) != tc.last-tc.first+1 {
				t.Fatalf("unrelated Attempt changed selected history: %v, %v", got, err)
			}
		})
	}
}
