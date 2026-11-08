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
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

type revisionHarness struct {
	outcome.Harness
	goals []string
}

func (h *revisionHarness) Verify(ctx context.Context, request outcome.VerifyRequest) ([]outcome.Finding, error) {
	h.goals = append(h.goals, request.Contract.Draft().Goal)
	return h.Harness.Verify(ctx, request)
}

func TestConfirmedTaskRevisionContinuesSameRunAfterRestart(t *testing.T) {
	for _, sealed := range []bool{false, true} {
		t.Run(map[bool]string{false: "interrupted", true: "unaccepted-candidate"}[sealed], func(t *testing.T) {
			testTaskRevision(t, sealed)
		})
	}
}

func TestExplicitCorrectionRevisesSameRunWithoutConfirmation(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		t.Run(map[bool]string{false: "manual", true: "automatic"}[automatic], func(t *testing.T) {
			testExplicitCorrection(t, automatic)
		})
	}
}

func testExplicitCorrection(t *testing.T, automatic bool) {
	ctx := context.Background()
	source, stateRoot := copyFixture(t), t.TempDir()
	originalBytes, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := treeHash(source)
	if err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	manager, err := outcome.NewApplyManager(stateRoot, store)
	if err != nil {
		t.Fatal(err)
	}
	selection := runScope(source)
	if automatic {
		selection = authority.Selection{Profile: authority.Auto}
	}
	ids, clock, candidates := &sequenceIDs{}, &sequenceClock{next: time.Now()}, t.TempDir()
	compose := func(parent, worker provider.Provider) *host.TurnHost {
		d, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
		if err != nil {
			t.Fatal(err)
		}
		h, err := host.New(host.Dependencies{Decider: d, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, ApplyManager: manager, CandidateRoot: candidates, Clock: clock, IDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	first, err := compose(testutil.NewMock("parent", interactionTurn(`{"disposition":"run","message":"Keep disabled","task_contract":{"goal":"Keep export disabled","observable_results":["export disabled"]}}`)), testutil.NewMock("worker", testutil.ErrorTurn(errors.New("connection interrupted")))).HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "first", UserInput: "Keep export disabled", Workspace: source, Authority: selection})
	if err != nil || first.Disposition != interaction.Run || first.UnderstandingID == "" || first.RunStatus != work.RunBlocked {
		t.Fatalf("initial=%+v %v", first, err)
	}
	if after, err := treeHash(source); err != nil || after != before {
		t.Fatalf("interrupted work changed the source: %v", err)
	}
	old, err := store.LoadRun(wg, first.RunID)
	if err != nil {
		t.Fatal(err)
	}
	worker := testutil.NewMock("worker", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}}, testutil.Turn{Text: "Export enabled; other settings retained."})
	parent := testutil.NewMock("parent", interactionTurn(`{"disposition":"continue","message":"Enable export instead; leave the other settings unchanged.","run_id":`+quoted(first.RunID)+`,"base_contract_id":"task-contract-0001","task_contract":{"goal":"Enable export instead","observable_results":["export enabled","other settings unchanged"]}}`))
	h := compose(parent, worker)
	last, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "correction", UserInput: "Enable export instead. Keep all other settings unchanged.", Workspace: source, Authority: selection})
	if err != nil || last.RunID != first.RunID || last.RunStatus != work.RunCompleted || parent.CallCount() != 1 || worker.CallCount() != 2 {
		t.Fatalf("correction=%+v %v", last, err)
	}
	current, err := store.LoadRun(wg, first.RunID)
	if err != nil || current.AuthorityGrantID() != old.AuthorityGrantID() || len(current.AttemptIDs()) != 2 {
		t.Fatalf("lost continuity or expanded permissions: %+v %v", current, err)
	}
	contract, err := store.LoadCurrentTaskContract(wg, first.RunID)
	if err != nil || contract.Revision() != 2 || contract.Draft().Goal != "Enable export instead" || !requestContains(worker.Requests()[0], "Enable export instead") {
		t.Fatalf("old goal remained active: %+v %v", contract, err)
	}
	unusedParent, unusedWorker := testutil.NewMock("unused-parent"), testutil.NewMock("unused-worker")
	restarted := compose(unusedParent, unusedWorker)
	restored, err := restarted.InspectRun("c", first.RunID)
	if err != nil || restored.ContractRevisionID != last.ContractRevisionID || restored.RunStatus != work.RunCompleted {
		t.Fatalf("restart lost revision: %+v %v", restored, err)
	}
	replayed, err := restarted.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "correction", UserInput: "Enable export instead. Keep all other settings unchanged.", Workspace: source, Authority: selection})
	if err != nil || replayed.TurnID != last.TurnID || replayed.ContractRevisionID != last.ContractRevisionID || len(unusedParent.Requests()) != 0 || len(unusedWorker.Requests()) != 0 {
		t.Fatalf("replayed correction requested confirmation or repeated work: %+v %v", replayed, err)
	}
	oldContract, err := store.LoadTaskContract(wg, first.RunID, 1)
	if err != nil || oldContract.Draft().Goal != "Keep export disabled" {
		t.Fatalf("correction overwrote the old contract: %+v %v", oldContract, err)
	}
	if automatic {
		if last.Delivery != outcome.Delivered || restored.Delivery != outcome.Delivered || replayed.DeliveryID != last.DeliveryID {
			t.Fatalf("corrected result was not applied or restored: %+v", last)
		}
		actual, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
		if err != nil || string(actual) != correctConfig {
			t.Fatalf("project does not reflect corrected goal: %q %v", actual, err)
		}
		delivery, err := store.LoadDelivery(og, wg, last.RunID, last.DeliveryID)
		if err != nil || len(delivery.ApplicationItems()) != 1 {
			t.Fatalf("corrected delivery unavailable: %v", err)
		}
		backup, err := os.ReadFile(delivery.ApplicationItems()[0].BackupPath)
		if err != nil || string(backup) != string(originalBytes) {
			t.Fatalf("corrected task lost original backup: %v", err)
		}
	} else if after, err := treeHash(source); err != nil || after != before {
		t.Fatalf("manual correction changed the source before delivery: %v", err)
	}
}

func TestRejectedFutureRevisionDoesNotBlockLaterRun(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(map[bool]string{false: "before-confirmation", true: "after-interrupted-confirmation"}[retry], func(t *testing.T) {
			testRejectedFutureRevision(t, retry)
		})
	}
}

func testRejectedFutureRevision(t *testing.T, retry bool) {
	ctx := context.Background()
	source, stateRoot := copyFixture(t), t.TempDir()
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	ids, clock := &sequenceIDs{}, &sequenceClock{next: time.Now()}
	candidates := t.TempDir()
	compose := func(parent, worker provider.Provider) *host.TurnHost {
		d, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
		if err != nil {
			t.Fatal(err)
		}
		h, err := host.New(host.Dependencies{Decider: d, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: candidates, Clock: clock, IDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	first, err := compose(testutil.NewMock("initial", interactionTurn(`{"disposition":"run","message":"Keep disabled","task_contract":{"goal":"Keep export disabled","observable_results":["export disabled"]}}`)), testutil.NewMock("interrupted", testutil.ErrorTurn(errors.New("connection lost")))).HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "initial", UserInput: "Keep disabled", Workspace: source, Authority: runScope(source)})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first=%+v %v", first, err)
	}
	future := `{"disposition":"clarify","message":"Enable export instead?","run_id":` + quoted(first.RunID) + `,"base_contract_id":"task-contract-0002","task_contract":{"goal":"Enable export instead","observable_results":["export enabled"]}}`
	unused := testutil.NewMock("unused")
	rejectFuture := func() {
		if _, err := compose(testutil.NewMock("future", interactionTurn(future)), unused).HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "future", UserInput: "Change goal", Workspace: source, Authority: runScope(source)}); err == nil {
			t.Fatal("future revision accepted")
		}
	}
	if !retry {
		rejectFuture()
	}
	proposal := strings.ReplaceAll(future, "task-contract-0002", "task-contract-0001")
	h := compose(testutil.NewMock("current", interactionTurn(proposal)), testutil.NewMock("second-interruption", testutil.ErrorTurn(errors.New("connection lost again"))))
	pending, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "current", UserInput: "Enable export instead", Workspace: source, Authority: runScope(source)})
	if err != nil || pending.UnderstandingID == "" {
		t.Fatalf("pending=%+v %v", pending, err)
	}
	confirm := host.TurnRequest{ConversationID: "c", RequestID: "confirm", UserInput: "Yes", Workspace: source, ConfirmUnderstandingID: pending.UnderstandingID, Authority: runScope(source)}
	if retry {
		now := clock.next
		clock.next = now.Add(-time.Hour)
		if _, err := h.HandleTurn(ctx, confirm); err == nil || !strings.Contains(err.Error(), "resume Run") {
			t.Fatalf("failed to interrupt confirmation after interaction commit: %v", err)
		}
		clock.next = now
		rejectFuture()
		h = compose(unused, testutil.NewMock("resumed-confirmation", testutil.ErrorTurn(errors.New("connection lost again"))))
	}
	second, err := h.HandleTurn(ctx, confirm)
	if err != nil || second.RunStatus != work.RunBlocked || second.ContractRevisionID != "task-contract-0002" {
		t.Fatalf("second=%+v %v", second, err)
	}
	worker := testutil.NewMock("finish", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}}, testutil.Turn{Text: "Enabled"})
	final, err := compose(unused, worker).HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "continue", ContinueRunID: first.RunID})
	if err != nil || final.RunID != first.RunID || final.RunStatus != work.RunCompleted || len(worker.Requests()) != 2 {
		t.Fatalf("rejected historical proposal blocked valid continuation: %+v %v", final, err)
	}
}

func testTaskRevision(t *testing.T, sealed bool) {
	ctx := context.Background()
	source, stateRoot, candidates := copyFixture(t), t.TempDir(), t.TempDir()
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	ids, clock := &sequenceIDs{}, &sequenceClock{next: time.Now()}
	harness := &revisionHarness{Harness: newAppConfigHarness(t, source)}
	compose := func(parent, worker provider.Provider) *host.TurnHost {
		d, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
		if err != nil {
			t.Fatal(err)
		}
		h, err := host.New(host.Dependencies{Decider: d, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{}, Harness: harness, Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: candidates, Clock: clock, IDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	parent := testutil.NewMock("parent", interactionTurn(`{"disposition":"run","message":"Keep export disabled.","task_contract":{"goal":"Keep export disabled","observable_results":["export is disabled"]}}`))
	initial := []testutil.Turn{testutil.ErrorTurn(errors.New("connection lost"))}
	if sealed {
		// The unaccepted candidate must actually fail: leaving the existing
		// disabled value alone already satisfies this initial user request.
		initial = []testutil.Turn{
			{ToolCalls: []provider.ToolCall{{ID: "broken-config", Name: "write_file", Arguments: `{"path":"config/app.json","content":"{"}`}}},
			{Text: "Export remains disabled."},
		}
	}
	first, err := compose(parent, testutil.NewMock("worker", initial...)).HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "initial", UserInput: "Keep export disabled", Workspace: source, Authority: runScope(source)})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	if sealed {
		if first.View == nil || first.View.Candidate == "" || first.AcceptanceID == "" {
			t.Fatal("negative control did not reach independent inspection")
		}
		data, err := os.ReadFile(filepath.Join(first.View.Candidate, "config/app.json"))
		if err != nil || string(data) != "{" {
			t.Fatalf("negative control did not contain the damaged JSON: %q, %v", data, err)
		}
	}
	original, err := store.LoadRun(wg, first.RunID)
	if err != nil {
		t.Fatal(err)
	}
	// A revision still needs the current target; explicit user corrections do
	// not need another confirmation just because the contract changes.
	bad := `{"disposition":"continue","message":"Proceed immediately","run_id":` + quoted(first.RunID) + `,"task_contract":{"goal":"Enable export instead","observable_results":["export enabled"]}}`
	blockedWorker := testutil.NewMock("must-not-execute-unconfirmed-revision")
	if _, err := compose(testutil.NewMock("invalid", interactionTurn(bad)), blockedWorker).HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "bad", UserInput: "Change the goal", Workspace: source, Authority: runScope(source)}); err == nil || len(blockedWorker.Requests()) != 0 {
		t.Fatalf("unconfirmed goal changed: %v", err)
	}
	proposal := `{"disposition":"clarify","message":"Change the goal to enable export, preserving the other settings?","run_id":` + quoted(first.RunID) + `,"base_contract_id":"task-contract-0001","task_contract":{"goal":"Enable export instead","observable_results":["export is enabled","unrelated settings remain unchanged"]}}`
	for _, invalid := range []string{"stale-base", "other-conversation", "other-workspace"} {
		payload, conversation, workspace := proposal, "c", source
		switch invalid {
		case "stale-base":
			payload = strings.ReplaceAll(payload, "task-contract-0001", "task-contract-0099")
		case "other-conversation":
			conversation = "other"
		case "other-workspace":
			workspace = copyFixture(t)
		}
		if _, err := compose(testutil.NewMock("invalid", interactionTurn(payload)), blockedWorker).HandleTurn(ctx, host.TurnRequest{ConversationID: conversation, RequestID: invalid, UserInput: "Revise the goal", Workspace: workspace, Authority: runScope(workspace)}); err == nil {
			t.Fatalf("%s revision accepted", invalid)
		}
	}
	unused := testutil.NewMock("must-not-work-before-confirmation")
	h := compose(testutil.NewMock("proposal", interactionTurn(proposal)), unused)
	pending, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "correction", UserInput: "Change the goal: enable export instead, leave other settings alone.", Workspace: source, Authority: runScope(source)})
	if err != nil || pending.Disposition != interaction.Clarify || pending.UnderstandingID == "" {
		t.Fatalf("proposal=%+v err=%v", pending, err)
	}
	if len(unused.Requests()) != 0 {
		t.Fatal("proposal started execution")
	}
	if pending.RunID != first.RunID || pending.ContractRevisionID != original.ContractRevisionID() {
		t.Fatal("confirmation lost its target")
	}
	if _, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "bypass", ContinueRunID: first.RunID}); err == nil || len(unused.Requests()) != 0 {
		t.Fatal("ordinary continue bypassed pending revision")
	}
	// Invalidating an old confirmation must not revive the old task goal.
	continuation := `{"disposition":"continue","message":"Resume the old goal","run_id":` + quoted(first.RunID) + `}`
	h = compose(testutil.NewMock("stale-continuation", interactionTurn(continuation)), unused)
	if _, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "natural-bypass", UserInput: "Go on", Workspace: source, Authority: runScope(source)}); err == nil || len(unused.Requests()) != 0 {
		t.Fatal("natural continue discarded the revised goal")
	}
	h = compose(testutil.NewMock("restart"), unused)
	if _, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "retry-bypass", ContinueRunID: first.RunID}); err == nil || len(unused.Requests()) != 0 {
		t.Fatal("restart after rejected continuation revived the old goal")
	}
	// A fresh proposal is needed because the old confirmation was superseded.
	h = compose(testutil.NewMock("fresh-proposal", interactionTurn(proposal)), unused)
	pending, err = h.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "re-propose", UserInput: "To clarify: enable export, keep the other settings.", Workspace: source, Authority: runScope(source)})
	if err != nil || pending.UnderstandingID == "" {
		t.Fatalf("re-propose=%+v %v", pending, err)
	}
	contract, err := store.LoadCurrentTaskContract(wg, first.RunID)
	if err != nil || contract.Draft().Goal != "Keep export disabled" {
		t.Fatalf("unconfirmed revision replaced contract: %+v %v", contract, err)
	}
	worker := testutil.NewMock("revised", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}}, testutil.Turn{Text: "Export is enabled."})
	parent = testutil.NewMock("confirmation-does-not-reinterpret")
	h = compose(parent, worker)
	request := host.TurnRequest{ConversationID: "c", RequestID: "confirm", UserInput: "Yes", InReplyToTurnID: pending.TurnID, ConfirmUnderstandingID: pending.UnderstandingID, Workspace: source, Authority: runScope(source)}
	final, err := h.HandleTurn(ctx, request)
	if err != nil || final.RunID != first.RunID || final.RunStatus != work.RunCompleted {
		t.Fatalf("revision=%+v err=%v", final, err)
	}
	if len(parent.Requests()) != 0 || len(harness.goals) == 0 || harness.goals[len(harness.goals)-1] != "Enable export instead" {
		t.Fatalf("wrong independent acceptance: %v", harness.goals)
	}
	messages := worker.Requests()[0].Messages
	currentTask := string(currentTaskData(t, messages))
	if !strings.Contains(currentTask, "Enable export instead") || strings.Contains(currentTask, "Keep export disabled") {
		t.Fatal("worker still governed by old goal")
	}
	current, err := store.LoadRun(wg, first.RunID)
	if err != nil || current.AuthorityGrantID() != original.AuthorityGrantID() || len(current.AttemptIDs()) != 2 {
		t.Fatalf("changed authority or lost continuity: %+v %v", current, err)
	}
	old, err := store.LoadTaskContract(wg, first.RunID, 1)
	if err != nil || old.Draft().Goal != "Keep export disabled" {
		t.Fatal("old task meaning was overwritten")
	}
	contract, err = store.LoadCurrentTaskContract(wg, first.RunID)
	if err != nil || contract.Revision() != 2 || contract.Draft().Goal != "Enable export instead" {
		t.Fatalf("current contract=%+v %v", contract, err)
	}
	if _, err := store.LoadAttemptEvidence(og, wg, first.RunID, 1); err != nil {
		t.Fatalf("historical evidence lost: %v", err)
	}
	if sealed {
		if _, err := store.LoadAcceptance(og, wg, first.RunID, first.AcceptanceID); err != nil {
			t.Fatalf("old acceptance unreadable: %v", err)
		}
		if _, err := store.LoadDelivery(og, wg, first.RunID, first.DeliveryID); err != nil {
			t.Fatalf("old delivery unreadable: %v", err)
		}
		if final.AcceptanceID == first.AcceptanceID || final.DeliveryID == first.DeliveryID {
			t.Fatal("new goal reused old acceptance or delivery")
		}
	}
	replayed, err := compose(parent, worker).HandleTurn(ctx, request)
	if err != nil || replayed.RunID != final.RunID || replayed.TurnID != final.TurnID || len(worker.Requests()) != 2 {
		t.Fatalf("replay=%+v %v", replayed, err)
	}
}
