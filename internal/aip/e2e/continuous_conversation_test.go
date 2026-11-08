package e2e_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestConversationRetainsWorkAndResumesFromUserMessageAfterRestart(t *testing.T) {
	ctx := context.Background()
	source, stateRoot, candidates := copyFixture(t), t.TempDir(), t.TempDir()
	ids := &sequenceIDs{}
	clock := &sequenceClock{next: time.Now()}
	compose := func(parent, worker provider.Provider) *host.TurnHost {
		store := state.NewStore(stateRoot)
		wg, ag, og := persistentGovernors(t, ctx, store)
		decider, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
		if err != nil {
			t.Fatal(err)
		}
		h, err := host.New(host.Dependencies{
			Decider: decider, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{},
			Harness: newAppConfigHarness(t, source), Store: store,
			WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
			CandidateRoot: candidates, Clock: clock, IDs: ids,
		})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	parent := testutil.NewMock("conversation", interactionTurn(`{"disposition":"run","message":"Enable export.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`))
	worker := testutil.NewMock("execution",
		testutil.Turn{Text: "Working note: inspected the existing export settings.", ToolCalls: []provider.ToolCall{{ID: "read-before-disconnect", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}},
		testutil.ErrorTurn(errors.New("connection lost")),
	)
	first, err := compose(parent, worker).HandleTurn(ctx, host.TurnRequest{
		ConversationID: "conversation", RequestID: "initial", UserInput: "Enable export. Keep this user wording: preserve-compatible-behavior.", Workspace: source, Authority: runScope(source),
	})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first: %+v %v", first, err)
	}
	if !requestContains(worker.Requests()[0], "preserve-compatible-behavior") {
		t.Fatal("execution received a contract summary instead of the user's conversation")
	}
	for _, other := range []struct{ conversation, workspace string }{
		{"other-conversation", source}, {"conversation", t.TempDir()},
	} {
		proposal := testutil.NewMock("untrusted-proposal", interactionTurn(`{"disposition":"continue","message":"Resume it.","run_id":`+quoted(first.RunID)+`}`))
		unused := testutil.NewMock("must-not-execute")
		_, err := compose(proposal, unused).HandleTurn(ctx, host.TurnRequest{
			ConversationID: other.conversation, RequestID: "invalid-followup", UserInput: "Continue that Run.", Workspace: other.workspace, Authority: runScope(other.workspace),
		})
		if err == nil || unused.CallCount() != 0 {
			t.Fatalf("untrusted target executed: %v", err)
		}
	}
	parent = testutil.NewMock("after-restart", interactionTurn(`{"disposition":"continue","message":"Continue the existing work with your added guidance.","run_id":`+quoted(first.RunID)+`}`))
	worker = testutil.NewMock("resumed",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-after-resume", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "Export is enabled; unrelated settings were preserved."},
	)
	restarted := compose(parent, worker)
	request := host.TurnRequest{ConversationID: "conversation", RequestID: "followup", UserInput: "Carry on with the same task; inspect before changing anything. followup-marker", Workspace: source, Authority: runScope(source)}
	resumed, err := restarted.HandleTurn(ctx, request)
	if err != nil || resumed.RunID != first.RunID || resumed.AttemptID != first.AttemptID || resumed.RunStatus != work.RunCompleted {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	for _, call := range []provider.Request{parent.Requests()[0], worker.Requests()[0]} {
		if !requestContains(call, "Working note: inspected") || !requestContains(call, "read-before-disconnect") || !requestContains(call, "followup-marker") {
			t.Fatal("follow-up lost the original working history or latest user message")
		}
	}
	before := worker.CallCount()
	repeated, err := restarted.HandleTurn(ctx, request)
	if err != nil || repeated.RunID != first.RunID || repeated.ConversationID != request.ConversationID || repeated.TurnID != resumed.TurnID || worker.CallCount() != before || parent.CallCount() != 1 {
		t.Fatalf("duplicate continued work: %+v %v", repeated, err)
	}
	if _, err := restarted.HandleTurn(ctx, host.TurnRequest{
		ConversationID: request.ConversationID, RequestID: request.RequestID, ContinueRunID: first.RunID,
	}); err == nil || worker.CallCount() != before || parent.CallCount() != 1 {
		t.Fatalf("explicit continuation reused a user-message request: %v", err)
	}
	// The same Attempt retains old observations without recording them again as
	// fresh observations from the resumed execution interval.
	store := state.NewStore(stateRoot)
	wg, _, og := persistentGovernors(t, ctx, store)
	evidence, err := store.LoadAttemptEvidence(og, wg, first.RunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	oldIDs, freshIDs := map[string]bool{}, map[string]bool{}
	for _, id := range first.EvidenceIDs {
		oldIDs[id] = true
	}
	for _, id := range resumed.EvidenceIDs {
		freshIDs[id] = true
	}
	reads := 0
	for _, item := range evidence {
		if fact, ok := item.ExecutionFact(); ok && fact.ToolResult != nil && fact.ToolResult.ToolName == "read_file" {
			reads++
			if !oldIDs[item.ID()] || freshIDs[item.ID()] {
				t.Fatal("replayed old tool output as new evidence")
			}
		}
	}
	if reads != 1 {
		t.Fatalf("lost or duplicated historical reads: %d", reads)
	}
}

func TestExplicitContinuationPreservesConversationRequestsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	source, stateRoot, candidates := copyFixture(t), t.TempDir(), t.TempDir()
	ids := &sequenceIDs{}
	clock := &sequenceClock{next: time.Now()}
	compose := func(parent, worker provider.Provider) *host.TurnHost {
		store := state.NewStore(stateRoot)
		wg, ag, og := persistentGovernors(t, ctx, store)
		decider, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
		if err != nil {
			t.Fatal(err)
		}
		h, err := host.New(host.Dependencies{
			Decider: decider, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{},
			Harness: newAppConfigHarness(t, source), Store: store,
			WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
			CandidateRoot: candidates, Clock: clock, IDs: ids,
		})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	parent := testutil.NewMock("conversation",
		interactionTurn(`{"disposition":"run","message":"Enable export.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`),
		testutil.Turn{Text: "The work is blocked; your current progress is retained."},
	)
	worker := testutil.NewMock("execution", testutil.ErrorTurn(errors.New("connection lost")))
	h := compose(parent, worker)
	first, err := h.HandleTurn(ctx, host.TurnRequest{
		ConversationID: "conversation", RequestID: "initial", UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
	})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first: %+v %v", first, err)
	}
	if _, err := h.HandleTurn(ctx, host.TurnRequest{
		ConversationID: first.ConversationID, RequestID: "chat", UserInput: "What happened?", Workspace: source, Authority: runScope(source),
	}); err != nil {
		t.Fatal(err)
	}
	parent = testutil.NewMock("explicit-continuation-must-not-call-parent")
	worker = testutil.NewMock("resumed",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "Export is enabled."},
	)
	h = compose(parent, worker)
	for _, requestID := range []string{"initial", "chat"} {
		if _, err := h.HandleTurn(ctx, host.TurnRequest{
			ConversationID: first.ConversationID, RequestID: requestID, ContinueRunID: first.RunID,
		}); err == nil || worker.CallCount() != 0 || parent.CallCount() != 0 {
			t.Fatalf("continuation reused %q: %v", requestID, err)
		}
	}
	request := host.TurnRequest{ConversationID: first.ConversationID, RequestID: "resume", ContinueRunID: first.RunID}
	resumed, err := h.HandleTurn(ctx, request)
	if err != nil || resumed.RunID != first.RunID || resumed.RunStatus != work.RunCompleted || parent.CallCount() != 0 {
		t.Fatalf("explicit resume: %+v %v", resumed, err)
	}
	chatRetained := false
	for _, message := range worker.Requests()[0].Messages {
		if message.Role == provider.RoleAssistant && message.Content == "The work is blocked; your current progress is retained." {
			chatRetained = true
		}
	}
	if !chatRetained {
		t.Fatal("resumed worker lost the ordinary conversation or received a task envelope instead")
	}
	replayed, err := compose(parent, worker).HandleTurn(ctx, request)
	if err != nil || replayed.ConversationID != request.ConversationID || replayed.TurnID != resumed.TurnID || replayed.AttemptID != resumed.AttemptID || replayed.RunStatus != work.RunCompleted || parent.CallCount() != 0 || worker.CallCount() != 2 {
		t.Fatalf("restart replay: %+v %v", replayed, err)
	}
}
