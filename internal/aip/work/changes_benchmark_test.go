package work

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func BenchmarkCandidateChanges(b *testing.B) {
	run, sealed, candidate := benchmarkSealedCandidate(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		changes, err := CandidateChanges(run, sealed, candidate)
		if err != nil || len(changes) != 1 || changes[0].Path != "added" || changes[0].CandidateHash != hashBytes([]byte("result")) {
			b.Fatalf("unexpected changes: %+v, %v", changes, err)
		}
	}
}

func BenchmarkRestoreSealed(b *testing.B) {
	run, sealed, candidate := benchmarkSealedCandidate(b)
	factory := NewCandidateFactory()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		restored, err := factory.RestoreSealed(run, sealed)
		if err != nil || restored.ID() != candidate.ID() || restored.SourceHash() != candidate.SourceHash() {
			b.Fatalf("restore changed identity: %+v, %v", restored, err)
		}
	}
}

func benchmarkSealedCandidate(b *testing.B) (RunRecord, AttemptRecord, Candidate) {
	b.Helper()
	source := b.TempDir()
	if err := os.WriteFile(filepath.Join(source, "data"), make([]byte, 8<<20), 0600); err != nil {
		b.Fatal(err)
	}
	g, run, attempt := benchmarkRunningWork(b, source)
	candidate, err := NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "added"), []byte("result"), 0600); err != nil {
		b.Fatal(err)
	}
	sealed, err := g.SucceedAttempt(run, attempt, candidate, time.Unix(2, 0))
	if err != nil {
		b.Fatal(err)
	}
	return run, sealed, candidate
}

func benchmarkRunningWork(b *testing.B, source string) (*Governor, RunRecord, AttemptRecord) {
	b.Helper()
	g := NewGovernor()
	contract, err := g.NewTaskContractRevision("run-benchmark", 1, ContractDraft{
		Goal: "update data", ObservableResults: []string{"updated data"},
	}, time.Unix(1, 0))
	if err != nil {
		b.Fatal(err)
	}
	run, err := g.NewRun(NewRunParams{
		ID: "run-benchmark", SourceWorkspace: source, ContractRevision: contract,
		AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: b.TempDir(), CreatedAt: time.Unix(1, 0),
	})
	if err != nil {
		b.Fatal(err)
	}
	attempt, err := g.NewAttempt(run, 1, time.Unix(1, 0))
	if err != nil {
		b.Fatal(err)
	}
	return g, run, attempt
}
