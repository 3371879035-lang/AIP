package outcome_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

// An optional source tree is read only and copied into the disposable fixture.
// The default fixture is fixed so before/after runs use identical bytes.
func BenchmarkVerificationWorkspace(b *testing.B) {
	benchmarkVerificationWorkspace(b, 1)
}

func BenchmarkVerificationProjectWorkspace(b *testing.B) {
	benchmarkVerificationWorkspace(b, 256)
}

func benchmarkVerificationWorkspace(b *testing.B, files int) {
	c := newSucceededChainWithInputs(b, "run-benchmark", work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
	}, nil, func(candidate work.Candidate) {
		var err error
		if source := os.Getenv("AIP_BENCH_SOURCE"); source != "" {
			err = os.CopyFS(filepath.Join(candidate.WorkspacePath(), "project"), os.DirFS(source))
		} else {
			data := make([]byte, (8<<20)/files)
			for i := 0; i < files; i++ {
				data[0] = byte(i)
				err = os.WriteFile(filepath.Join(candidate.WorkspacePath(), fmt.Sprintf("data-%03d", i)), data, 0o600)
				if err != nil {
					break
				}
			}
		}
		if err != nil {
			b.Fatal(err)
		}
	})
	grant, err := authority.NewGovernor().NewRunGrant(c.run.AuthorityGrantID(), c.run, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
		ReadRoots:    []string{c.candidate.WorkspacePath()}, DisclosureRoots: []string{c.candidate.WorkspacePath()},
	})
	if err != nil {
		b.Fatal(err)
	}
	factory, err := outcome.NewVerificationWorkspaceFactory(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	r := outcome.VerifyRequest{Run: c.run, Attempt: c.attempt, Candidate: c.candidate, Contract: c.contract, Authority: grant}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		workspace, err := factory.Create(r)
		b.StopTimer()
		if err != nil {
			b.Fatal(err)
		}
		if err := workspace.Close(); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
	}
}
