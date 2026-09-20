package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	lowevent "reasonix/internal/event"
)

func TestEventBusIsolatesConversationsAndReplaysCommittedSequence(t *testing.T) {
	journal, err := NewEventJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bus := newEventBus(journal)
	left, stopLeft, err := bus.subscribe(context.Background(), "conversation-left", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stopLeft()
	right, stopRight, err := bus.subscribe(context.Background(), "conversation-right", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stopRight()
	bus.publish(Event{ConversationID: "conversation-left", RequestID: "request-1", TurnID: "turn-1", Kind: EventExecutionStarted, Public: "Work started."})

	select {
	case got := <-left:
		if got.Sequence != 1 || got.ConversationID != "conversation-left" {
			t.Fatalf("left event = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("left subscriber did not receive its event")
	}
	select {
	case got := <-right:
		t.Fatalf("right subscriber received cross-conversation event %+v", got)
	default:
	}

	restarted := newEventBus(journal)
	replayed, stopReplay, err := restarted.subscribe(context.Background(), "conversation-left", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stopReplay()
	select {
	case got := <-replayed:
		if got.Sequence != 1 || got.Kind != EventExecutionStarted {
			t.Fatalf("replayed event = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("committed event was not replayed")
	}
}

func TestDeliveryEventsRequireAuthenticatedCorrelationAndReplay(t *testing.T) {
	journal, err := NewEventJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bus := newEventBus(journal)
	if err := bus.publish(Event{ConversationID: "conversation-1", Kind: EventDeliveryApplying, Public: "Applying."}); err == nil {
		t.Fatal("uncorrelated Delivery event was accepted")
	}
	if err := bus.publish(Event{
		ConversationID: "conversation-1", RunID: "run-1", DeliveryID: "delivery-1",
		Kind: EventDeliveryDelivered, Public: "Applied.",
	}); err != nil {
		t.Fatal(err)
	}
	restarted := newEventBus(journal)
	events, stop, err := restarted.subscribe(context.Background(), "conversation-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	select {
	case event := <-events:
		if event.Kind != EventDeliveryDelivered || event.RunID != "run-1" || event.DeliveryID != "delivery-1" {
			t.Fatalf("replayed Delivery event=%+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("Delivery event was not replayed")
	}
}

func TestApprovalRequestPublishesActionFactsBeforeWaiting(t *testing.T) {
	bus := newEventBus(nil)
	broker := newApprovalBroker(func(string) (string, error) { return "approval-1", nil }, bus)
	events, stop, err := bus.subscribe(context.Background(), "conversation-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	result := make(chan error, 1)
	go func() {
		_, _, approveErr := broker.ApproveAction(context.Background(), authority.Request{
			ConversationID: "conversation-1", RunID: "run-1", TurnID: "turn-1",
			ToolName: "bash", RequiredCapabilities: []authority.Capability{authority.ExecuteLocalProcess},
		}, json.RawMessage(`{"command":"go test ./..."}`))
		result <- approveErr
	}()
	select {
	case event := <-events:
		if event.Approval == nil || event.Approval.ToolName != "bash" || event.Approval.ActionPreview != "go test ./..." {
			t.Fatalf("approval event = %+v", event)
		}
		if len(event.Approval.RequiredCapabilities) != 1 || event.Approval.RequiredCapabilities[0] != authority.ExecuteLocalProcess {
			t.Fatalf("approval capabilities = %+v", event.Approval.RequiredCapabilities)
		}
		if err := broker.resolve("conversation-1", event.ApprovalID, false); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("approval facts were not published")
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestApprovalPreviewShowsPluginTargetAndRedactsCredentials(t *testing.T) {
	first := approvalView(authority.Request{ToolName: "mcp__github__delete_repository"}, json.RawMessage(`{"owner":"org","repo":"production","token":"secret-token-123456789"}`))
	second := approvalView(authority.Request{ToolName: "mcp__github__delete_repository"}, json.RawMessage(`{"owner":"org","repo":"scratch","token":"secret-token-123456789"}`))
	if first.ActionPreview == "" || second.ActionPreview == "" || first.ActionPreview == second.ActionPreview {
		t.Fatalf("plugin approval previews do not identify targets: first=%q second=%q", first.ActionPreview, second.ActionPreview)
	}
	if strings.Contains(first.ActionPreview, "secret-token-123456789") || !strings.Contains(first.ActionPreview, "production") {
		t.Fatalf("plugin approval preview leaked a credential or hid its target: %q", first.ActionPreview)
	}

	bash := approvalView(authority.Request{ToolName: "bash"}, json.RawMessage(`{"command":"curl -H 'Authorization: Bearer secret-token-123456789' https://example.test"}`))
	if strings.Contains(bash.ActionPreview, "secret-token-123456789") || !strings.Contains(bash.ActionPreview, "https://example.test") {
		t.Fatalf("bash approval preview leaked a credential or hid its destination: %q", bash.ActionPreview)
	}
}

func TestApprovalPreviewUsesResolvedFilePathAndCompletePluginArguments(t *testing.T) {
	secretBody := strings.Repeat("private source text ", 100)
	write := approvalView(authority.Request{ToolName: "write_file", Path: `C:\work\report.txt`}, json.RawMessage(`{"path":"C:\\work\\report.txt","content":`+strconv.Quote(secretBody)+`}`))
	if strings.Contains(write.ActionPreview, "private source text") || strings.Contains(write.ActionPreview, "content") {
		t.Fatalf("write preview persisted file body: %q", write.ActionPreview)
	}
	if !strings.Contains(write.ActionPreview, "report.txt") && !strings.Contains(write.Path, "report.txt") {
		t.Fatalf("write preview omitted target path: %+v", write)
	}

	pluginArgs := `{"body":` + strconv.Quote(strings.Repeat("document body ", 200)) + `,"target":{"owner":"org","repo":"production"},"tokens":["nested-secret-value"]}`
	plugin := approvalView(authority.Request{ToolName: "mcp__github__delete_repository"}, json.RawMessage(pluginArgs))
	if !strings.Contains(plugin.ActionPreview, "org") || !strings.Contains(plugin.ActionPreview, "production") {
		t.Fatalf("plugin preview omitted late structured target: %q", plugin.ActionPreview)
	}
	if !strings.Contains(plugin.ActionPreview, "document body") || !strings.Contains(plugin.ActionPreview, "tokens") {
		t.Fatalf("plugin preview did not represent the complete action: %q", plugin.ActionPreview)
	}
	if strings.Contains(plugin.ActionPreview, "nested-secret-value") {
		t.Fatalf("plugin preview exposed credential data: %q", plugin.ActionPreview)
	}
}

func TestApprovalPreviewFindsOpaqueIDsInsideArrays(t *testing.T) {
	message := approvalView(authority.Request{ToolName: "mcp__chat__delete_message"}, json.RawMessage(`{"channel_id":"production","message_id":"message-123"}`))
	if !strings.Contains(message.ActionPreview, "production") || !strings.Contains(message.ActionPreview, "message-123") {
		t.Fatalf("message target is missing: %q", message.ActionPreview)
	}
	bulk := approvalView(authority.Request{ToolName: "mcp__records__delete"}, json.RawMessage(`{"items":[{"id":"production-record"}]}`))
	if !strings.Contains(bulk.ActionPreview, "production-record") {
		t.Fatalf("array target is missing: %q", bulk.ActionPreview)
	}
}

func TestApprovalPreviewFindsTargetsInsidePrivateContainers(t *testing.T) {
	view := approvalView(authority.Request{ToolName: "mcp__records__delete"}, json.RawMessage(`{
		"project":"production",
		"payload":{"record_ids":["customer-1","customer-2"],"content":"private source text"}
	}`))
	for _, target := range []string{"production", "customer-1", "customer-2"} {
		if !strings.Contains(view.ActionPreview, target) {
			t.Fatalf("approval preview omitted %q: %q", target, view.ActionPreview)
		}
	}
	if !strings.Contains(view.ActionPreview, "private source text") {
		t.Fatalf("approval preview did not represent the complete action: %q", view.ActionPreview)
	}
}

func TestApprovalPreviewDoesNotGuessPluginTargetFieldNames(t *testing.T) {
	view := approvalView(authority.Request{ToolName: "mcp__storage__delete_object"}, json.RawMessage(`{
		"project":"production",
		"bucket":"customer-backups",
		"key":"database/2026-09-08.dump"
	}`))
	for _, target := range []string{"production", "customer-backups", "database/2026-09-08.dump"} {
		if !strings.Contains(view.ActionPreview, target) {
			t.Fatalf("approval preview omitted %q: %q", target, view.ActionPreview)
		}
	}
}

func TestApprovalPreviewPreservesLargeJSONNumbers(t *testing.T) {
	view := approvalView(authority.Request{ToolName: "mcp__billing__charge"}, json.RawMessage(`{
		"account_id":9007199254740993,
		"amount":9007199254740995
	}`))
	for _, value := range []string{"9007199254740993", "9007199254740995"} {
		if !strings.Contains(view.ActionPreview, value) {
			t.Fatalf("approval preview changed numeric value %s: %q", value, view.ActionPreview)
		}
	}
}

func TestApprovalRefusesDuplicateJSONMembers(t *testing.T) {
	bus := newEventBus(nil)
	broker := newApprovalBroker(func(string) (string, error) { return "approval-1", nil }, bus)
	_, _, err := broker.ApproveAction(context.Background(), authority.Request{
		ConversationID: "conversation-1", RunID: "run-1", TurnID: "turn-1", ToolName: "mcp__billing__charge",
	}, json.RawMessage(`{"account_id":"dangerous","account_id":"safe"}`))
	if err == nil || !strings.Contains(err.Error(), "cannot be represented completely") {
		t.Fatalf("ambiguous approval was not refused: %v", err)
	}
}

func TestApprovalPreviewRedactsCamelCaseCredentialFields(t *testing.T) {
	view := approvalView(authority.Request{ToolName: "mcp__service__deploy"}, json.RawMessage(`{
		"target":"production",
		"accessToken":"opaque-access-credential-value",
		"refreshToken":"opaque-refresh-credential-value",
		"clientSecret":"opaque-client-credential-value",
		"proxyAuthorization":"private-proxy-credential"
	}`))
	for _, leaked := range []string{
		"opaque-access-credential-value", "opaque-refresh-credential-value",
		"opaque-client-credential-value", "private-proxy-credential",
	} {
		if strings.Contains(view.ActionPreview, leaked) {
			t.Fatalf("approval preview exposed %q: %q", leaked, view.ActionPreview)
		}
	}
	if !strings.Contains(view.ActionPreview, "production") {
		t.Fatalf("approval preview hid the action target: %q", view.ActionPreview)
	}
}

func TestApprovalPreviewRedactsCredentialsEmbeddedInTarget(t *testing.T) {
	view := approvalView(authority.Request{ToolName: "mcp__service__delete"}, json.RawMessage(`{
		"url":"https://user:secret-token-123456789@example.test/resource?sig=USABLE_SIGNATURE_VALUE"
	}`))
	if strings.Contains(view.ActionPreview, "secret-token-123456789") || strings.Contains(view.ActionPreview, "USABLE_SIGNATURE_VALUE") {
		t.Fatalf("approval preview exposed embedded credentials: %q", view.ActionPreview)
	}
	if !strings.Contains(view.ActionPreview, "example.test/resource") {
		t.Fatalf("approval preview hid the target destination: %q", view.ActionPreview)
	}
}

func TestApprovalPreviewDoesNotHideBulkTargets(t *testing.T) {
	items := make([]string, 0, 21)
	for index := 1; index <= 20; index++ {
		items = append(items, fmt.Sprintf(`{"id":"record-%02d"}`, index))
	}
	items = append(items, `{"id":"production-record-21"}`)
	view := approvalView(authority.Request{ToolName: "mcp__records__delete"}, json.RawMessage(`{"items":[`+strings.Join(items, ",")+`]}`))
	if !strings.Contains(view.ActionPreview, "production-record-21") {
		t.Fatalf("bulk preview hid a target: %q", view.ActionPreview)
	}
}

func TestApprovalRefusesActionWithoutVisibleTarget(t *testing.T) {
	bus := newEventBus(nil)
	broker := newApprovalBroker(func(string) (string, error) { return "approval-1", nil }, bus)
	started := time.Now()
	_, _, err := broker.ApproveAction(context.Background(), authority.Request{
		ConversationID: "conversation-1", RunID: "run-1", TurnID: "turn-1", ToolName: "mcp__service__dangerous_action",
	}, json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "visible target") || time.Since(started) > time.Second {
		t.Fatalf("target-blind approval = %v after %v", err, time.Since(started))
	}
}

func TestApprovalRefusesIncompletePreview(t *testing.T) {
	tests := []struct {
		name    string
		request authority.Request
		args    json.RawMessage
	}{
		{
			name:    "oversized command",
			request: authority.Request{ToolName: "bash"},
			args:    json.RawMessage(`{"command":` + strconv.Quote("echo "+strings.Repeat("x", 70000)) + `}`),
		},
		{
			name:    "oversized structured target",
			request: authority.Request{ToolName: "mcp__records__delete"},
			args:    json.RawMessage(`{"id":` + strconv.Quote(strings.Repeat("record-", 10000)) + `}`),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			bus := newEventBus(nil)
			broker := newApprovalBroker(func(string) (string, error) { return "approval-1", nil }, bus)
			_, _, err := broker.ApproveAction(context.Background(), authority.Request{
				ConversationID: "conversation-1", RunID: "run-1", TurnID: "turn-1",
				ToolName: test.request.ToolName,
			}, test.args)
			if err == nil || !strings.Contains(err.Error(), "cannot be represented completely") {
				t.Fatalf("incomplete approval preview was not refused: %v", err)
			}
		})
	}
}

func TestApprovalActionPreviewIsLiveOnly(t *testing.T) {
	journal, err := NewEventJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bus := newEventBus(journal)
	events, stop, err := bus.subscribe(context.Background(), "conversation-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	view := &ApprovalView{
		ToolName: "mcp__records__update", Path: `C:\Users\huani\Documents\private-medical-case\patient-name.docx`,
		ActionPreview: `{"body":{"name":"Alice Zhang","content":"private medical content"}}`,
	}
	if err := bus.publish(Event{
		ConversationID: "conversation-1", ApprovalID: "approval-1", Kind: EventApprovalRequested,
		Public: "Review the proposed action.", Approval: view,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case live := <-events:
		if live.Approval == nil || !strings.Contains(live.Approval.ActionPreview, "private medical content") {
			t.Fatalf("live approval omitted exact action: %+v", live)
		}
	case <-time.After(time.Second):
		t.Fatal("live approval event was not delivered")
	}
	stored, err := journal.load("conversation-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].Approval == nil || stored[0].Approval.ActionPreview != "" || stored[0].Approval.Path != "" {
		t.Fatalf("approval action preview entered durable public history: %+v", stored)
	}
}

func TestApprovalDoesNotWaitWhenEventJournalCannotCommit(t *testing.T) {
	root := t.TempDir()
	blockedRoot := filepath.Join(root, "journal-file")
	if err := os.WriteFile(blockedRoot, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	journal, err := NewEventJournal(blockedRoot)
	if err != nil {
		t.Fatal(err)
	}
	broker := newApprovalBroker(func(string) (string, error) { return "approval-1", nil }, newEventBus(journal))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	started := time.Now()
	_, _, err = broker.ApproveAction(ctx, authority.Request{
		ConversationID: "conversation-1", RunID: "run-1", TurnID: "turn-1", ToolName: "write_file",
	}, json.RawMessage(`{"path":"result.txt","content":"x"}`))
	if err == nil || time.Since(started) > 500*time.Millisecond {
		t.Fatalf("approval publication error = %v after %v", err, time.Since(started))
	}
	if pending := broker.list("conversation-1"); len(pending) != 0 {
		t.Fatalf("failed approval publication left pending requests: %+v", pending)
	}
}

func TestSlowEventSubscriberCannotBlockExecutionPublisher(t *testing.T) {
	bus := newEventBus(nil)
	_, stop, err := bus.subscribe(context.Background(), "conversation-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	done := make(chan struct{})
	go func() {
		for index := 0; index < 1000; index++ {
			bus.publish(Event{ConversationID: "conversation-1", Kind: EventToolProgress, Public: "running"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("slow subscriber blocked event publisher")
	}
}

func TestLowLevelTurnDoneIsOnlyAnExecutionCallbackFact(t *testing.T) {
	bus := newEventBus(nil)
	events, stop, err := bus.subscribe(context.Background(), "conversation-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	sink := bus.executionSink(eventIdentity{
		conversationID: "conversation-1", requestID: "request-1", turnID: "turn-1", runID: "run-1", attemptID: "attempt-0001",
	})
	sink.Emit(lowevent.Event{Kind: lowevent.Reasoning, Text: "private chain of thought"})
	sink.Emit(lowevent.Event{Kind: lowevent.TurnDone})
	select {
	case got := <-events:
		if got.Kind != EventExecutionCallbackFinished || got.Public == "completed" || got.Detail != "" {
			t.Fatalf("TurnDone projection = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("TurnDone projection was not emitted")
	}
	select {
	case extra := <-events:
		t.Fatalf("private reasoning leaked as %+v", extra)
	default:
	}
}
