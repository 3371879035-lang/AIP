package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/agent"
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
		ConversationID: "conversation-1", RequestID: "request-1", TurnID: "turn-1",
		CandidateWorkspaceRoot: runRoot, CreatedAt: time.Unix(100, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := workGovernor.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authorityGovernor.NewRunGrant("authority-1", run, rawRunScope(source))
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

	leasePath := filepath.Join(candidateRoot, ".run-leases", run.ID()+".jsonl")
	liveLease, err := agent.TryAcquireSessionLease(leasePath)
	if err != nil {
		t.Fatalf("acquire simulated live-process lease: %v", err)
	}
	whileLive, err := turnHost.RecoverInterruptedRuns(ctx)
	if err != nil || len(whileLive) != 0 {
		t.Fatalf("recovery touched live Run: %+v, %v", whileLive, err)
	}
	liveLease.Release()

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
	again, err := turnHost.RecoverInterruptedRuns(ctx)
	if err != nil || len(again) != 0 || len(model.Requests()) != 0 {
		t.Fatalf("repeated recovery = %+v, %v; model calls=%d", again, err, len(model.Requests()))
	}
	interrupted, err := restartedStore.LoadAttempt(restartedWork, run.ID(), 1)
	if err != nil || interrupted.Status() != work.AttemptInterrupted {
		t.Fatalf("interrupted Attempt = %+v, %v", interrupted, err)
	}

	continued, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: run.ConversationID(), ContinueRunID: run.ID()})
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

func TestRestartFinishesAttemptClosureWhoseRunCommitWasInterrupted(t *testing.T) {
	ctx := context.Background()
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	source := copyFixture(t)
	store := state.NewStore(stateRoot)
	workGovernor, authorityGovernor, _ := persistentGovernors(t, ctx, store)
	contract, err := workGovernor.NewTaskContractRevision("run-closure", 1, work.ContractDraft{
		Goal: "preserve a failed Attempt", ObservableResults: []string{"the failure remains auditable"},
	}, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	runRoot := filepath.Join(candidateRoot, "run-closure")
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	run, err := workGovernor.NewRun(work.NewRunParams{
		ID: "run-closure", ContractRevision: contract, AuthorityGrantID: "authority-closure",
		ConversationID: "conversation-closure", RequestID: "request-closure", TurnID: "turn-closure",
		CandidateWorkspaceRoot: runRoot, CreatedAt: time.Unix(100, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := workGovernor.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authorityGovernor.NewRunGrant("authority-closure", run, rawRunScope(source))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	failed, err := workGovernor.FailAttempt(run, attempt, "worker failed before Run commit", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	// This is the exact crash window: the immutable Attempt successor reached
	// disk, but the authoritative Run did not yet commit the blocked state.
	if err := store.SaveAttempt(ctx, run, attempt, failed); err != nil {
		t.Fatal(err)
	}

	restartedStore := state.NewStore(stateRoot)
	restartedWork, restartedAuthority, restartedOutcome := persistentGovernors(t, ctx, restartedStore)
	model := testutil.NewMock("must-not-run-during-closure-recovery")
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
	receipts, err := turnHost.RecoverInterruptedRuns(ctx)
	if err != nil || len(receipts) != 1 || receipts[0].RunStatus != work.RunBlocked {
		t.Fatalf("closure recovery = %+v, %v", receipts, err)
	}
	recoveredRun, err := restartedStore.LoadRun(restartedWork, run.ID())
	if err != nil || recoveredRun.Status() != work.RunBlocked {
		t.Fatalf("recovered Run = %+v, %v", recoveredRun, err)
	}
	recoveredAttempt, err := restartedStore.LoadAttempt(restartedWork, run.ID(), 1)
	if err != nil || recoveredAttempt.Status() != work.AttemptFailed || recoveredAttempt.Failure() != failed.Failure() {
		t.Fatalf("recovered Attempt = %+v, %v", recoveredAttempt, err)
	}
	if len(model.Requests()) != 0 {
		t.Fatal("closure recovery invoked the Worker")
	}
}

func TestRestartedSecondAttemptDoesNotBecomeAThirdRepairFailure(t *testing.T) {
	ctx := context.Background()
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	source := copyFixture(t)
	store := state.NewStore(stateRoot)
	workGovernor, authorityGovernor, _ := persistentGovernors(t, ctx, store)
	contract, err := workGovernor.NewTaskContractRevision("run-2", 1, work.ContractDraft{
		Goal: "enable export", ObservableResults: []string{"export is enabled"},
	}, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	runRoot := filepath.Join(candidateRoot, "run-2")
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	run1, err := workGovernor.NewRun(work.NewRunParams{
		ID: "run-2", ContractRevision: contract, AuthorityGrantID: "authority-2",
		ConversationID: "conversation-2", RequestID: "request-2", TurnID: "turn-2",
		CandidateWorkspaceRoot: runRoot, CreatedAt: time.Unix(100, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt1, err := workGovernor.NewAttempt(run1, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authorityGovernor.NewRunGrant("authority-2", run1, rawRunScope(source))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInitialWork(ctx, contract, run1, attempt1, grant); err != nil {
		t.Fatal(err)
	}
	factory := work.NewCandidateFactory()
	if _, err := factory.Create(run1, attempt1, source); err != nil {
		t.Fatal(err)
	}
	failed1, err := workGovernor.FailAttempt(run1, attempt1, "first implementation failed", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	blocked1, err := workGovernor.BlockRun(run1, "execution did not finish", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveFailureAndBlock(ctx, run1, attempt1, failed1, blocked1); err != nil {
		t.Fatal(err)
	}
	run2, attempt2, err := workGovernor.ResumeRun(blocked1, time.Unix(102, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	candidate2, err := factory.Continue(run2, failed1, attempt2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate2.WorkspacePath(), "second-attempt-progress.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveResumption(ctx, blocked1, run2, attempt2); err != nil {
		t.Fatal(err)
	}

	restartedStore := state.NewStore(stateRoot)
	restartedWork, restartedAuthority, restartedOutcome := persistentGovernors(t, ctx, restartedStore)
	model := testutil.NewMock("restarted-second-attempt",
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
	if receipts, err := turnHost.RecoverInterruptedRuns(ctx); err != nil || len(receipts) != 1 {
		t.Fatalf("RecoverInterruptedRuns = %+v, %v", receipts, err)
	}
	continued, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: run1.ConversationID(), ContinueRunID: run1.ID()})
	if err != nil {
		t.Fatalf("continue interrupted Attempt 2: %v", err)
	}
	if continued.AttemptID != "attempt-0003" || continued.RunStatus != work.RunCompleted {
		t.Fatalf("continued receipt = %+v", continued)
	}
	preserved := filepath.Join(candidateRoot, run1.ID(), "candidates", run1.ID(), "attempt-0003", "workspace", "second-attempt-progress.txt")
	if data, err := os.ReadFile(preserved); err != nil || string(data) != "keep" {
		t.Fatalf("Attempt 3 did not preserve interrupted Attempt 2: %q, %v", data, err)
	}
}

func TestInitialRunIsNotPublishedBeforeCandidateExists(t *testing.T) {
	ctx := context.Background()
	source := copyFixture(t)
	store := state.NewStore(t.TempDir())
	model := testutil.NewMock("must-not-execute")
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{Goal: "enable export", ObservableResults: []string{"export is enabled"}}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "working", Contract: &draft}},
		Engine:  engine, Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store,
		WorkGovernor: work.NewGovernor(), AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcome.NewGovernor(),
		// Placing candidate state inside source is invalid and forces Candidate creation to fail.
		CandidateRoot: source, Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := turnHost.HandleTurn(ctx, host.TurnRequest{
		UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	}); err == nil {
		t.Fatal("invalid candidate topology unexpectedly started")
	}
	ids, err := store.ListRunIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 0 {
		t.Fatalf("candidate failure left authoritative Runs: %v", ids)
	}
	if len(model.Requests()) != 0 {
		t.Fatal("candidate failure reached execution")
	}
}

func TestRestartAfterCandidateSealResumesVerificationWithoutWorker(t *testing.T) {
	ctx := context.Background()
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	source := copyFixture(t)
	store := state.NewStore(stateRoot)
	workGovernor, authorityGovernor, _ := persistentGovernors(t, ctx, store)
	contract, err := workGovernor.NewTaskContractRevision("run-verify", 1, work.ContractDraft{
		Goal: "enable export", ObservableResults: []string{"export is enabled", "export directory is output"},
	}, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	runRoot := filepath.Join(candidateRoot, "run-verify")
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	run, err := workGovernor.NewRun(work.NewRunParams{
		ID: "run-verify", ContractRevision: contract, AuthorityGrantID: "authority-verify",
		ConversationID: "conversation-verify", RequestID: "request-verify", TurnID: "turn-verify",
		CandidateWorkspaceRoot: runRoot, CreatedAt: time.Unix(100, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := workGovernor.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authorityGovernor.NewRunGrant("authority-verify", run, rawRunScope(source))
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "config", "app.json"), []byte(correctConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	succeeded, err := workGovernor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAttempt(ctx, run, attempt, succeeded); err != nil {
		t.Fatal(err)
	}

	restartedStore := state.NewStore(stateRoot)
	restartedWork, restartedAuthority, restartedOutcome := persistentGovernors(t, ctx, restartedStore)
	model := testutil.NewMock("must-not-rerun-worker")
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
	if receipts, err := turnHost.RecoverInterruptedRuns(ctx); err != nil || len(receipts) != 1 || receipts[0].RunStatus != work.RunBlocked {
		t.Fatalf("RecoverInterruptedRuns = %+v, %v", receipts, err)
	}
	continued, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: run.ConversationID(), ContinueRunID: run.ID()})
	if err != nil {
		t.Fatalf("continue verification: %v", err)
	}
	if continued.RunStatus != work.RunCompleted || continued.AttemptID != attempt.ID() || continued.Verification != outcome.Verified {
		t.Fatalf("continued verification receipt = %+v", continued)
	}
	if len(model.Requests()) != 0 {
		t.Fatal("verification recovery reran the Worker")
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

type retryVerificationHarness struct {
	calls       int
	omitOnRetry bool
}

func (h *retryVerificationHarness) Verify(context.Context, outcome.VerifyRequest) ([]outcome.Finding, error) {
	h.calls++
	status := outcome.FindingFail
	if h.calls > 1 {
		status = outcome.FindingPass
	}
	findings := []outcome.Finding{{ID: "report", Condition: "the report exists", Status: status, Required: true}}
	if h.calls == 1 || !h.omitOnRetry {
		findings = append(findings, outcome.Finding{ID: "source", Condition: "original records unchanged", Status: outcome.FindingPass, Required: true})
	}
	return findings, nil
}

func TestVerificationRetryUsesFreshFindingsAndPreservesHistory(t *testing.T) {
	for _, omit := range []bool{false, true} {
		name := "complete fresh verification"
		want, wantPasses := outcome.Verified, 3
		if omit {
			name, want, wantPasses = "old pass cannot cover omitted current check", outcome.PartiallyVerified, 2
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			source := copyFixture(t)
			store := state.NewStore(t.TempDir())
			wg, ag, og := persistentGovernors(t, ctx, store)
			draft := work.ContractDraft{Goal: "prepare a report", ObservableResults: []string{"the report exists"}, Constraints: []string{"original records unchanged"}}
			harness := &retryVerificationHarness{omitOnRetry: omit}
			turnHost, err := host.New(host.Dependencies{
				Decider:   fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "Prepare the report.", Contract: &draft}},
				Engine:    newScriptedEngine(t, engineScript{WorkerMessage: "candidate prepared"}),
				Diagnoser: rejectingDiagnoser{}, Harness: harness, Store: store,
				WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
				CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
			})
			if err != nil {
				t.Fatal(err)
			}
			first, err := turnHost.HandleTurn(ctx, host.TurnRequest{UserInput: "prepare a report", Workspace: source, Authority: runScope(source)})
			if err != nil {
				t.Fatal(err)
			}
			if first.RunStatus != work.RunBlocked {
				t.Fatalf("first receipt: %+v", first)
			}
			continued, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
			if err != nil {
				t.Fatal(err)
			}
			if continued.RunID != first.RunID || continued.AttemptID != first.AttemptID || continued.RunStatus != work.RunCompleted || continued.Verification != want {
				t.Fatalf("verification retry: %+v", continued)
			}
			old, err := store.LoadAcceptance(og, wg, first.RunID, first.AcceptanceID)
			if err != nil || !old.BlocksCompletion() {
				t.Fatalf("original Acceptance lost: %+v, %v", old, err)
			}
			all, err := store.LoadAttemptEvidence(og, wg, first.RunID, 1)
			if err != nil {
				t.Fatal(err)
			}
			failures, passes := 0, 0
			for _, record := range all {
				if f, ok := record.Finding(); ok {
					if f.Status == outcome.FindingFail {
						failures++
					}
					if f.Status == outcome.FindingPass {
						passes++
					}
				}
			}
			if failures != 1 || passes != wantPasses || harness.calls != 2 {
				t.Fatalf("history failures=%d passes=%d calls=%d", failures, passes, harness.calls)
			}
		})
	}
}
