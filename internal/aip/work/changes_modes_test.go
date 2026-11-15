//go:build !windows

package work_test

import (
	"os"
	"testing"
	"time"

	"reasonix/internal/aip/work"
)

func TestCandidateChangesRejectsRootDirectoryModeChanges(t *testing.T) {
	governor := work.NewGovernor()
	source := t.TempDir()
	contract, err := governor.NewTaskContractRevision("run-root-mode", 1, work.ContractDraft{
		Goal: "change candidate root mode", ObservableResults: []string{"root mode is not silently dropped"},
	}, time.Unix(1, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{
		ID: "run-root-mode", SourceWorkspace: source, ContractRevision: contract,
		AuthorityGrantID: "authority-root-mode", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: time.Unix(1, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := governor.NewAttempt(run, 1, time.Unix(1, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(candidate.WorkspacePath())
	if err != nil {
		t.Fatal(err)
	}
	wanted := os.FileMode(0o750)
	if info.Mode().Perm() == wanted {
		wanted = 0o700
	}
	if err := os.Chmod(candidate.WorkspacePath(), wanted); err != nil {
		t.Fatal(err)
	}
	finished, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(2, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := work.CandidateChanges(run, finished, candidate); err == nil {
		t.Fatal("root directory mode change was silently omitted")
	}
}
