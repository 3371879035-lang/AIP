package state_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
)

// Compare the old caller's repeated traversal with one batch over the same
// authenticated history. Neither path calls a model or executes user tools.
func BenchmarkAttemptEvidenceHistory(b *testing.B) {
	ctx := context.Background()
	wg, _, contract, run, attempt, grant := newRecords(b, "run-history")
	og, store := outcome.NewGovernor(), state.NewStore(b.TempDir())
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		b.Fatal(err)
	}
	sequences := []int{1, 2, 3, 4, 5, 6}
	for _, sequence := range sequences {
		for i := 0; i < 4; i++ {
			evidence, err := og.RecordExecutionFact(fmt.Sprintf("evidence-%d-%d", sequence, i), contract, run, attempt, execution.NewWorkerMessageFact("observed output"))
			if err != nil {
				b.Fatal(err)
			}
			if err := store.SaveEvidence(ctx, contract, run, attempt, evidence); err != nil {
				b.Fatal(err)
			}
		}
		if sequence == len(sequences) {
			break
		}
		now := run.UpdatedAt().Add(time.Second)
		failed, err := wg.FailAttempt(run, attempt, "retry", now)
		if err != nil {
			b.Fatal(err)
		}
		blocked, err := wg.BlockRun(run, "retry", now)
		if err != nil {
			b.Fatal(err)
		}
		if err := store.SaveFailureAndBlock(ctx, run, attempt, failed, blocked); err != nil {
			b.Fatal(err)
		}
		resumed, next, err := wg.ResumeRun(blocked, now.Add(time.Second))
		if err != nil {
			b.Fatal(err)
		}
		if err := store.SaveResumption(ctx, blocked, resumed, next); err != nil {
			b.Fatal(err)
		}
		run, attempt = resumed, next
	}
	for _, batch := range []bool{false, true} {
		b.Run(fmt.Sprintf("batch=%t", batch), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				count := 0
				if batch {
					records, err := store.LoadAttemptEvidence(og, wg, run.ID(), sequences...)
					if err != nil {
						b.Fatal(err)
					}
					count = len(records)
				} else {
					for _, sequence := range sequences {
						records, err := store.LoadAttemptEvidence(og, wg, run.ID(), sequence)
						if err != nil {
							b.Fatal(err)
						}
						count += len(records)
					}
				}
				if count != 24 {
					b.Fatalf("lost evidence: %d", count)
				}
			}
		})
	}
}
