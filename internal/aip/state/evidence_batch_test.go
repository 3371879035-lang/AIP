package state_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
)

func TestEvidenceBatchAvoidsRepeatedWorkSetup(t *testing.T) {
	ctx := context.Background()
	wg, _, contract, run, attempt, grant := newRecords(t, "run-batch")
	og := outcome.NewGovernor()
	stores := []*state.Store{state.NewStore(t.TempDir()), state.NewStore(t.TempDir())}
	const rounds, size = 4, 12 // AllocsPerRun includes one warm-up invocation.
	groups := make([][]outcome.EvidenceRecord, rounds)
	for i := range groups {
		for j := range size {
			record, err := og.RecordExecutionFact(fmt.Sprintf("record-%02d-%02d", i, j), contract, run, attempt, execution.NewToolResultFact("read_file", "observed bytes", nil))
			if err != nil {
				t.Fatal(err)
			}
			groups[i] = append(groups[i], record)
		}
	}
	var allocations [2]float64
	for mode, store := range stores {
		if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
			t.Fatal(err)
		}
		i := 0
		allocations[mode] = testing.AllocsPerRun(rounds-1, func() {
			records := groups[i]
			i++
			if mode == 0 {
				for _, record := range records {
					if err := store.SaveEvidence(ctx, contract, run, attempt, record); err != nil {
						t.Fatal(err)
					}
				}
			} else if err := store.SaveEvidence(ctx, contract, run, attempt, records...); err != nil {
				t.Fatal(err)
			}
		})
		loaded, err := store.LoadAttemptEvidence(og, wg, run.ID(), 1)
		if err != nil || len(loaded) != rounds*size {
			t.Fatalf("lost persisted facts: count=%d err=%v", len(loaded), err)
		}
	}
	t.Logf("12 records: individual=%.0f batch=%.0f allocations", allocations[0], allocations[1])
	if allocations[1] >= allocations[0]*0.9 {
		t.Fatalf("batch still pays repeated work setup: individual=%.0f batch=%.0f", allocations[0], allocations[1])
	}
}

func TestEvidenceBatchPreservesWrittenPrefixAndRejectsInvalidWork(t *testing.T) {
	for _, fault := range []string{"none", "foreign_record", "duplicate_id", "cancelled", "cancel_after_first", "corrupt_run", "corrupt_attempt", "blocked_write"} {
		t.Run(fault, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			wg, _, contract, run, attempt, grant := newRecords(t, "run-batch")
			root := t.TempDir()
			store, og := state.NewStore(root), outcome.NewGovernor()
			if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
				t.Fatal(err)
			}
			var records []outcome.EvidenceRecord
			for i := range 3 {
				record, err := og.RecordExecutionFact(fmt.Sprintf("record-%d", i), contract, run, attempt, execution.NewToolResultFact("read_file", fmt.Sprint(i), nil))
				if err != nil {
					t.Fatal(err)
				}
				records = append(records, record)
			}
			callCtx := context.Context(ctx)
			want := 1
			switch fault {
			case "none":
				want = 3
			case "foreign_record":
				_, _, otherContract, otherRun, otherAttempt, _ := newRecords(t, "other-run")
				foreign, err := og.RecordExecutionFact("record-1", otherContract, otherRun, otherAttempt, execution.NewWorkerMessageFact("other work"))
				if err != nil {
					t.Fatal(err)
				}
				records[1] = foreign
			case "duplicate_id":
				records[1] = records[0]
			case "cancelled":
				want = 0
				cancel()
			case "cancel_after_first":
				callCtx = cancelAfterEvidence{Context: ctx, cancel: cancel, path: filepath.Join(root, "runs", run.ID(), "evidence-record-0.json")}
			case "blocked_write":
				if err := os.Mkdir(filepath.Join(root, "runs", run.ID(), "evidence-record-1.json"), 0700); err != nil {
					t.Fatal(err)
				}
			default:
				want = 0
				name := "run-v00000000000000000001.json"
				if fault == "corrupt_attempt" {
					name = "attempt-0001-v00000000000000000001.json"
				}
				if err := os.WriteFile(filepath.Join(root, "runs", run.ID(), name), []byte(`{}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			err := store.SaveEvidence(callCtx, contract, run, attempt, records...)
			if (err != nil) != (fault != "none") {
				t.Fatalf("batch error=%v for %s", err, fault)
			}
			for i := range 3 {
				path := filepath.Join(root, "runs", run.ID(), fmt.Sprintf("evidence-record-%d.json", i))
				data, err := os.ReadFile(path)
				if i >= want {
					if err == nil {
						t.Fatalf("wrote record %d after failed boundary", i)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				restored, err := og.RestoreEvidence(data)
				if err != nil || restored.ID() != records[i].ID() || restored.AttemptID() != attempt.ID() {
					t.Fatalf("lost original prefix identity: %+v %v", restored, err)
				}
			}
			if fault == "none" {
				loaded, err := store.LoadAttemptEvidence(og, wg, run.ID(), 1)
				if err != nil || len(loaded) != want {
					t.Fatalf("restart lost records: %d %v", len(loaded), err)
				}
			}
		})
	}
}

type cancelAfterEvidence struct {
	context.Context
	cancel context.CancelFunc
	path   string
}

func (c cancelAfterEvidence) Err() error {
	if _, err := os.Stat(c.path); err == nil {
		c.cancel()
	}
	return c.Context.Err()
}
