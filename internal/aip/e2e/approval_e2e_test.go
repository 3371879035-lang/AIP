package e2e_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
)

func askRunScope(workspace string) authority.Selection {
	scope := rawRunScope(workspace)
	policy := permission.New("ask", nil, nil, nil)
	scope.ToolPolicy = &policy
	return customSelection(scope)
}

func waitForApprovalEvent(t *testing.T, events <-chan host.Event, kind host.EventKind) host.Event {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case item, ok := <-events:
			if !ok {
				t.Fatalf("event stream closed while waiting for %s", kind)
			}
			if item.Kind == kind {
				return item
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", kind)
		}
	}
}

func TestApprovalAllowResumesTheSameToolCall(t *testing.T) {
	source := copyFixture(t)
	model := testutil.NewMock("approval-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-config", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`,
		}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	turnHost, _ := newParallelRunHost(t, model, newDetectingResources(), source)
	conversationID := "conversation-approval"
	events, unsubscribe, err := turnHost.SubscribeEvents(context.Background(), conversationID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	type result struct {
		receipt host.Receipt
		err     error
	}
	finished := make(chan result, 1)
	go func() {
		receipt, runErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{
			ConversationID: conversationID, UserInput: "prepare export", Workspace: source, Authority: askRunScope(source),
		})
		finished <- result{receipt: receipt, err: runErr}
	}()
	request := waitForApprovalEvent(t, events, host.EventApprovalRequested)
	if request.ApprovalID == "" || request.RunID == "" {
		t.Fatalf("approval event lost correlation: %+v", request)
	}
	if calls := len(model.Requests()); calls != 1 {
		t.Fatalf("provider calls while approval is pending = %d, want 1", calls)
	}
	if err := turnHost.AnswerApproval("another-conversation", request.ApprovalID, true); err == nil {
		t.Fatal("cross-conversation approval was accepted")
	}
	if err := turnHost.AnswerApproval(conversationID, request.ApprovalID, true); err != nil {
		t.Fatalf("AnswerApproval: %v", err)
	}
	resultValue := <-finished
	if resultValue.err != nil || resultValue.receipt.RunStatus != work.RunCompleted || resultValue.receipt.Verification != outcome.Verified {
		t.Fatalf("approved Run = %+v, %v", resultValue.receipt, resultValue.err)
	}
	if err := turnHost.AnswerApproval(conversationID, request.ApprovalID, true); err == nil {
		t.Fatal("stale approval reply was accepted")
	}
}

func TestApprovalDenialReturnsAToolDenialWithoutWideningAuthority(t *testing.T) {
	source := copyFixture(t)
	model := testutil.NewMock("approval-denied-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-config", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`,
		}}},
		testutil.Turn{Text: "the write was declined"},
	)
	turnHost, _ := newParallelRunHost(t, model, newDetectingResources(), source)
	conversationID := "conversation-deny"
	events, unsubscribe, err := turnHost.SubscribeEvents(context.Background(), conversationID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	finished := make(chan host.Receipt, 1)
	errorsOut := make(chan error, 1)
	go func() {
		receipt, runErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{
			ConversationID: conversationID, UserInput: "prepare export", Workspace: source, Authority: askRunScope(source),
		})
		finished <- receipt
		errorsOut <- runErr
	}()
	request := waitForApprovalEvent(t, events, host.EventApprovalRequested)
	if err := turnHost.AnswerApproval(conversationID, request.ApprovalID, false); err != nil {
		t.Fatal(err)
	}
	receipt := <-finished
	if err := <-errorsOut; err != nil {
		t.Fatal(err)
	}
	if receipt.RunStatus != work.RunBlocked {
		t.Fatalf("declined Run = %+v", receipt)
	}
	if len(model.Requests()) != 2 {
		t.Fatalf("provider calls = %d, want tool call and denial response", len(model.Requests()))
	}
}

func TestStoppingExecutionCancelsPendingApproval(t *testing.T) {
	source := copyFixture(t)
	model := testutil.NewMock("approval-cancel-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-config-first", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`,
		}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-config-recreated", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`,
		}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	turnHost, _ := newParallelRunHost(t, model, newDetectingResources(), source)
	conversationID := "conversation-cancel-approval"
	events, unsubscribe, err := turnHost.SubscribeEvents(context.Background(), conversationID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	finished := make(chan error, 1)
	go func() {
		_, runErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{
			ConversationID: conversationID, UserInput: "prepare export", Workspace: source, Authority: askRunScope(source),
		})
		finished <- runErr
	}()
	request := waitForApprovalEvent(t, events, host.EventApprovalRequested)
	if err := turnHost.StopExecution(context.Background(), conversationID, request.RunID); err != nil {
		t.Fatal(err)
	}
	if err := <-finished; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped approval Run: %v", err)
	}
	cancelled := waitForApprovalEvent(t, events, host.EventApprovalCancelled)
	if cancelled.ApprovalID != request.ApprovalID {
		t.Fatalf("cancelled approval = %+v, want %q", cancelled, request.ApprovalID)
	}
	if err := turnHost.AnswerApproval(conversationID, request.ApprovalID, true); err == nil {
		t.Fatal("cancelled approval reply was accepted")
	}
	continued := make(chan host.Receipt, 1)
	continueErrors := make(chan error, 1)
	go func() {
		receipt, runErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: conversationID, ContinueRunID: request.RunID})
		continued <- receipt
		continueErrors <- runErr
	}()
	recreated := waitForApprovalEvent(t, events, host.EventApprovalRequested)
	if recreated.ApprovalID == request.ApprovalID {
		t.Fatalf("continuation restored stale approval %q", recreated.ApprovalID)
	}
	if err := turnHost.AnswerApproval(conversationID, recreated.ApprovalID, true); err != nil {
		t.Fatal(err)
	}
	receipt := <-continued
	if err := <-continueErrors; err != nil {
		t.Fatal(err)
	}
	if receipt.RunID != request.RunID || receipt.RunStatus != work.RunCompleted || receipt.Verification != outcome.Verified {
		t.Fatalf("continued approval Run = %+v", receipt)
	}
}

func TestOneActionApprovalDoesNotAuthorizeTheNextAction(t *testing.T) {
	source := copyFixture(t)
	model := testutil.NewMock("approval-one-shot-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{
			{ID: "write-config", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`},
			{ID: "write-note", Name: "write_file", Arguments: `{"path":"output/note.txt","content":"prepared"}`},
		}},
		testutil.Turn{Text: "candidate prepared"},
	)
	turnHost, _ := newParallelRunHost(t, model, newDetectingResources(), source)
	conversationID := "conversation-one-shot"
	events, unsubscribe, err := turnHost.SubscribeEvents(context.Background(), conversationID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	type result struct {
		receipt host.Receipt
		err     error
	}
	finished := make(chan result, 1)
	go func() {
		receipt, runErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{
			ConversationID: conversationID, UserInput: "prepare export", Workspace: source, Authority: askRunScope(source),
		})
		finished <- result{receipt: receipt, err: runErr}
	}()
	firstApproval := waitForApprovalEvent(t, events, host.EventApprovalRequested)
	if err := turnHost.AnswerApproval(conversationID, firstApproval.ApprovalID, true); err != nil {
		t.Fatal(err)
	}
	secondApproval := waitForApprovalEvent(t, events, host.EventApprovalRequested)
	if secondApproval.ApprovalID == firstApproval.ApprovalID {
		t.Fatalf("resumed Attempt reused approval %q", secondApproval.ApprovalID)
	}
	if err := turnHost.AnswerApproval(conversationID, secondApproval.ApprovalID, true); err != nil {
		t.Fatal(err)
	}
	resultValue := <-finished
	if resultValue.err != nil || resultValue.receipt.RunStatus != work.RunCompleted || resultValue.receipt.Verification != outcome.Verified {
		t.Fatalf("approved actions Run = %+v, %v", resultValue.receipt, resultValue.err)
	}
}
