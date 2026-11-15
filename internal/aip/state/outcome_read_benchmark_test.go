package state_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

func BenchmarkOutcomeRead(b *testing.B) {
	for _, count := range []int{1, 32} {
		b.Run(fmt.Sprintf("attempts=%d", count), func(b *testing.B) { benchmarkOutcomeRead(b, count) })
	}
}

func benchmarkOutcomeRead(b *testing.B, count int) {
	ctx := context.Background()
	wg, _, contract, run, attempt, grant := newRecords(b, "run-outcome-read")
	og, store := outcome.NewGovernor(), state.NewStore(b.TempDir())
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		b.Fatal(err)
	}
	for i := 1; i < count; i++ {
		run, attempt = resumeCorrelatedWork(b, store, wg, run, attempt, fmt.Sprintf("resume-%d", i))
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	finished, err := wg.SucceedAttempt(run, attempt, candidate, run.UpdatedAt().Add(time.Second))
	if err != nil {
		b.Fatal(err)
	}
	if err := store.SaveAttempt(ctx, run, attempt, finished); err != nil {
		b.Fatal(err)
	}
	finding, err := og.RecordHarnessFinding("finding", contract, run, finished, outcome.Finding{
		ID: "finding", Condition: "the report exists", Required: true, Status: outcome.FindingPass,
	})
	if err != nil {
		b.Fatal(err)
	}
	evidence := []outcome.EvidenceRecord{finding}
	for i := 0; i < 64; i++ {
		record, err := og.RecordExecutionFact(fmt.Sprintf("message-%03d", i), contract, run, finished, execution.NewWorkerMessageFact("public progress"))
		if err != nil {
			b.Fatal(err)
		}
		evidence = append(evidence, record)
	}
	if err := store.SaveEvidence(ctx, contract, run, finished, evidence...); err != nil {
		b.Fatal(err)
	}
	acceptance, err := og.Evaluate("acceptance", contract, run, finished, evidence)
	if err != nil {
		b.Fatal(err)
	}
	completed, err := wg.CompleteRun(run, acceptance.ID(), run.UpdatedAt().Add(2*time.Second))
	if err != nil {
		b.Fatal(err)
	}
	delivery, err := og.OfferCandidate("delivery", completed, finished, candidate, acceptance, nil)
	if err != nil {
		b.Fatal(err)
	}
	completed, err = wg.AttachOutcome(completed, acceptance.ID(), delivery.ID())
	if err != nil {
		b.Fatal(err)
	}
	if err := store.PublishRunOutcome(ctx, contract, run, completed, finished, acceptance, evidence, delivery); err != nil {
		b.Fatal(err)
	}
	for _, combined := range []bool{false, true} {
		b.Run(fmt.Sprintf("combined=%t", combined), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				if combined {
					d, a, e, err := store.LoadRunOutcome(og, wg, completed)
					if err != nil || d == nil || a == nil || d.ID() != delivery.ID() || a.ID() != acceptance.ID() || len(e) != len(evidence) {
						b.Fatalf("combined outcome: %v", err)
					}
				} else {
					d, err := store.LoadDelivery(og, wg, run.ID(), delivery.ID())
					if err != nil || d.ID() != delivery.ID() {
						b.Fatalf("delivery: %v", err)
					}
					a, err := store.LoadAcceptance(og, wg, run.ID(), acceptance.ID())
					if err != nil || a.ID() != acceptance.ID() {
						b.Fatalf("acceptance: %v", err)
					}
					e, err := store.LoadAttemptEvidence(og, wg, run.ID(), attempt.Sequence())
					if err != nil || len(e) != len(evidence) {
						b.Fatalf("evidence: %v", err)
					}
				}
			}
		})
	}
}
