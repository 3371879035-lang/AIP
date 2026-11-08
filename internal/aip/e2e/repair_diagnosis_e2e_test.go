package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestRepeatedFailureRequiresLocalDiagnosisBeforeAttemptThree(t *testing.T) {
	turnHost, source, store, workGovernor, outcomeGovernor, executionModel, diagnosisModel := newRepeatedFailureHost(t, outcome.RepairLocal, false)

	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	if err != nil || first.RunStatus != work.RunBlocked || first.AttemptID != "attempt-0001" {
		t.Fatalf("Attempt 1 = %+v, %v", first, err)
	}
	second, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil || second.RunStatus != work.RunBlocked || second.AttemptID != "attempt-0002" {
		t.Fatalf("Attempt 2 = %+v, %v", second, err)
	}
	if diagnosisModel.CallCount() != 0 {
		t.Fatal("diagnosis ran before a third write was requested")
	}

	third, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil {
		t.Fatalf("Attempt 3: %v", err)
	}
	if third.RunID != first.RunID || third.AttemptID != "attempt-0003" || third.RunStatus != work.RunCompleted ||
		third.Verification != outcome.Verified || diagnosisModel.CallCount() != 1 {
		t.Fatalf("Attempt 3 receipt = %+v, diagnosis calls=%d", third, diagnosisModel.CallCount())
	}
	if executionModel.CallCount() != 6 {
		t.Fatalf("execution calls = %d, want 6", executionModel.CallCount())
	}
	firstAttempt, err := store.LoadAttempt(workGovernor, first.RunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	thirdAttempt, err := store.LoadAttempt(workGovernor, first.RunID, 3)
	if err != nil || thirdAttempt.AuthorityGrantID() != firstAttempt.AuthorityGrantID() {
		t.Fatalf("diagnosis changed Authority: first=%q third=%q, %v", firstAttempt.AuthorityGrantID(), thirdAttempt.AuthorityGrantID(), err)
	}
	secondEvidence, err := store.LoadAttemptEvidence(outcomeGovernor, workGovernor, first.RunID, 2)
	if err != nil {
		t.Fatal(err)
	}
	foundDiagnosis := false
	for _, record := range secondEvidence {
		if result, ok := record.RepairDiagnosis(); ok {
			foundDiagnosis = result.Scope == outcome.RepairLocal && result.Metrics.SameFailureCount == 2
		}
	}
	if !foundDiagnosis {
		t.Fatal("local repair diagnosis was not persisted against Attempt 2")
	}
}

func TestCompletedContinuationRequestDoesNotCreateAnotherAttempt(t *testing.T) {
	turnHost, source, store, workGovernor, _, executionModel, diagnosisModel := newRepeatedFailureHost(t, outcome.RepairLocal, false)
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: "conversation-one", RequestID: "initial-request",
		UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("Attempt 1 = %+v, %v", first, err)
	}
	request := host.TurnRequest{
		ConversationID: first.ConversationID, RequestID: "continue-request", ContinueRunID: first.RunID,
	}
	second, err := turnHost.HandleTurn(context.Background(), request)
	if err != nil || second.AttemptID != "attempt-0002" || second.RunStatus != work.RunBlocked {
		t.Fatalf("Attempt 2 = %+v, %v", second, err)
	}
	replayed, err := turnHost.HandleTurn(context.Background(), request)
	if err != nil || replayed.RunID != first.RunID || replayed.AttemptID != second.AttemptID || replayed.RunStatus != work.RunBlocked {
		t.Fatalf("continuation replay = %+v, %v", replayed, err)
	}
	if executionModel.CallCount() != 4 || diagnosisModel.CallCount() != 0 {
		t.Fatalf("continuation replay executed again: execution=%d diagnosis=%d", executionModel.CallCount(), diagnosisModel.CallCount())
	}
	if _, err := store.LoadAttempt(workGovernor, first.RunID, 3); err == nil {
		t.Fatal("continuation replay created Attempt 3")
	}
}

func TestRequestIDCannotCrossInitialAndContinuationActions(t *testing.T) {
	turnHost, source, _, _, _, executionModel, _ := newRepeatedFailureHost(t, outcome.RepairLocal, false)
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: "conversation-one", RequestID: "initial-request",
		UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("Attempt 1 = %+v, %v", first, err)
	}
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: first.ConversationID, RequestID: "initial-request", ContinueRunID: first.RunID,
	}); err == nil || !strings.Contains(err.Error(), "different input") {
		t.Fatalf("initial request ID reused for continuation = %v", err)
	}
	second, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: first.ConversationID, RequestID: "continue-request", ContinueRunID: first.RunID,
	})
	if err != nil || second.AttemptID != "attempt-0002" {
		t.Fatalf("Attempt 2 = %+v, %v", second, err)
	}
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: first.ConversationID, RequestID: "continue-request",
		UserInput: "Start another task.", Workspace: source, Authority: runScope(source),
	}); err == nil || !strings.Contains(err.Error(), "different input") {
		t.Fatalf("continuation request ID reused for initial turn = %v", err)
	}
	if calls := executionModel.CallCount(); calls != 4 {
		t.Fatalf("cross-action replay executed model; calls=%d", calls)
	}
}

func TestOpaqueContinuationRequestIDIsAccepted(t *testing.T) {
	turnHost, source, _, _, _, _, _ := newRepeatedFailureHost(t, outcome.RepairLocal, false)
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: "conversation-one", RequestID: "REQ-INITIAL",
		UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	if err != nil {
		t.Fatalf("initial opaque request ID: %v", err)
	}
	second, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: first.ConversationID, RequestID: "REQ-CONTINUE-550E8400", ContinueRunID: first.RunID,
	})
	if err != nil || second.AttemptID != "attempt-0002" {
		t.Fatalf("opaque continuation request ID = %+v, %v", second, err)
	}
}

func TestStructuralDiagnosisContinuesSameRunWithItsRecommendation(t *testing.T) {
	turnHost, source, _, _, _, worker, critic := newRepeatedFailureHost(t, outcome.RepairStructural, false)
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)})
	if err != nil {
		t.Fatal(err)
	}
	continuation := host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID}
	if _, err := turnHost.HandleTurn(context.Background(), continuation); err != nil {
		t.Fatal(err)
	}
	third, err := turnHost.HandleTurn(context.Background(), continuation)
	if err != nil || third.RunID != first.RunID || third.AttemptID != "attempt-0003" || worker.CallCount() != 6 || critic.CallCount() != 1 {
		t.Fatalf("structural continuation = %+v, %v; worker=%d critic=%d", third, err, worker.CallCount(), critic.CallCount())
	}
	var prompt strings.Builder
	for _, message := range worker.Requests()[4].Messages {
		prompt.WriteString(message.Content)
	}
	if !strings.Contains(prompt.String(), "structural") {
		t.Fatal("worker did not receive the diagnosis")
	}
}

func TestSemanticDiagnosisIsAdviceNotAContinuationVeto(t *testing.T) {
	h, source, store, wg, _, worker, critic := newRepeatedFailureHost(t, outcome.RepairSemantic, false)
	first, err := h.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)})
	if err != nil {
		t.Fatal(err)
	}
	request := host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID}
	if _, err := h.HandleTurn(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	last, err := h.HandleTurn(context.Background(), request)
	if err != nil || last.RunID != first.RunID || last.RunStatus != work.RunCompleted || worker.CallCount() != 6 || critic.CallCount() != 1 {
		t.Fatalf("diagnosis vetoed authorized continuation: %+v %v worker=%d critic=%d", last, err, worker.CallCount(), critic.CallCount())
	}
	if !requestContains(worker.Requests()[4], "semantic") {
		t.Fatal("diagnosis was discarded instead of reconsidered")
	}
	contract, err := store.LoadCurrentTaskContract(wg, first.RunID)
	if err != nil || contract.Draft().Goal != "enable export in the application configuration" {
		t.Fatalf("diagnosis changed user goal: %+v %v", contract, err)
	}
}

func TestFurtherAttemptsUseFreshDiagnosisInsteadOfAThreeAttemptLimit(t *testing.T) {
	var turns []testutil.Turn
	for _, content := range []string{"first", "second", "third"} {
		turns = append(turns,
			testutil.Turn{ToolCalls: []provider.ToolCall{{ID: content, Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(content) + `}`}}},
			testutil.Turn{Text: "candidate prepared for verification"},
		)
	}
	turns = append(turns,
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "fourth", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	diagnoses := []testutil.Turn{}
	for _, scope := range []string{"local", "structural"} {
		diagnoses = append(diagnoses, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: scope, Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"` + scope + `","explanation":"Review hypothesis: the configuration edit is incomplete.","next_step":"Use current evidence to reconsider the approach."}`}}})
	}
	var dependencies host.Dependencies
	turnHost, source, store, workGovernor, _, executionModel, diagnosisModel := newRepairHost(t, turns, diagnoses, func(d *host.Dependencies) { dependencies = *d })
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil {
		t.Fatal(err)
	}
	third, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: second.RunID})
	if err != nil || third.AttemptID != "attempt-0003" || third.RunStatus != work.RunBlocked {
		t.Fatalf("diagnosed Attempt 3 = %+v, %v", third, err)
	}
	restarted, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	fourth, err := restarted.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: third.RunID})
	if err != nil || fourth.RunID != first.RunID || fourth.AttemptID != "attempt-0004" || fourth.RunStatus != work.RunCompleted || fourth.Verification != outcome.Verified {
		t.Fatalf("Attempt 4 = %+v, %v", fourth, err)
	}
	if diagnosisModel.CallCount() != 2 || executionModel.CallCount() != 8 || !requestContains(executionModel.Requests()[6], "structural") {
		t.Fatalf("fresh diagnosis missing: diagnosis=%d execution=%d", diagnosisModel.CallCount(), executionModel.CallCount())
	}
	type observation struct {
		AttemptID string   `json:"attempt_id"`
		Diffs     []string `json:"public_diffs"`
	}
	var latest struct {
		Current []observation `json:"failed_observations"`
		History *struct {
			Observations []observation `json:"observations"`
			Reviews      []struct {
				Hypothesis  string   `json:"hypothesis"`
				EvidenceIDs []string `json:"evidence_ids"`
			} `json:"reviews"`
		} `json:"history"`
	}
	input := diagnosisModel.Requests()[1].Messages[1].Content
	if err := json.Unmarshal([]byte(input), &latest); err != nil {
		t.Fatal(err)
	}
	if len(latest.Current) != 2 || latest.Current[0].AttemptID != "attempt-0002" || latest.Current[1].AttemptID != "attempt-0003" {
		t.Fatalf("diagnosis used an obsolete current failure pair: %s", input)
	}
	if latest.History == nil || len(latest.History.Reviews) != 1 || len(latest.History.Observations) != 1 ||
		latest.History.Observations[0].AttemptID != "attempt-0001" || len(latest.History.Observations[0].Diffs) == 0 ||
		latest.History.Reviews[0].Hypothesis != "Review hypothesis: the configuration edit is incomplete." || len(latest.History.Reviews[0].EvidenceIDs) == 0 {
		t.Fatalf("restart lost the prior hypothesis or its observed results: %s", input)
	}
	if strings.Contains(input, "candidate prepared") || strings.Contains(diagnosisModel.Requests()[0].Messages[1].Content, `"history"`) {
		t.Fatal("history leaked worker narrative or expanded the first diagnosis")
	}
	firstAttempt, err := store.LoadAttempt(workGovernor, first.RunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	fourthAttempt, err := store.LoadAttempt(workGovernor, first.RunID, 4)
	if err != nil || fourthAttempt.AuthorityGrantID() != firstAttempt.AuthorityGrantID() || firstAttempt.Status() != work.AttemptSucceeded {
		t.Fatalf("continuation changed authority or old failure: %v", err)
	}
}

func TestRepairAdviceDoesNotPermanentlyPreventRecheckingTheTask(t *testing.T) {
	for _, scope := range []outcome.RepairScope{outcome.RepairNoChange, outcome.RepairNonCode, outcome.RepairUnknown} {
		t.Run(string(scope), func(t *testing.T) {
			h, source, _, _, _, worker, critic := newRepeatedFailureHost(t, scope, false)
			first, err := h.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)})
			if err != nil {
				t.Fatal(err)
			}
			request := host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID}
			if _, err := h.HandleTurn(context.Background(), request); err != nil {
				t.Fatal(err)
			}
			continued, err := h.HandleTurn(context.Background(), request)
			if err != nil || continued.RunID != first.RunID || continued.RunStatus != work.RunCompleted || continued.Verification != outcome.Verified || critic.CallCount() != 1 || worker.CallCount() != 6 {
				t.Fatalf("diagnosis became a permanent veto: %+v %v critic=%d worker=%d", continued, err, critic.CallCount(), worker.CallCount())
			}
			if !requestContains(worker.Requests()[4], string(scope)) || !requestContains(worker.Requests()[4], "The two attempts share one failure.") {
				t.Fatal("continuation lost independent diagnosis")
			}
		})
	}
}

func TestInvalidDiagnosisFailsClosedBeforeAttemptThree(t *testing.T) {
	turnHost, source, store, workGovernor, _, executionModel, diagnosisModel := newRepeatedFailureHostWithDiagnosisTurns(t, []testutil.Turn{{Text: "keep patching"}}, false)
	first, _ := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	second, _ := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: second.RunID}); err == nil {
		t.Fatal("invalid diagnosis was accepted")
	}
	run, err := store.LoadRun(workGovernor, first.RunID)
	if err != nil || run.Status() != work.RunBlocked {
		t.Fatalf("Run after invalid diagnosis = %+v, %v", run, err)
	}
	if _, err := store.LoadAttempt(workGovernor, first.RunID, 3); err == nil {
		t.Fatal("invalid diagnosis created Attempt 3")
	}
	if diagnosisModel.CallCount() != 1 || executionModel.CallCount() != 4 {
		t.Fatalf("invalid diagnosis reached execution: diagnosis=%d execution=%d", diagnosisModel.CallCount(), executionModel.CallCount())
	}
}

func TestDifferentFailuresDoNotTriggerRepeatedFailureDiagnosis(t *testing.T) {
	source := copyFixture(t)
	executionModel := testutil.NewMock("aip-execution",
		testutil.ErrorTurn(errors.New("first failure")),
		testutil.ErrorTurn(errors.New("different failure")),
		testutil.ErrorTurn(errors.New("third distinct failure")),
		testutil.ErrorTurn(errors.New("fourth distinct failure")),
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-5", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	engine, err := execution.NewEngine(executionModel)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{Goal: "enable export", ObservableResults: []string{"export is enabled"}}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will update it.", Contract: &draft}},
		Engine:  engine, Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: state.NewStore(t.TempDir()),
		WorkGovernor: work.NewGovernor(), AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcome.NewGovernor(),
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	if err != nil {
		t.Fatal(err)
	}
	last := first
	for i := 0; i < 4; i++ {
		last, err = turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
		if err != nil {
			t.Fatal(err)
		}
	}
	if last.AttemptID != first.AttemptID || last.RunStatus != work.RunCompleted {
		t.Fatalf("different failures did not continue normally: %+v", last)
	}
}

func newRepeatedFailureHost(t *testing.T, scope outcome.RepairScope, thirdFails bool) (*host.TurnHost, string, *state.Store, *work.Governor, *outcome.Governor, *testutil.MockProvider, *testutil.MockProvider) {
	t.Helper()
	return newRepeatedFailureHostWithDiagnosisTurns(t, []testutil.Turn{{ToolCalls: []provider.ToolCall{{
		ID: "diagnosis-1", Name: "aip_submit_repair_diagnosis",
		Arguments: `{"scope":"` + string(scope) + `","explanation":"The two attempts share one failure.","next_step":"Use the scope selected from the public evidence."}`,
	}}}}, thirdFails)
}

func newRepeatedFailureHostWithDiagnosisTurns(t *testing.T, diagnosisTurns []testutil.Turn, thirdFails bool) (*host.TurnHost, string, *state.Store, *work.Governor, *outcome.Governor, *testutil.MockProvider, *testutil.MockProvider) {
	t.Helper()
	firstPartial := "{\n  \"name\": \"sample\",\n  \"attempt\": 1\n}\n"
	secondPartial := "{\n  \"name\": \"sample\",\n  \"attempt\": 2\n}\n"
	turns := []testutil.Turn{
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-1", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(firstPartial) + `}`}}},
		testutil.Turn{Text: "candidate prepared for verification"},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-2", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(secondPartial) + `}`}}},
		testutil.Turn{Text: "candidate prepared for verification"},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-3", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
	}
	if thirdFails {
		turns[len(turns)-1].ToolCalls[0].Arguments = `{"path":"config/app.json","content":` + quoted(secondPartial) + `}`
		turns = append(turns, testutil.Turn{Text: "candidate prepared for verification"})
	} else {
		turns = append(turns, testutil.Turn{Text: "candidate prepared"})
	}
	return newRepairHost(t, turns, diagnosisTurns)
}

func newRepairHost(t *testing.T, turns, diagnosisTurns []testutil.Turn, configure ...func(*host.Dependencies)) (*host.TurnHost, string, *state.Store, *work.Governor, *outcome.Governor, *testutil.MockProvider, *testutil.MockProvider) {
	t.Helper()
	executionModel := testutil.NewMock("aip-execution", turns...)
	engine, err := execution.NewEngine(executionModel)
	if err != nil {
		t.Fatal(err)
	}
	diagnosisModel := testutil.NewMock("aip-diagnosis", diagnosisTurns...)
	diagnoser, err := diagnosis.NewProviderDiagnoser(diagnosisModel)
	if err != nil {
		t.Fatal(err)
	}
	source := copyFixture(t)
	store := state.NewStore(t.TempDir())
	workGovernor := work.NewGovernor()
	outcomeGovernor := outcome.NewGovernor()
	draft := work.ContractDraft{
		Goal: "enable export in the application configuration", ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints: []string{"preserve unrelated configuration values"},
	}
	dependencies := host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will update the configuration.", Contract: &draft}},
		Engine:  engine, Diagnoser: diagnoser, Harness: newAppConfigHarness(t, source), Store: store,
		WorkGovernor: workGovernor, AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcomeGovernor,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	}
	for _, apply := range configure {
		apply(&dependencies)
	}
	turnHost, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	return turnHost, source, store, workGovernor, outcomeGovernor, executionModel, diagnosisModel
}
