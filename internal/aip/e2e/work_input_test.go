package e2e_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

type workInputModel struct {
	model  provider.Provider
	before func(int)
	calls  int
}

type lateInputDecider struct {
	*interaction.ProviderDecider
	afterSave func([]provider.Message)
}

func (d *lateInputDecider) WithSession(id string, use func(*agent.Session, func([]provider.Message) error) error) error {
	return d.ProviderDecider.WithSession(id, func(session *agent.Session, save func([]provider.Message) error) error {
		return use(session, func(messages []provider.Message) error {
			if err := save(messages); err != nil {
				return err
			}
			d.afterSave(messages)
			return nil
		})
	})
}

func TestLateAcceptedInputBlocksOldCompletionAndSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	source, stateRoot, candidates := copyFixture(t), t.TempDir(), t.TempDir()
	attachment := filepath.Join(t.TempDir(), "late.docx")
	writeTaskDOCX(t, attachment, `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>late-attachment-marker</w:t></w:r></w:p></w:body></w:document>`)
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	ids, clock := &sequenceIDs{}, &sequenceClock{next: time.Now()}
	parent := testutil.NewMock("parent", interactionTurn(`{"disposition":"run","message":"Enable export.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`))
	d, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
	if err != nil {
		t.Fatal(err)
	}
	var h *host.TurnHost
	queued := false
	late := &lateInputDecider{ProviderDecider: d, afterSave: func(messages []provider.Message) {
		if queued || messages[len(messages)-1].Content != "finished-before-late-input" {
			return
		}
		match, found, err := store.FindRunRequest(ctx, wg, "c", "initial")
		if err != nil || !found {
			t.Fatalf("run: %v %v", found, err)
		}
		if err := h.QueueInput(ctx, "c", match.Run.ID(), "late", "Recheck existing settings. late-input-marker", work.InputSpec{Path: attachment}); err != nil {
			t.Fatal(err)
		}
		queued = true
	}}
	worker := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "finished-before-late-input"})
	h, err = host.New(host.Dependencies{Decider: late, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: candidates, Clock: clock, IDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	first, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "initial", UserInput: "Enable export", Workspace: source, Authority: inputScope(source, attachment)})
	if err != nil || !queued || first.RunStatus != work.RunBlocked || first.AcceptanceID != "" {
		t.Fatalf("late input allowed old completion: %+v %v", first, err)
	}
	if err := h.QueueInput(ctx, "c", first.RunID, "too-late", "not accepted"); err == nil {
		t.Fatal("closed intake accepted new input")
	}
	d, err = interaction.NewPersistentProviderDecider(testutil.NewMock("unused"), filepath.Join(stateRoot, "conversations"))
	if err != nil {
		t.Fatal(err)
	}
	items, err := d.History("c")
	if err != nil || len(items) != 2 || !items[1].PendingInput || len(items[1].Inputs) != 1 {
		t.Fatalf("pending input lost: %+v %v", items, err)
	}
	resumedWorker := testutil.NewMock("resumed", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-late", Name: "inspect_artifact", Arguments: `{"path":` + quoted(attachment) + `}`}}}, testutil.Turn{Text: "Rechecked existing settings."})
	h, err = host.New(host.Dependencies{Decider: d, Engine: mustEngine(t, resumedWorker), Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: candidates, Clock: clock, IDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	if resumedWorker.CallCount() != 0 {
		t.Fatal("restart ran work without user input")
	}
	resumed, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "c", RequestID: "resume", ContinueRunID: first.RunID})
	if err != nil || resumed.RunID != first.RunID || resumed.RunStatus != work.RunCompleted {
		t.Fatalf("resumed=%+v err=%v", resumed, err)
	}
	if !requestContains(resumedWorker.Requests()[0], "late-input-marker") {
		t.Fatal("resumed worker lost pending input")
	}
	if !requestContains(resumedWorker.Requests()[1], "late-attachment-marker") {
		t.Fatal("resumed worker cannot inspect pending attachment")
	}
}

func (m *workInputModel) Name() string { return m.model.Name() }
func (m *workInputModel) Stream(ctx context.Context, r provider.Request) (<-chan provider.Chunk, error) {
	m.calls++
	m.before(m.calls)
	return m.model.Stream(ctx, r)
}

func TestRunningWorkReceivesInputThroughHostWithoutAnotherLoop(t *testing.T) {
	ctx := context.Background()
	source, stateRoot := copyFixture(t), t.TempDir()
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	parent := testutil.NewMock("parent", interactionTurn(`{"disposition":"run","message":"Enable export.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`))
	d, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
	if err != nil {
		t.Fatal(err)
	}
	worker := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "obsolete", Name: "write_file", Arguments: `{"path":"config/app.json","content":"invalid"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "current", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "Export is enabled."},
	)
	var h *host.TurnHost
	model := &workInputModel{model: worker, before: func(call int) {
		if call != 1 {
			return
		}
		match, found, err := store.FindRunRequest(ctx, wg, "conversation", "initial")
		if err != nil || !found {
			t.Fatalf("active run: found=%v err=%v", found, err)
		}
		queue, ok := any(h).(interface {
			QueueInput(context.Context, string, string, string, string, ...work.InputSpec) error
		})
		if !ok {
			t.Fatal("Host has no running input path")
		}
		if err := queue.QueueInput(ctx, "other", match.Run.ID(), "wrong", "must not cross conversations"); err == nil {
			t.Fatal("cross-conversation input accepted")
		}
		for i := 0; i < 2; i++ {
			if err := queue.QueueInput(ctx, "conversation", match.Run.ID(), "guidance", "Inspect existing settings before editing. input-marker"); err != nil {
				t.Fatal(err)
			}
		}
	}}
	h, err = host.New(host.Dependencies{Decider: d, Engine: mustEngine(t, model), Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Now()}, IDs: &sequenceIDs{}})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "conversation", RequestID: "initial", UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
	if err != nil || receipt.RunStatus != work.RunCompleted {
		t.Fatalf("receipt=%+v err=%v", receipt, err)
	}
	if parent.CallCount() != 1 || worker.CallCount() != 3 || !requestContains(worker.Requests()[1], "input-marker") {
		t.Fatal("input was not handed to the same worker")
	}
	for _, message := range worker.Requests()[1].Messages {
		if message.ToolCallID == "obsolete" {
			t.Fatal("stale response was executed")
		}
	}
	items, err := h.ConversationHistory("conversation")
	if err != nil || len(items) != 2 || items[1].PendingInput {
		t.Fatalf("history=%+v err=%v", items, err)
	}
}
