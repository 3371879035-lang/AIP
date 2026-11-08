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

func TestCandidateChangesRejectInvalidSealedInputs(t *testing.T) {
	for _, scenario := range []string{"unfinished", "foreign-run", "baseline-content", "candidate-content", "baseline-addition", "candidate-deletion", "workspace-replacement", "workspace-link"} {
		t.Run(scenario, func(t *testing.T) {
			source := t.TempDir()
			if err := os.WriteFile(filepath.Join(source, "data"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			g, run, attempt := newRunningAttempt(t, "run-changes-reject")
			candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
			if err != nil {
				t.Fatal(err)
			}
			sealed, err := g.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0))
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "unfinished":
				sealed = attempt
			case "foreign-run":
				_, run, _ = newRunningAttempt(t, "run-changes-reject")
			case "baseline-content":
				err = os.WriteFile(filepath.Join(candidate.BaselinePath(), "data"), []byte("modified"), 0600)
			case "candidate-content":
				err = os.WriteFile(filepath.Join(candidate.WorkspacePath(), "data"), []byte("modified"), 0600)
			case "baseline-addition":
				err = os.WriteFile(filepath.Join(candidate.BaselinePath(), "extra"), []byte("extra"), 0600)
			case "candidate-deletion":
				err = os.Remove(filepath.Join(candidate.WorkspacePath(), "data"))
			case "workspace-replacement", "workspace-link":
				path := candidate.WorkspacePath()
				if err = os.Rename(path, path+"-old"); err != nil {
					t.Fatal(err)
				}
				if scenario == "workspace-link" {
					if err = os.Symlink(filepath.Base(path)+"-old", path); err != nil {
						t.Skipf("symbolic links unavailable: %v", err)
					}
					break
				}
				if err = os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
				err = os.WriteFile(filepath.Join(path, "data"), []byte("original"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			changes, err := work.CandidateChanges(run, sealed, candidate)
			if err == nil || changes != nil {
				t.Fatalf("invalid sealed input produced changes: %+v, %v", changes, err)
			}
		})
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
	if err := os.MkdirAll(filepath.Join(source, "removed", "nested"), 0o700); err != nil {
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
	if err := os.Remove(filepath.Join(candidate.WorkspacePath(), "removed", "nested")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(candidate.WorkspacePath(), "removed")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(candidate.WorkspacePath(), "created", "nested"), 0o700); err != nil {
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
	want := []string{"delete_directory:removed/nested", "delete_directory:removed", "create_directory:created", "create_directory:created/nested"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes=%v want=%v", got, want)
	}
	for i := 0; i < 16; i++ {
		again, err := work.CandidateChanges(run, finished, candidate)
		if err != nil || !reflect.DeepEqual(again, changes) {
			t.Fatalf("change order or contents varied: %v, %v", again, err)
		}
	}
}
