package state_test

import (
	"fmt"
	"testing"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

// Exercise real persisted history, excluding fixture creation from timings.
func BenchmarkCurrentWorkHistory(b *testing.B) {
	for _, count := range []int{8, 64} {
		b.Run(fmt.Sprintf("attempts=%d", count), func(b *testing.B) {
			s, g := state.NewStore(b.TempDir()), work.NewGovernor()
			run, attempt := correlatedWork(b, s, g, "run-history", "conversation", "initial")
			for i := 1; i < count; i++ {
				run, attempt = resumeCorrelatedWork(b, s, g, run, attempt, fmt.Sprintf("resume-%d", i))
			}
			og := outcome.NewGovernor()
			b.Run("contract", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					contract, err := s.LoadCurrentTaskContract(g, run.ID())
					if err != nil || contract.ID() != run.ContractRevisionID() {
						b.Fatalf("current contract = %v, %v", contract, err)
					}
				}
			})
			b.Run("evidence", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					records, err := s.LoadAttemptEvidence(og, g, run.ID(), count)
					if err != nil || len(records) != 0 {
						b.Fatalf("current evidence = %v, %v", records, err)
					}
				}
			})
		})
	}
}
