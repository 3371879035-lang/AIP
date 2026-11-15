package state

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
)

func TestRootedAtomicCreateHasOneCrossProcessWinner(t *testing.T) {
	if os.Getenv("AIP_ATOMIC_CREATE_HELPER") == "1" {
		root, err := os.OpenRoot(os.Getenv("AIP_ATOMIC_CREATE_ROOT"))
		if err != nil {
			os.Exit(2)
		}
		defer root.Close()
		if err := rootedAtomicCreate(root, "record.json", []byte(os.Getenv("AIP_ATOMIC_CREATE_VALUE")), 0o600); err != nil {
			os.Exit(3)
		}
		os.Exit(0)
	}

	root := t.TempDir()
	commands := make([]*exec.Cmd, 2)
	for index := range commands {
		command := exec.Command(os.Args[0], "-test.run=^TestRootedAtomicCreateHasOneCrossProcessWinner$")
		command.Env = append(os.Environ(),
			"AIP_ATOMIC_CREATE_HELPER=1",
			"AIP_ATOMIC_CREATE_ROOT="+root,
			"AIP_ATOMIC_CREATE_VALUE=writer-"+string(rune('a'+index)),
		)
		commands[index] = command
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
	}
	winners := 0
	for _, command := range commands {
		if err := command.Wait(); err == nil {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("cross-process atomic create winners = %d, want 1", winners)
	}
	data, err := os.ReadFile(filepath.Join(root, "record.json"))
	if err != nil || (string(data) != "writer-a" && string(data) != "writer-b") {
		t.Fatalf("published record = %q, %v", data, err)
	}
}

func TestSaveInitialWorkHasOneCrossProcessWinner(t *testing.T) {
	if os.Getenv("AIP_INITIAL_WORK_HELPER") == "1" {
		governor := work.NewGovernor()
		createdAt := time.Unix(100, 0).UTC()
		contract, err := governor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
			Goal: "produce a report", ObservableResults: []string{"the report exists"},
		}, createdAt)
		if err != nil {
			os.Exit(2)
		}
		run, err := governor.NewRun(work.NewRunParams{
			ID: "run-1", ContractRevision: contract, AuthorityGrantID: "authority-0001",
			CandidateWorkspaceRoot: os.Getenv("AIP_INITIAL_CANDIDATE_ROOT"), CreatedAt: createdAt,
		})
		if err != nil {
			os.Exit(3)
		}
		attempt, err := governor.NewAttempt(run, 1, createdAt)
		if err != nil {
			os.Exit(4)
		}
		authorityGovernor := authority.NewGovernor()
		candidateRoot := os.Getenv("AIP_INITIAL_CANDIDATE_ROOT")
		grant, err := authorityGovernor.NewRunGrant("authority-0001", run, authority.Scope{
			Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
			ReadRoots:       []string{candidateRoot},
			DisclosureRoots: []string{candidateRoot},
		})
		if err != nil {
			os.Exit(5)
		}
		if err := NewStore(os.Getenv("AIP_INITIAL_STATE_ROOT")).SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
			os.Exit(6)
		}
		os.Exit(0)
	}

	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	commands := make([]*exec.Cmd, 2)
	for index := range commands {
		command := exec.Command(os.Args[0], "-test.run=^TestSaveInitialWorkHasOneCrossProcessWinner$")
		command.Env = append(os.Environ(),
			"AIP_INITIAL_WORK_HELPER=1",
			"AIP_INITIAL_STATE_ROOT="+stateRoot,
			"AIP_INITIAL_CANDIDATE_ROOT="+candidateRoot,
		)
		commands[index] = command
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
	}
	winners := 0
	for _, command := range commands {
		if err := command.Wait(); err == nil {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("cross-process initial-work winners = %d, want 1", winners)
	}
	entries, err := os.ReadDir(filepath.Join(stateRoot, "runs", "run-1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("published initial work contains %d records, want 4", len(entries))
	}
}
