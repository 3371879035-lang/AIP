package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

type countingDecider struct {
	result interaction.Result
	calls  int
}

type interruptedSessionDecider struct {
	host.Decider
	after, failed bool
}

func (d *interruptedSessionDecider) WithSession(_ string, use func(*agent.Session, func([]provider.Message) error) error) error {
	if d.failed {
		return use(agent.NewSession(""), func([]provider.Message) error { return nil })
	}
	d.failed = true
	if d.after {
		if err := use(agent.NewSession(""), func([]provider.Message) error { return nil }); err != nil {
			return err
		}
	}
	return errors.New("session service unavailable")
}

func TestInterruptedWorkKeepsAttemptAndAbsoluteWorkspaceAfterRestart(t *testing.T) {
	_, store, wg, og, request, source, _, dependencies := automaticDeliveryFixture(t, false, "")
	request.Authority = authority.Selection{Profile: authority.Auto}
	absolute := filepath.Join(dependencies.CandidateRoot, "run-1", "candidates", "run-1", "attempt-0001", "workspace", "progress.txt")
	worker := testutil.NewMock("interrupted-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "partial", Name: "write_file", Arguments: `{"path":"progress.txt","content":"partial"}`}}},
		testutil.ErrorTurn(errors.New("provider stream interrupted")),
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "advance", Name: "write_file", Arguments: `{"path":` + quoted(absolute) + `,"content":"advanced"}`}}},
		testutil.ErrorTurn(errors.New("provider stream interrupted again")),
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "finish", Name: "write_file", Arguments: `{"path":` + quoted(absolute) + `,"content":"finished"}`}}},
		testutil.Turn{Text: "Finished the existing work."},
	)
	var err error
	dependencies.Engine, err = execution.NewEngine(worker)
	if err != nil {
		t.Fatal(err)
	}
	dependencies.Harness = &outageHarness{failure: errors.New("inspection unavailable")}
	for step := 0; step < 3; step++ {
		h, err := host.New(dependencies)
		if err != nil {
			t.Fatal(err)
		}
		if step != 0 {
			request = host.TurnRequest{ConversationID: "automatic", ContinueRunID: "run-1", RequestID: fmt.Sprintf("resume-%d", step)}
		}
		receipt, err := h.HandleTurn(context.Background(), request)
		if err != nil || receipt.RunID != "run-1" || receipt.AttemptID != "attempt-0001" {
			t.Fatalf("ordinary continuation allocated another implementation: %+v %v", receipt, err)
		}
		if step < 2 && receipt.RunStatus != work.RunBlocked || step == 2 && (receipt.RunStatus != work.RunCompleted || receipt.Delivery != outcome.Delivered) {
			t.Fatalf("step %d: %+v", step, receipt)
		}
		if step < 2 {
			if _, err := os.Stat(filepath.Join(source, "progress.txt")); !os.IsNotExist(err) {
				t.Fatal("paused work was applied before completion")
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(source, "progress.txt")); err != nil || string(data) != "finished" {
		t.Fatalf("work went to a historical directory: %q %v", data, err)
	}
	attempts, err := store.LoadAttempts(wg, "run-1", 1, 1)
	if err != nil || len(attempts) != 1 || attempts[0].Version() != 6 {
		t.Fatalf("pause/resume lost the single versioned Attempt: %+v %v", attempts, err)
	}
	if evidence, err := store.LoadAttemptEvidence(og, wg, "run-1", 1); err != nil || len(evidence) < 3 {
		t.Fatalf("resumption invalidated earlier execution evidence: %d %v", len(evidence), err)
	}
}

func TestSessionServiceFailurePreservesWorkAndRemainsContinuable(t *testing.T) {
	for _, after := range []bool{false, true} {
		t.Run(map[bool]string{false: "before-work", true: "after-work"}[after], func(t *testing.T) {
			var turns []testutil.Turn
			for i := 0; i < 2; i++ {
				turns = append(turns,
					testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
					testutil.Turn{Text: "Export configuration updated."})
			}
			h, source, store, wg, og, _, critic := newRepairHost(t, turns, nil, func(d *host.Dependencies) {
				d.Decider = &interruptedSessionDecider{Decider: d.Decider, after: after}
			})
			first, err := h.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
			if err != nil || first.RunStatus != work.RunBlocked || first.Verification != outcome.Unverified {
				t.Fatalf("interruption=%+v %v", first, err)
			}
			attempt, err := store.LoadAttempt(wg, first.RunID, 1)
			if err != nil || attempt.Status() != work.AttemptInterrupted || attempt.Failure() != "" {
				t.Fatalf("session service counted as code failure: %+v %v", attempt, err)
			}
			records, err := store.LoadAttemptEvidence(og, wg, first.RunID, 1)
			if err != nil {
				t.Fatal(err)
			}
			changed, interrupted := false, false
			for _, record := range records {
				if fact, ok := record.ExecutionFact(); ok {
					changed = changed || fact.FileChange != nil
					interrupted = interrupted || fact.ExecutionFailure != nil && fact.ExecutionFailure.Origin == execution.FailureOriginRuntime
				}
			}
			if changed != after || !interrupted {
				t.Fatal("runtime failure discarded existing work facts")
			}
			continued, err := h.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
			if err != nil || continued.RunID != first.RunID || continued.RunStatus != work.RunCompleted || critic.CallCount() != 0 {
				t.Fatalf("continuation=%+v %v", continued, err)
			}
		})
	}
}

func TestExecutionPrerequisiteInterruptionDoesNotCountAsImplementationFailure(t *testing.T) {
	source := copyFixture(t)
	model := testutil.NewMock("environment-recovery",
		testutil.ErrorTurn(errors.New("execution service unavailable")),
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-recovered", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`,
		}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(t.TempDir())
	wg, ag, og := work.NewGovernor(), authority.NewGovernor(), outcome.NewGovernor()
	draft := work.ContractDraft{
		Goal: "enable export", ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints: []string{"preserve unrelated configuration values"},
	}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will update it.", Contract: &draft}},
		Engine:  engine, Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store,
		WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: t.TempDir(),
		Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: "conversation-environment", UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("prerequisite result=%+v %v", first, err)
	}
	interrupted, err := store.LoadAttempt(wg, first.RunID, 1)
	if err != nil || interrupted.Status() != work.AttemptInterrupted || interrupted.Failure() != "" || !strings.Contains(interrupted.Interruption(), "execution service unavailable") {
		t.Fatalf("prerequisite Attempt=%+v %v", interrupted, err)
	}
	blocked, err := store.LoadRun(wg, first.RunID)
	if err != nil || blocked.BlockReason() != "execution could not start" {
		t.Fatalf("prerequisite block reason=%q %v", blocked.BlockReason(), err)
	}
	if first.View == nil || first.View.StopReason != blocked.BlockReason() {
		t.Fatalf("environment pause reason was lost in presentation: %+v", first.View)
	}
	second, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: first.ConversationID, ContinueRunID: first.RunID,
	})
	if err != nil || second.RunID != first.RunID || second.AttemptID != first.AttemptID || second.RunStatus != work.RunCompleted {
		t.Fatalf("continued result=%+v %v", second, err)
	}
	history := []work.AttemptRecord{interrupted}
	latest, err := store.LoadAttempt(wg, first.RunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	history = append(history, latest)
	for _, attempt := range history {
		if attempt.Status() == work.AttemptFailed {
			t.Fatalf("environment interruption consumed implementation failure: %+v", attempt)
		}
	}
}

func (d *countingDecider) Decide(context.Context, interaction.Request) (interaction.Result, error) {
	d.calls++
	return d.result, nil
}

func (*countingDecider) CommittedRequest(string, string) (string, string, bool, error) {
	return "", "", false, nil
}

func TestProviderInterruptionPreservesPartialWorkAndContinuesSameRun(t *testing.T) {
	source := copyFixture(t)
	sourceBefore, err := treeHash(source)
	if err != nil {
		t.Fatal(err)
	}
	partial := "{\n  \"name\": \"sample\",\n  \"attempt_one\": true\n}\n"
	model := testutil.NewMock("aip-execution",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "partial-1", Name: "write_file",
			Arguments: `{"path":"config/app.json","content":` + quoted(partial) + `}`,
		}}},
		testutil.ErrorTurn(errors.New("provider unavailable")),
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "read-2", Name: "read_file", Arguments: `{"path":"config/app.json"}`,
		}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-2", Name: "write_file",
			Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`,
		}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	store := state.NewStore(stateRoot)
	workGovernor := work.NewGovernor()
	authorityGovernor := authority.NewGovernor()
	outcomeGovernor := outcome.NewGovernor()
	draft := work.ContractDraft{
		Goal:              "enable export in the application configuration",
		ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
	}
	decider := &countingDecider{result: interaction.Result{
		Disposition: interaction.Run,
		Message:     "I will update the configuration.",
		Contract:    &draft,
	}}
	turnHost, err := host.New(host.Dependencies{
		Decider: decider, Engine: engine, Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store,
		WorkGovernor: workGovernor, AuthorityGovernor: authorityGovernor, OutcomeGovernor: outcomeGovernor,
		CandidateRoot: candidateRoot, Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}

	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	if err != nil {
		t.Fatalf("first HandleTurn: %v", err)
	}
	if first.RunStatus != work.RunBlocked || first.AttemptID != "attempt-0001" ||
		first.Verification != outcome.Unverified || first.Delivery != outcome.DeliveryNone ||
		first.AcceptanceID != "" || first.DeliveryID != "" {
		t.Fatalf("failed Attempt receipt = %+v", first)
	}
	failedAttempt, err := store.LoadAttempt(workGovernor, first.RunID, 1)
	if err != nil || failedAttempt.Status() != work.AttemptInterrupted || failedAttempt.Failure() != "" || !strings.Contains(failedAttempt.Interruption(), "provider unavailable") {
		t.Fatalf("failed Attempt = %+v, %v", failedAttempt, err)
	}
	blocked, err := store.LoadRun(workGovernor, first.RunID)
	if err != nil || blocked.BlockReason() != "execution did not finish" {
		t.Fatalf("failed Attempt block reason=%q %v", blocked.BlockReason(), err)
	}
	foundFailure := false
	for _, evidenceID := range first.EvidenceIDs {
		record, loadErr := store.LoadEvidence(outcomeGovernor, workGovernor, first.RunID, evidenceID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if fact, ok := record.ExecutionFact(); ok && fact.Kind == execution.FactExecutionError {
			foundFailure = fact.ExecutionFailure.Origin == execution.FailureOriginRuntime
		}
	}
	if !foundFailure {
		t.Fatal("provider failure was not persisted as execution evidence")
	}

	second, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: first.ConversationID,
		ContinueRunID:  first.RunID,
	})
	if err != nil {
		t.Fatalf("continue HandleTurn: %v", err)
	}
	if second.RunID != first.RunID || second.AttemptID != first.AttemptID ||
		second.RunStatus != work.RunCompleted || second.Verification != outcome.Verified ||
		second.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("continued receipt = %+v", second)
	}
	if decider.calls != 1 {
		t.Fatalf("structured continuation called Interaction Decider %d times", decider.calls)
	}
	if got, err := treeHash(source); err != nil || got != sourceBefore {
		t.Fatalf("source changed: %s -> %s, %v", sourceBefore, got, err)
	}
	firstWorkspace := filepath.Join(candidateRoot, first.RunID, "candidates", first.RunID, "attempt-0001", "workspace")
	data, err := os.ReadFile(filepath.Join(firstWorkspace, "config", "app.json"))
	if err != nil || string(data) != correctConfig {
		t.Fatalf("resumed working bytes = %q, %v", data, err)
	}
	requests := model.Requests()
	if len(requests) < 4 {
		t.Fatalf("provider requests = %d", len(requests))
	}
	continuedFromPartial := false
	for _, request := range requests[3:] {
		for _, message := range request.Messages {
			continuedFromPartial = continuedFromPartial || strings.Contains(message.Content, `"attempt_one": true`)
		}
	}
	if !continuedFromPartial {
		t.Fatal("resumed execution did not observe its earlier working bytes")
	}
	requestCount := len(model.Requests())
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID}); err == nil {
		t.Fatal("completed Run was resumed")
	}
	if decider.calls != 1 || len(model.Requests()) != requestCount {
		t.Fatal("rejected continuation reached Interaction or Execution")
	}
}

func TestRepeatedProviderInterruptionsDoNotRequestCodeRepair(t *testing.T) {
	for _, action := range []string{"read", "write", "commentary"} {
		t.Run(action, func(t *testing.T) {
			var turns []testutil.Turn
			for _, id := range []string{"one", "two"} {
				turn := testutil.Turn{Text: "I will inspect the current work."}
				if action == "read" {
					turn.ToolCalls = []provider.ToolCall{{ID: id, Name: "read_file", Arguments: `{"path":"config/app.json"}`}}
				} else if action == "write" {
					turn.ToolCalls = []provider.ToolCall{{ID: id, Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(id) + `}`}}
				} else {
					// A harmless tool keeps the protocol running after commentary.
					turn.ToolCalls = []provider.ToolCall{{ID: id, Name: "ls", Arguments: `{"path":"."}`}}
				}
				turns = append(turns, turn, testutil.ErrorTurn(errors.New("same opaque service error")))
			}
			turns = append(turns,
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
				testutil.Turn{Text: "candidate prepared"})
			h, source, store, wg, _, worker, critic := newRepairHost(t, turns, nil)
			first, err := h.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
			if err != nil {
				t.Fatal(err)
			}
			request := host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID}
			for sequence := 1; sequence <= 2; sequence++ {
				attempt, err := store.LoadAttempt(wg, first.RunID, 1)
				if err != nil || attempt.Status() != work.AttemptInterrupted || attempt.Failure() != "" {
					t.Fatalf("service failure counted as code failure: %+v %v", attempt, err)
				}
				continued, err := h.HandleTurn(context.Background(), request)
				if err != nil {
					t.Fatal(err)
				}
				if continued.RunID != first.RunID || continued.AttemptID != first.AttemptID || (sequence == 2 && continued.RunStatus != work.RunCompleted) {
					t.Fatalf("same work did not resume: %+v", continued)
				}
			}
			if critic.CallCount() != 0 || worker.CallCount() != 6 {
				t.Fatalf("service interruptions invoked repair: critic=%d worker=%d", critic.CallCount(), worker.CallCount())
			}
		})
	}
}

func TestContinuationRejectsChangedTaskInputBeforeNewAttempt(t *testing.T) {
	source := copyFixture(t)
	input := filepath.Join(t.TempDir(), "brief.txt")
	if err := os.WriteFile(input, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("changed-input", testutil.ErrorTurn(errors.New("provider unavailable")))
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(t.TempDir())
	workGovernor := work.NewGovernor()
	draft := work.ContractDraft{Goal: "use the brief", ObservableResults: []string{"result exists"}}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will use it.", Contract: &draft}},
		Engine:  engine, Diagnoser: rejectingDiagnoser{}, Harness: unusedHarness{}, Store: store,
		WorkGovernor: workGovernor, AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcome.NewGovernor(),
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Use the brief.", Workspace: source,
		Inputs: []work.InputSpec{{Path: input}}, Authority: inputScope(source, input),
	})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first turn = %+v, %v", first, err)
	}
	if err := os.WriteFile(input, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID}); err == nil {
		t.Fatal("continuation accepted changed task input")
	}
	run, err := store.LoadRun(workGovernor, first.RunID)
	if err != nil || len(run.AttemptIDs()) != 1 {
		t.Fatalf("changed input created another Attempt: %+v, %v", run.AttemptIDs(), err)
	}
}

func TestContinuationRetainsAuthenticatedTaskMeaning(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := state.NewStore(root)
	h, source, _, wg, _, model, critic := newRepairHost(t, []testutil.Turn{
		testutil.ErrorTurn(errors.New("provider unavailable")),
		{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		{Text: "candidate prepared"},
	}, nil, func(d *host.Dependencies) { d.Store = store })
	first, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "continuity", RequestID: "initial", UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("initial interruption: %+v, %v", first, err)
	}
	run, contract, err := store.LoadRunWithContract(wg, first.RunID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "runs", run.ID(), contract.ID()+".json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	draft := contract.Draft()
	draft.Goal = "silently replace the confirmed task"
	replacement, err := wg.NewTaskContractRevision(run.ID(), 1, draft, contract.CreatedAt())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(replacement)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	calls := model.CallCount()
	request := host.TurnRequest{ConversationID: "continuity", RequestID: "continue", ContinueRunID: first.RunID}
	if _, err := h.HandleTurn(ctx, request); err == nil {
		t.Fatal("continued with a signed but unrelated task contract")
	}
	if model.CallCount() != calls || critic.CallCount() != 0 {
		t.Fatal("invalid task meaning reached execution or diagnosis")
	}
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	unchanged, err := store.LoadRun(wg, first.RunID)
	if err != nil || unchanged.Version() != run.Version() || len(unchanged.AttemptIDs()) != 1 {
		t.Fatalf("rejected continuation changed work state: %+v, %v", unchanged, err)
	}
	continued, err := h.HandleTurn(ctx, request)
	if err != nil || continued.RunID != first.RunID || continued.AttemptID != first.AttemptID || continued.RunStatus != work.RunCompleted {
		t.Fatalf("restored task did not continue: %+v, %v", continued, err)
	}
	_, restored, err := store.LoadRunWithContract(wg, first.RunID)
	if err != nil || restored.Identity() != contract.Identity() {
		t.Fatalf("continuation changed the task contract: %v", err)
	}
}

func TestPendingContinuationReturnsCommittedTurnIdentity(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupted=%t", interrupted), func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			store := state.NewStore(root)
			turns := []testutil.Turn{testutil.ErrorTurn(errors.New("provider unavailable"))}
			wantStatus := work.RunCompleted
			if interrupted {
				turns = append(turns, testutil.ErrorTurn(errors.New("provider still unavailable")))
				wantStatus = work.RunBlocked
			} else {
				turns = append(turns,
					testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
					testutil.Turn{Text: "candidate prepared"})
			}
			h, source, _, wg, _, worker, critic := newRepairHost(t, turns, nil, func(d *host.Dependencies) { d.Store = store })
			first, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "continuity", RequestID: "initial", UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
			if err != nil || first.RunStatus != work.RunBlocked {
				t.Fatalf("first turn: %+v, %v", first, err)
			}
			blocked, err := store.LoadRun(wg, first.RunID)
			if err != nil {
				t.Fatal(err)
			}
			request := host.TurnRequest{ConversationID: first.ConversationID, RequestID: "resume", ContinueRunID: first.RunID}
			hash, err := interaction.ContinuationFingerprint(request.ConversationID, request.ContinueRunID, false)
			if err != nil {
				t.Fatal(err)
			}
			const committedTurn = "turn-before-process-exit"
			_, pending, err := wg.ResumeRunForRequest(blocked, request.RequestID, hash, committedTurn, blocked.UpdatedAt().Add(time.Second))
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.MarshalIndent(pending, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			// Model the existing commit window: Attempt reached disk, Run did not.
			name := fmt.Sprintf("attempt-%04d-v%020d.json", pending.Sequence(), pending.Version())
			if err := os.WriteFile(filepath.Join(root, "runs", blocked.ID(), name), append(data, '\n'), 0o600); err != nil {
				t.Fatal(err)
			}
			resumed, err := h.HandleTurn(ctx, request)
			if err != nil || resumed.TurnID != committedTurn || resumed.RunStatus != wantStatus || resumed.AttemptID != pending.ID() {
				t.Fatalf("resumption lost persisted identity: %+v, %v", resumed, err)
			}
			current, err := store.LoadRun(wg, first.RunID)
			if err != nil || current.ActionTurnID() != resumed.TurnID || current.ActionRequestID() != request.RequestID || len(current.AttemptIDs()) != 2 {
				t.Fatalf("receipt differs from committed Run: %+v, %v", current, err)
			}
			calls := worker.CallCount()
			replayed, err := h.HandleTurn(ctx, request)
			if err != nil || replayed.TurnID != resumed.TurnID || replayed.AttemptID != resumed.AttemptID || worker.CallCount() != calls || critic.CallCount() != 0 {
				t.Fatalf("replay changed identity or re-executed work: %+v, %v", replayed, err)
			}
		})
	}
}
