package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestRestartPausesRunningWorkAndExplicitlyContinuesSameRun(t *testing.T) {
	ctx := context.Background()
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	source := copyFixture(t)
	store := state.NewStore(stateRoot)
	workGovernor, authorityGovernor, _ := persistentGovernors(t, ctx, store)
	draft := work.ContractDraft{
		Goal:              "enable export in the application configuration",
		ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
	}
	contract, err := workGovernor.NewTaskContractRevision("run-1", 1, draft, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	runRoot := filepath.Join(candidateRoot, "run-1")
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	run, err := workGovernor.NewRun(work.NewRunParams{
		ID: "run-1", ContractRevision: contract, AuthorityGrantID: "authority-1",
		CandidateWorkspaceRoot: runRoot, CreatedAt: time.Unix(100, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := workGovernor.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authorityGovernor.NewFirstSliceGrant("authority-1", run, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "crash-progress.txt"), []byte("preserve me"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Discard every in-memory owner and compose an independent process view.
	restartedStore := state.NewStore(stateRoot)
	restartedWork, restartedAuthority, restartedOutcome := persistentGovernors(t, ctx, restartedStore)
	model := testutil.NewMock("restarted-execution",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Chat, Message: "unused"}},
		Engine:  engine, Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: restartedStore,
		WorkGovernor: restartedWork, AuthorityGovernor: restartedAuthority, OutcomeGovernor: restartedOutcome,
		CandidateRoot: candidateRoot, Clock: &sequenceClock{next: time.Unix(200, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}

	recovered, err := turnHost.RecoverInterruptedRuns(ctx)
	if err != nil {
		t.Fatalf("RecoverInterruptedRuns: %v", err)
	}
	if len(recovered) != 1 || recovered[0].RunID != run.ID() || recovered[0].RunStatus != work.RunBlocked || recovered[0].AttemptID != attempt.ID() {
		t.Fatalf("recovery receipts = %+v", recovered)
	}
	if len(model.Requests()) != 0 {
		t.Fatal("recovery invoked the execution model")
	}
	interrupted, err := restartedStore.LoadAttempt(restartedWork, run.ID(), 1)
	if err != nil || interrupted.Status() != work.AttemptInterrupted {
		t.Fatalf("interrupted Attempt = %+v, %v", interrupted, err)
	}

	continued, err := turnHost.HandleTurn(ctx, host.TurnRequest{ContinueRunID: run.ID()})
	if err != nil {
		t.Fatalf("continue recovered Run: %v", err)
	}
	if continued.RunID != run.ID() || continued.AttemptID != "attempt-0002" || continued.RunStatus != work.RunCompleted || continued.Verification != outcome.Verified {
		t.Fatalf("continued receipt = %+v", continued)
	}
	preserved := filepath.Join(candidateRoot, run.ID(), "candidates", run.ID(), "attempt-0002", "workspace", "crash-progress.txt")
	if data, err := os.ReadFile(preserved); err != nil || string(data) != "preserve me" {
		t.Fatalf("preserved crash progress = %q, %v", data, err)
	}
}

func persistentGovernors(t *testing.T, ctx context.Context, store *state.Store) (*work.Governor, *authority.Governor, *outcome.Governor) {
	t.Helper()
	workOwner, err := store.LoadOrCreateOwner(ctx, state.WorkOwner)
	if err != nil {
		t.Fatal(err)
	}
	authorityOwner, err := store.LoadOrCreateOwner(ctx, state.AuthorityOwner)
	if err != nil {
		t.Fatal(err)
	}
	outcomeOwner, err := store.LoadOrCreateOwner(ctx, state.OutcomeOwner)
	if err != nil {
		t.Fatal(err)
	}
	workGovernor, err := work.NewGovernorWithOwner(workOwner)
	if err != nil {
		t.Fatal(err)
	}
	authorityGovernor, err := authority.NewGovernorWithOwner(authorityOwner)
	if err != nil {
		t.Fatal(err)
	}
	outcomeGovernor, err := outcome.NewGovernorWithOwner(outcomeOwner)
	if err != nil {
		t.Fatal(err)
	}
	return workGovernor, authorityGovernor, outcomeGovernor
}
