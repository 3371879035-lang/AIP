package e2e_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

type countingDecider struct {
	result interaction.Result
	calls  int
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
	if err != nil || interrupted.Status() != work.AttemptInterrupted {
		t.Fatalf("prerequisite Attempt=%+v %v", interrupted, err)
	}
	second, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: first.ConversationID, ContinueRunID: first.RunID,
	})
	if err != nil || second.RunID != first.RunID || second.AttemptID != "attempt-0002" || second.RunStatus != work.RunCompleted {
		t.Fatalf("continued result=%+v %v", second, err)
	}
	history := []work.AttemptRecord{interrupted}
	latest, err := store.LoadAttempt(wg, first.RunID, 2)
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

func TestExecutionFailureBlocksAttemptAndContinuesSameRun(t *testing.T) {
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
	if err != nil || failedAttempt.Status() != work.AttemptFailed {
		t.Fatalf("failed Attempt = %+v, %v", failedAttempt, err)
	}
	foundFailure := false
	for _, evidenceID := range first.EvidenceIDs {
		record, loadErr := store.LoadEvidence(outcomeGovernor, workGovernor, first.RunID, evidenceID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if fact, ok := record.ExecutionFact(); ok && fact.Kind == execution.FactExecutionError {
			foundFailure = true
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
	if second.RunID != first.RunID || second.AttemptID != "attempt-0002" ||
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
	if err != nil || string(data) != partial {
		t.Fatalf("failed candidate bytes = %q, %v", data, err)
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
		t.Fatal("Attempt 2 did not observe Attempt 1 candidate bytes")
	}
	requestCount := len(model.Requests())
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID}); err == nil {
		t.Fatal("completed Run was resumed")
	}
	if decider.calls != 1 || len(model.Requests()) != requestCount {
		t.Fatal("rejected continuation reached Interaction or Execution")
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
