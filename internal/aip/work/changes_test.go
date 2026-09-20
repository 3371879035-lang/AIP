package work_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"reasonix/internal/aip/work"
)

func TestCandidateChangesRejectMutationDuringSealValidation(t *testing.T) {
	governor := work.NewGovernor()
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "large.bin"), make([]byte, 128<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "a.txt"), []byte("baseline"), 0o600); err != nil {
		t.Fatal(err)
	}
	contract, err := governor.NewTaskContractRevision("run-seal-race", 1, work.ContractDraft{
		Goal: "change files", ObservableResults: []string{"files changed"},
	}, time.Unix(1, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{
		ID: "run-seal-race", SourceWorkspace: source, ContractRevision: contract,
		AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: time.Unix(1, 0).UTC(),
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
	if err := os.Remove(filepath.Join(candidate.WorkspacePath(), "large.bin")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(candidate.WorkspacePath(), "a.txt")
	if err := os.WriteFile(path, []byte("sealed"), 0o600); err != nil {
		t.Fatal(err)
	}
	finished, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(2, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	mutation := make(chan error, 1)
	go func() {
		time.Sleep(30 * time.Millisecond)
		mutation <- os.WriteFile(path, []byte("unverified"), 0o600)
	}()
	changes, changeErr := work.CandidateChanges(run, finished, candidate)
	if err := <-mutation; err != nil {
		t.Fatal(err)
	}
	if changeErr == nil {
		for _, change := range changes {
			if change.Path != "a.txt" {
				continue
			}
			data, _, readErr := work.ReadCandidateChange(candidate, change)
			if readErr == nil {
				t.Fatalf("accepted bytes written after sealing: %q", data)
			}
		}
	}
}

func TestCandidateChangesUseOriginalBaselineAcrossAttempts(t *testing.T) {
	governor := work.NewGovernor()
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "update.txt"), []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "delete.txt"), []byte("delete"), 0o600); err != nil {
		t.Fatal(err)
	}
	contract, err := governor.NewTaskContractRevision("run-changes", 1, work.ContractDraft{Goal: "change files", ObservableResults: []string{"files changed"}}, time.Unix(1, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{ID: "run-changes", SourceWorkspace: source, ContractRevision: contract, AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: time.Unix(1, 0).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := governor.NewAttempt(run, 1, time.Unix(1, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	factory := work.NewCandidateFactory()
	candidate, err := factory.Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "update.txt"), []byte("after"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(candidate.WorkspacePath(), "delete.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "create.txt"), []byte("create"), 0o600); err != nil {
		t.Fatal(err)
	}
	finished, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(2, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	changes, err := work.CandidateChanges(run, finished, candidate)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(changes))
	for index, change := range changes {
		got[index] = string(change.Kind) + ":" + change.Path
	}
	want := []string{"delete:delete.txt", "create:create.txt", "update:update.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes=%v want=%v", got, want)
	}
	data, _, err := work.ReadCandidateChange(candidate, changes[1])
	if err != nil || string(data) != "create" {
		t.Fatalf("candidate change=%q %v", data, err)
	}
}

func TestCandidateChangesRepresentDirectoryTopology(t *testing.T) {
	governor := work.NewGovernor()
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "removed"), 0o700); err != nil {
		t.Fatal(err)
	}
	contract, err := governor.NewTaskContractRevision("run-directories", 1, work.ContractDraft{Goal: "change directories", ObservableResults: []string{"directories changed"}}, time.Unix(1, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{ID: "run-directories", SourceWorkspace: source, ContractRevision: contract, AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: time.Unix(1, 0).UTC()})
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
	if err := os.Remove(filepath.Join(candidate.WorkspacePath(), "removed")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(candidate.WorkspacePath(), "created"), 0o700); err != nil {
		t.Fatal(err)
	}
	finished, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(2, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	changes, err := work.CandidateChanges(run, finished, candidate)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(changes))
	for index, change := range changes {
		got[index] = string(change.Kind) + ":" + change.Path
	}
	want := []string{"delete_directory:removed", "create_directory:created"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes=%v want=%v", got, want)
	}
}
