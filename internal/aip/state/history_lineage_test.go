package state_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

func TestHistoryReadersRejectIndividuallyValidUnrelatedInitialAttempt(t *testing.T) {
	wg, _, contract, run, attempt, grant := newRecords(t, "run-lineage-read")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	otherRun, err := wg.NewRun(work.NewRunParams{
		ID: run.ID(), ContractRevision: contract, AuthorityGrantID: grant.ID(),
		CandidateWorkspaceRoot: run.CandidateWorkspaceRoot(), CreatedAt: run.CreatedAt(),
	})
	if err != nil {
		t.Fatal(err)
	}
	otherAttempt, err := wg.NewAttempt(otherRun, 1, attempt.StartedAt())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(otherAttempt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wg.RestoreAttempt(data); err != nil {
		t.Fatalf("fixture must have a valid signature: %v", err)
	}
	if otherAttempt.RunLineageID() == attempt.RunLineageID() {
		t.Fatal("fixture must come from another Run lineage")
	}
	if err := os.WriteFile(filepath.Join(root, "runs", run.ID(), "attempt-0001-v00000000000000000001.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]func() error{
		"run with contract": func() error { _, _, err := store.LoadRunWithContract(wg, run.ID()); return err },
		"run":               func() error { _, err := store.LoadRun(wg, run.ID()); return err },
		"attempt":           func() error { _, err := store.LoadAttempt(wg, run.ID(), 1); return err },
		"attempts":          func() error { _, err := store.LoadAttempts(wg, run.ID(), 1, 1); return err },
		"request lookup": func() error {
			_, _, err := store.FindRunRequest(context.Background(), wg, "conversation", "request")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := read(); err == nil || !strings.Contains(err.Error(), "lineage") {
				t.Fatalf("unrelated signed initial Attempt was not rejected by the lineage check: %v", err)
			}
		})
	}
}

func TestRunWithContractRejectsReplacedTaskMeaning(t *testing.T) {
	wg, _, contract, run, attempt, grant := newRecords(t, "run-contract-read")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	_, original, err := store.LoadRunWithContract(wg, run.ID())
	if err != nil || original.Identity() != contract.Identity() {
		t.Fatalf("lost original task: %v", err)
	}
	draft := contract.Draft()
	draft.Goal = "a different task with the same file identity"
	replacement, err := wg.NewTaskContractRevision(run.ID(), 1, draft, contract.CreatedAt())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(replacement)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "runs", run.ID(), contract.ID()+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.LoadRunWithContract(wg, run.ID()); err == nil {
		t.Fatal("accepted a signed contract not bound to the Run")
	}
	if original.Identity() != contract.Identity() || original.Draft().Goal != contract.Draft().Goal {
		t.Fatal("a later read changed the earlier query result")
	}
}
