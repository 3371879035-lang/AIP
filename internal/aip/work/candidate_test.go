package work_test

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/work"
)

func TestCandidateFactoryCopiesWithoutMutatingSource(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	if err := os.MkdirAll(filepath.Join(source, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "nested", "config.json"), []byte(`{"enabled":false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	before := treeHash(t, source)
	governor, run, attempt := newRunningAttempt(t, "run-1")
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := filepath.Join(run.CandidateWorkspaceRoot(), "candidates", "run-1", "attempt-0001", "workspace")
	if candidate.WorkspacePath() != want {
		t.Fatalf("workspace = %q, want %q", candidate.WorkspacePath(), want)
	}
	if candidate.SourceHash() == "" {
		t.Fatal("candidate did not retain its verified source snapshot hash")
	}
	if _, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC()); err != nil {
		t.Fatalf("candidate ID cannot link to its Attempt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "nested", "config.json"), []byte(`{"enabled":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := treeHash(t, source); got != before {
		t.Fatalf("source changed: before %s after %s", before, got)
	}
}

func TestCandidateFactoryContinuesFailedAttemptIntoDistinctWorkspace(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "progress.txt"), []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := treeHash(t, source)
	governor, run, attempt := newRunningAttempt(t, "run-1")
	factory := work.NewCandidateFactory()
	first, err := factory.Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first.WorkspacePath(), "progress.txt"), []byte("attempt one"), 0o644); err != nil {
		t.Fatal(err)
	}
	failed, err := governor.FailAttempt(run, attempt, "provider unavailable", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := governor.BlockRun(run, "provider unavailable", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	resumed, next, err := governor.ResumeRun(blocked, time.Unix(102, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	continued, err := factory.Continue(resumed, failed, next)
	if err != nil {
		t.Fatalf("Continue: %v", err)
	}
	if continued.WorkspacePath() == first.WorkspacePath() {
		t.Fatal("continuation reused the mutable failed workspace")
	}
	data, err := os.ReadFile(filepath.Join(continued.WorkspacePath(), "progress.txt"))
	if err != nil || string(data) != "attempt one" {
		t.Fatalf("continued bytes = %q, %v", data, err)
	}
	if got := treeHash(t, source); got != before {
		t.Fatalf("source changed: before %s after %s", before, got)
	}
	recovered, err := factory.Continue(resumed, failed, next)
	if err != nil {
		t.Fatalf("matching interrupted continuation was not reusable: %v", err)
	}
	if recovered.WorkspacePath() != continued.WorkspacePath() || recovered.SourceHash() != continued.SourceHash() {
		t.Fatalf("recovered candidate = %+v, want %+v", recovered, continued)
	}
	if err := os.WriteFile(filepath.Join(continued.WorkspacePath(), "progress.txt"), []byte("different continuation"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := factory.Continue(resumed, failed, next); err == nil {
		t.Fatal("mismatched interrupted continuation was reused")
	}
}

func TestCandidateFactoryContinuesInterruptedAttempt(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "progress.txt"), []byte("preserved before crash"), 0o644); err != nil {
		t.Fatal(err)
	}
	governor, run, attempt := newRunningAttempt(t, "run-1")
	factory := work.NewCandidateFactory()
	first, err := factory.Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first.WorkspacePath(), "progress.txt"), []byte("preserved during execution"), 0o644); err != nil {
		t.Fatal(err)
	}
	interrupted, err := governor.InterruptAttempt(run, attempt, "process stopped", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := governor.BlockRun(run, "execution was interrupted", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	resumed, next, err := governor.ResumeRun(blocked, time.Unix(102, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	continued, err := factory.Continue(resumed, interrupted, next)
	if err != nil {
		t.Fatalf("Continue interrupted Attempt: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(continued.WorkspacePath(), "progress.txt"))
	if err != nil || string(data) != "preserved during execution" {
		t.Fatalf("continued bytes = %q, %v", data, err)
	}
}

func TestCandidateFactoryRestoresSealedCandidate(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "result.txt"), []byte("sealed"), 0o600); err != nil {
		t.Fatal(err)
	}
	governor, run, attempt := newRunningAttempt(t, "run-1")
	factory := work.NewCandidateFactory()
	candidate, err := factory.Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	succeeded, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	restored, err := factory.RestoreSealed(run, succeeded)
	if err != nil {
		t.Fatalf("RestoreSealed: %v", err)
	}
	if restored.ID() != succeeded.CandidateID() || restored.WorkspacePath() != candidate.WorkspacePath() {
		t.Fatalf("restored Candidate = %+v", restored)
	}
	if err := work.ValidateSealedCandidate(run, succeeded, restored); err != nil {
		t.Fatalf("restored Candidate is not sealed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "result.txt"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := factory.RestoreSealed(run, succeeded); err == nil {
		t.Fatal("changed sealed Candidate was restored")
	}
}

func TestCandidateFactoryMigratesP1SealedCandidateWithoutBaseline(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "result.txt"), []byte("sealed"), 0o600); err != nil {
		t.Fatal(err)
	}
	governor, run, attempt := newRunningAttempt(t, "run-legacy-sealed")
	factory := work.NewCandidateFactory()
	candidate, err := factory.Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	succeeded, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	removeCandidateBaseline(t, run)
	restored, err := factory.RestoreSealed(run, succeeded)
	if err != nil {
		t.Fatalf("restore P1 candidate: %v", err)
	}
	if restored.SourcePath() != restored.WorkspacePath() || restored.BaselinePath() == "" {
		t.Fatalf("migrated P1 candidate = %+v", restored)
	}
}

func TestCandidateFactoryMigratesP1FailedCandidateBeforeContinuation(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "progress.txt"), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	governor, run, attempt := newRunningAttempt(t, "run-legacy-failed")
	factory := work.NewCandidateFactory()
	candidate, err := factory.Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "progress.txt"), []byte("legacy progress"), 0o600); err != nil {
		t.Fatal(err)
	}
	failed, err := governor.FailAttempt(run, attempt, "old failure", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := governor.BlockRun(run, "old failure", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	resumed, next, err := governor.ResumeRun(blocked, time.Unix(102, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	removeCandidateBaseline(t, run)
	continued, err := factory.Continue(resumed, failed, next)
	if err != nil {
		t.Fatalf("continue P1 candidate: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(continued.WorkspacePath(), "progress.txt"))
	if err != nil || string(data) != "legacy progress" {
		t.Fatalf("continued P1 bytes = %q, %v", data, err)
	}
}

func removeCandidateBaseline(t *testing.T, run work.RunRecord) {
	t.Helper()
	parent := filepath.Join(run.CandidateWorkspaceRoot(), "candidates", run.ID())
	for _, name := range []string{"baseline", "baseline.json"} {
		if err := os.RemoveAll(filepath.Join(parent, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAttemptSuccessRequiresItsOwnedCandidate(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "input.txt"), []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	governor, firstRun, firstAttempt := newRunningAttempt(t, "run-1")
	candidate, err := work.NewCandidateFactory().Create(firstRun, firstAttempt, source)
	if err != nil {
		t.Fatal(err)
	}
	secondRun := newRun(t, governor, "run-2")
	secondAttempt, err := governor.NewAttempt(secondRun, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := governor.SucceedAttempt(secondRun, secondAttempt, candidate, time.Unix(101, 0).UTC()); err == nil {
		t.Fatal("Candidate from another Run completed this Attempt")
	}
	if _, err := governor.SucceedAttempt(secondRun, secondAttempt, work.Candidate{}, time.Unix(101, 0).UTC()); err == nil {
		t.Fatal("unowned Candidate completed this Attempt")
	}
}

func TestAttemptSuccessRequiresRunCandidateRoot(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "input.txt"), []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	governor := work.NewGovernor()
	contract := newContract(t, governor, "run-1")
	newBoundRun := func(root string) (work.RunRecord, work.AttemptRecord) {
		run, err := governor.NewRun(work.NewRunParams{
			ID: "run-1", ContractRevision: contract, AuthorityGrantID: "authority-0001",
			CandidateWorkspaceRoot: root, CreatedAt: time.Unix(100, 0).UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		attempt, err := governor.NewAttempt(run, 1, time.Unix(100, 0).UTC())
		if err != nil {
			t.Fatal(err)
		}
		return run, attempt
	}
	firstRun, firstAttempt := newBoundRun(t.TempDir())
	candidate, err := work.NewCandidateFactory().Create(firstRun, firstAttempt, source)
	if err != nil {
		t.Fatal(err)
	}
	otherRootRun, otherRootAttempt := newBoundRun(t.TempDir())
	if _, err := governor.SucceedAttempt(otherRootRun, otherRootAttempt, candidate, time.Unix(101, 0).UTC()); err == nil {
		t.Fatal("Candidate from another isolation root completed the Attempt")
	}
}

func TestAttemptSuccessRequiresCandidateContractAndAuthorityLineage(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "input.txt"), []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	governor := work.NewGovernor()
	contract := newContract(t, governor, "run-1")
	root := t.TempDir()
	newBoundRun := func(authorityID string) (work.RunRecord, work.AttemptRecord) {
		run, err := governor.NewRun(work.NewRunParams{
			ID: "run-1", ContractRevision: contract, AuthorityGrantID: authorityID,
			CandidateWorkspaceRoot: root, CreatedAt: time.Unix(100, 0).UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		attempt, err := governor.NewAttempt(run, 1, time.Unix(100, 0).UTC())
		if err != nil {
			t.Fatal(err)
		}
		return run, attempt
	}
	firstRun, firstAttempt := newBoundRun("authority-0001")
	candidate, err := work.NewCandidateFactory().Create(firstRun, firstAttempt, source)
	if err != nil {
		t.Fatal(err)
	}
	otherAuthorityRun, otherAuthorityAttempt := newBoundRun("authority-0002")
	if _, err := governor.SucceedAttempt(otherAuthorityRun, otherAuthorityAttempt, candidate, time.Unix(101, 0).UTC()); err == nil {
		t.Fatal("Candidate from another Authority lineage completed the Attempt")
	}

	otherContract, err := governor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
		Goal: "delete the project", ObservableResults: []string{"the project is gone"},
	}, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	otherContractRun, err := governor.NewRun(work.NewRunParams{
		ID: "run-1", ContractRevision: otherContract, AuthorityGrantID: "authority-0001",
		CandidateWorkspaceRoot: root, CreatedAt: time.Unix(100, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	otherContractAttempt, err := governor.NewAttempt(otherContractRun, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := governor.SucceedAttempt(otherContractRun, otherContractAttempt, candidate, time.Unix(101, 0).UTC()); err == nil {
		t.Fatal("Candidate from a same-numbered but different Task Contract completed the Attempt")
	}
}

func TestAttemptSuccessSealsCurrentCandidateContents(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "input.txt"), []byte("before"), 0o644); err != nil {
		t.Fatal(err)
	}
	governor, run, attempt := newRunningAttempt(t, "run-1")
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "input.txt"), []byte("after"), 0o644); err != nil {
		t.Fatal(err)
	}
	succeeded, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatalf("SucceedAttempt: %v", err)
	}
	if succeeded.CandidateHash() == "" || succeeded.CandidateHash() == candidate.SourceHash() {
		t.Fatal("Attempt did not bind the post-execution candidate contents")
	}
	sealed := succeeded.CandidateHash()
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "input.txt"), []byte("changed later"), 0o644); err != nil {
		t.Fatal(err)
	}
	if succeeded.CandidateHash() != sealed {
		t.Fatal("later workspace mutation changed the sealed Attempt record")
	}
}

func TestAttemptSuccessRequiresOriginalCandidateDirectory(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprintf("replace=%t", replace), func(t *testing.T) {
			source := t.TempDir()
			if err := os.WriteFile(filepath.Join(source, "input.txt"), []byte("input"), 0o644); err != nil {
				t.Fatal(err)
			}
			governor, run, attempt := newRunningAttempt(t, "run-1")
			candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(candidate.WorkspacePath()); err != nil {
				t.Fatal(err)
			}
			if replace {
				if err := os.MkdirAll(candidate.WorkspacePath(), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC()); err == nil {
				t.Fatal("missing or replaced Candidate directory completed the Attempt")
			}
		})
	}
}

func TestCandidateFactoryRejectsDestinationInsideSource(t *testing.T) {
	source := t.TempDir()
	stateRoot := filepath.Join(source, ".aip")
	_, run, attempt := newRunningAttemptAt(t, "run-1", stateRoot)
	_, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err == nil {
		t.Fatal("Create accepted a candidate destination inside the source")
	}
}

func TestCandidateFactoryRejectsSourceSymlink(t *testing.T) {
	source := t.TempDir()
	if err := os.Symlink("missing", filepath.Join(source, "link")); err != nil {
		t.Skipf("symbolic links are unavailable on this host: %v", err)
	}
	stateRoot := t.TempDir()
	_, run, attempt := newRunningAttemptAt(t, "run-1", stateRoot)
	_, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err == nil {
		t.Fatal("Create followed or copied a source symlink")
	}
	if _, statErr := os.Stat(filepath.Join(stateRoot, "candidates", "run-1", "attempt-0001", "workspace")); !os.IsNotExist(statErr) {
		t.Fatalf("failed snapshot left a published candidate: %v", statErr)
	}
}

func TestCandidateFactoryRejectsSymlinkedCandidateParent(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	stateRoot := filepath.Join(root, "state")
	outside := filepath.Join(root, "outside")
	for _, path := range []string{source, stateRoot, outside} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(stateRoot, "candidates")); err != nil {
		t.Skipf("symbolic links are unavailable on this host: %v", err)
	}
	_, run, attempt := newRunningAttemptAt(t, "run-1", stateRoot)
	_, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err == nil {
		t.Fatal("Create followed a symlinked candidate parent")
	}
	entries, readErr := os.ReadDir(outside)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("candidate factory wrote outside state root: %v", entries)
	}
}

func newRunningAttempt(t *testing.T, runID string) (*work.Governor, work.RunRecord, work.AttemptRecord) {
	return newRunningAttemptAt(t, runID, t.TempDir())
}

func newRunningAttemptAt(t *testing.T, runID, candidateRoot string) (*work.Governor, work.RunRecord, work.AttemptRecord) {
	t.Helper()
	governor := work.NewGovernor()
	run, err := governor.NewRun(work.NewRunParams{
		ID: runID, ContractRevision: newContract(t, governor, runID), AuthorityGrantID: "authority-0001",
		CandidateWorkspaceRoot: candidateRoot, CreatedAt: time.Unix(100, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := governor.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	return governor, run, attempt
}

func treeHash(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(h, filepath.ToSlash(rel)); err != nil {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(h, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
