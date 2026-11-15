package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"reasonix/internal/aip/authority"
	lowevent "reasonix/internal/event"
)

// A live parent not owned by the subscription. Stopping a subscription must
// release its own waiters without requiring this parent to be cancelled.
type liveEventContext struct {
	context.Context
	done <-chan struct{}
}

func (ctx liveEventContext) Done() <-chan struct{} { return ctx.done }

func TestEventUnsubscribeReleasesWaitersWithLiveParent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := liveEventContext{Context: context.Background(), done: make(chan struct{})}
		bus := newEventBus(nil)
		for i := 0; i < 32; i++ {
			events, stop, err := bus.subscribe(ctx, "reconnect", 0)
			if err != nil {
				t.Fatal(err)
			}
			stop()
			stop()
			if _, open := <-events; open {
				t.Fatal("unsubscribed channel remains open")
			}
		}
		synctest.Wait()
		// Leaving the bubble must not leave a goroutine waiting for ctx.Done.
	})
}

func TestEventUnsubscribePreservesOtherSubscribersAndHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bus := newEventBus(nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		left, stopLeft, err := bus.subscribe(ctx, "shared", 0)
		if err != nil {
			t.Fatal(err)
		}
		right, stopRight, err := bus.subscribe(context.Background(), "shared", 0)
		if err != nil {
			t.Fatal(err)
		}
		defer stopRight()
		var concurrent sync.WaitGroup
		concurrent.Go(cancel)
		concurrent.Go(stopLeft)
		concurrent.Go(stopLeft)
		concurrent.Wait()
		synctest.Wait()
		if _, open := <-left; open {
			t.Fatal("cancelled channel remains open")
		}
		if err := bus.publish(Event{ConversationID: "shared", Kind: EventToolFinished, Public: "retained"}); err != nil {
			t.Fatal(err)
		}
		if item := <-right; item.Sequence != 1 || item.Public != "retained" {
			t.Fatalf("remaining subscriber lost event: %+v", item)
		}
		stopRight()
		if len(bus.subscribers) != 0 {
			t.Fatal("empty subscription group retained after its final subscriber left")
		}
		replay, stopReplay, err := bus.subscribe(nil, "shared", 0)
		if err != nil {
			t.Fatal(err)
		}
		defer stopReplay()
		if item := <-replay; item.Sequence != 1 || item.Public != "retained" {
			t.Fatalf("unsubscribe erased replay history: %+v", item)
		}
	})
}

func TestEventSubscriptionEndsWithContext(t *testing.T) {
	for _, alreadyCancelled := range []bool{false, true} {
		t.Run(fmt.Sprint(alreadyCancelled), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				bus := newEventBus(nil)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if alreadyCancelled {
					cancel()
				}
				events, stop, err := bus.subscribe(ctx, "cancelled", 0)
				if err != nil {
					t.Fatal(err)
				}
				defer stop()
				cancel()
				synctest.Wait()
				if _, open := <-events; open || len(bus.subscribers) != 0 {
					t.Fatal("context cancellation did not release the subscription")
				}
			})
		})
	}
}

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

func TestEventReplayCursorPreservesHistoryAndLiveSequence(t *testing.T) {
	for _, persisted := range []bool{false, true} {
		for _, after := range []uint64{0, 6, 12, 20, ^uint64(0)} {
			t.Run(fmt.Sprintf("persisted=%t/after=%d", persisted, after), func(t *testing.T) {
				var journal *EventJournal
				if persisted {
					var err error
					journal, err = NewEventJournal(t.TempDir())
					if err != nil {
						t.Fatal(err)
					}
				}
				bus := newEventBus(journal)
				for i := 0; i < 12; i++ {
					if err := bus.publish(Event{ConversationID: "cursor", Kind: EventToolFinished, Public: fmt.Sprintf("step %d", i+1)}); err != nil {
						t.Fatal(err)
					}
				}
				if persisted {
					bus = newEventBus(journal)
				}
				events, stop, err := bus.subscribe(context.Background(), "cursor", after)
				if err != nil {
					t.Fatal(err)
				}
				defer stop()
				for sequence := uint64(1); sequence <= 12; sequence++ {
					if sequence <= after {
						continue
					}
					select {
					case item := <-events:
						if item.Sequence != sequence || item.Public != fmt.Sprintf("step %d", sequence) {
							t.Fatalf("replay = %+v, want sequence %d", item, sequence)
						}
					default:
						t.Fatalf("missing replay %d", sequence)
					}
				}
				if len(events) != 0 {
					t.Fatal("cursor replay included extra events")
				}
				if err := bus.publish(Event{ConversationID: "cursor", Kind: EventToolFinished, Public: "live"}); err != nil {
					t.Fatal(err)
				}
				select {
				case item := <-events:
					if item.Sequence != 13 || item.Public != "live" {
						t.Fatalf("live sequence changed after replay: %+v", item)
					}
				default:
					t.Fatal("missing live event")
				}
				history, latest, err := bus.history("cursor", 0)
				if err != nil || latest != 13 || len(history) != 13 || history[0].Sequence != 1 {
					t.Fatalf("replay changed retained history: %v, %v", history, err)
				}
			})
		}
	}
}

func TestEventReplayValidatesHistoryBeforeCursor(t *testing.T) {
	for _, invalid := range []string{"corrupt", "missing"} {
		t.Run(invalid, func(t *testing.T) {
			journal, err := NewEventJournal(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			bus := newEventBus(journal)
			for i := 0; i < 3; i++ {
				if err := bus.publish(Event{ConversationID: "cursor", Kind: EventToolFinished, Public: "step"}); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(journal.conversationDirectory("cursor"), "00000000000000000001.json")
			if invalid == "corrupt" {
				err = os.WriteFile(path, []byte(`{}`), 0o600)
			} else {
				err = os.Remove(path)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, stop, err := newEventBus(journal).subscribe(context.Background(), "cursor", 2)
			if stop != nil {
				stop()
			}
			if err == nil {
				t.Fatal("cursor hid invalid earlier history")
			}
			if err := newEventBus(journal).publish(Event{ConversationID: "cursor", Kind: EventToolFinished, Public: "new"}); err == nil {
				t.Fatal("sequence recovery hid invalid earlier history")
			}
		})
	}
}

func BenchmarkEventReplayWindow(b *testing.B) {
	journal, err := NewEventJournal(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	bus := newEventBus(journal)
	const total = 256
	for i := 0; i < total; i++ {
		if err := bus.publish(Event{ConversationID: "history", Kind: EventToolFinished, Public: "step finished"}); err != nil {
			b.Fatal(err)
		}
	}
	for _, after := range []uint64{0, total - 1, total} {
		b.Run(fmt.Sprintf("after=%d", after), func(b *testing.B) {
			restarted := newEventBus(journal)
			b.ReportAllocs()
			for b.Loop() {
				events, stop, err := restarted.subscribe(context.Background(), "history", after)
				if err != nil {
					b.Fatal(err)
				}
				if len(events) != total-int(after) {
					b.Fatalf("replayed %d events after %d", len(events), after)
				}
				stop()
			}
		})
	}
}

func TestEventPublishRestoresSequenceWithoutReplay(t *testing.T) {
	journal, err := NewEventJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for sequence := uint64(1); sequence <= 3; sequence++ {
		if err := journal.append(Event{ConversationID: "restart", Sequence: sequence, Kind: EventToolFinished, Public: "saved"}); err != nil {
			t.Fatal(err)
		}
	}
	bus := newEventBus(journal)
	for i := 0; i < 2; i++ {
		if err := bus.publish(Event{ConversationID: "restart", Kind: EventToolFinished, Public: "new"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, after := range []uint64{0, 3, 5, ^uint64(0)} {
		items, latest, err := journal.load("restart", after)
		want := 0
		if after < 5 {
			want = 5 - int(after)
		}
		if err != nil || latest != 5 || len(items) != want || cap(items) != want {
			t.Fatalf("after %d: len=%d cap=%d latest=%d err=%v", after, len(items), cap(items), latest, err)
		}
		for i, item := range items {
			sequence := after + uint64(i) + 1
			public := "saved"
			if sequence > 3 {
				public = "new"
			}
			if item.Sequence != sequence || item.Public != public {
				t.Fatalf("recovered history changed: %+v", item)
			}
		}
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
		_, _, approveErr := broker.bind(eventIdentity{conversationID: "conversation-1", turnID: "turn-1"}).ApproveAction(context.Background(), authority.Request{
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

func TestBoundApprovalSerializesOneExecutionWithoutBlockingAnother(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bus := newEventBus(nil)
	var idMu sync.Mutex
	var next int
	broker := newApprovalBroker(func(string) (string, error) {
		idMu.Lock()
		defer idMu.Unlock()
		next++
		return fmt.Sprintf("approval-%d", next), nil
	}, bus)
	first := broker.bind(eventIdentity{conversationID: "conversation-1", turnID: "turn-1"})
	other := broker.bind(eventIdentity{conversationID: "conversation-2", turnID: "turn-2"})
	start := func(approver authority.ActionApprover, runID, path string, wantAllow bool) <-chan error {
		done := make(chan error, 1)
		go func() {
			allow, reason, err := approver.ApproveAction(ctx, authority.Request{
				RunID: runID, ToolName: "write_file", Path: path,
				ConversationID: "worker-cannot-rebind", TurnID: "worker-cannot-rebind",
			}, json.RawMessage(`{}`))
			if err == nil && (allow != wantAllow || !allow && reason == "") {
				err = fmt.Errorf("approval result = %v, %q; want allow=%v", allow, reason, wantAllow)
			}
			done <- err
		}()
		return done
	}
	waitPending := func(conversationID, path, turnID string) PendingApproval {
		t.Helper()
		for {
			pending := broker.list(conversationID)
			if len(pending) > 0 {
				if len(pending) != 1 || pending[0].Action.Path != path || pending[0].TurnID != turnID {
					t.Fatalf("pending approval = %+v", pending)
				}
				return pending[0]
			}
			select {
			case <-ctx.Done():
				t.Fatal("approval did not become pending")
			case <-time.After(time.Millisecond):
			}
		}
	}
	waitResult := func(done <-chan error) {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("approval did not return")
		}
	}
	firstDone := start(first, "run-1", "first.txt", false)
	firstPending := waitPending("conversation-1", "first.txt", "turn-1")
	secondDone := start(first, "run-1", "second.txt", true)
	otherDone := start(other, "run-2", "other.txt", true)
	otherPending := waitPending("conversation-2", "other.txt", "turn-2")
	if err := broker.resolve("conversation-2", firstPending.ApprovalID, true); err == nil {
		t.Fatal("another conversation approved the first action")
	}
	if err := broker.resolve("conversation-2", otherPending.ApprovalID, true); err != nil {
		t.Fatal(err)
	}
	waitResult(otherDone)
	// Concurrent calls on one execution must still present only one question.
	until := time.Now().Add(50 * time.Millisecond)
	for time.Now().Before(until) {
		pending := broker.list("conversation-1")
		if len(pending) != 1 || pending[0].ApprovalID != firstPending.ApprovalID {
			t.Fatalf("a second action bypassed the pending question: %+v", pending)
		}
		time.Sleep(time.Millisecond)
	}
	if err := broker.resolve("conversation-1", firstPending.ApprovalID, false); err != nil {
		t.Fatal(err)
	}
	waitResult(firstDone)
	secondPending := waitPending("conversation-1", "second.txt", "turn-1")
	if err := broker.resolve("conversation-1", firstPending.ApprovalID, true); err == nil {
		t.Fatal("a consumed approval was reused")
	}
	if err := broker.resolve("conversation-1", secondPending.ApprovalID, true); err != nil {
		t.Fatal(err)
	}
	waitResult(secondDone)
	if len(broker.list("conversation-1")) != 0 || len(broker.list("conversation-2")) != 0 {
		t.Fatal("resolved approvals remained pending")
	}
}

func requireApprovalView(t *testing.T, request authority.Request, args json.RawMessage) ApprovalView {
	t.Helper()
	view, complete := buildApprovalView(request, args)
	if !complete {
		t.Fatal("approval action could not be represented completely")
	}
	return view
}

func TestApprovalPreviewShowsPluginTargetAndRedactsCredentials(t *testing.T) {
	first := requireApprovalView(t, authority.Request{ToolName: "mcp__github__delete_repository"}, json.RawMessage(`{"owner":"org","repo":"production","token":"secret-token-123456789"}`))
	second := requireApprovalView(t, authority.Request{ToolName: "mcp__github__delete_repository"}, json.RawMessage(`{"owner":"org","repo":"scratch","token":"secret-token-123456789"}`))
	if first.ActionPreview == "" || second.ActionPreview == "" || first.ActionPreview == second.ActionPreview {
		t.Fatalf("plugin approval previews do not identify targets: first=%q second=%q", first.ActionPreview, second.ActionPreview)
	}
	if strings.Contains(first.ActionPreview, "secret-token-123456789") || !strings.Contains(first.ActionPreview, "production") {
		t.Fatalf("plugin approval preview leaked a credential or hid its target: %q", first.ActionPreview)
	}

	bash := requireApprovalView(t, authority.Request{ToolName: "bash"}, json.RawMessage(`{"command":"curl -H 'Authorization: Bearer secret-token-123456789' https://example.test"}`))
	if strings.Contains(bash.ActionPreview, "secret-token-123456789") || !strings.Contains(bash.ActionPreview, "https://example.test") {
		t.Fatalf("bash approval preview leaked a credential or hid its destination: %q", bash.ActionPreview)
	}
}

func TestApprovalPreviewKeepsExecutionArgumentsAndJSONShape(t *testing.T) {
	args := json.RawMessage(`{"items":[{"id":9007199254740993,"refreshToken":"private-value","nested":[{"password":"private-password","enabled":true},null,[]]}],"empty":{},"tokens":["private-token"],"ratio":1.2300}`)
	original := string(args)
	request := authority.Request{ToolName: "mcp__records__update"}
	first := requireApprovalView(t, request, args)
	second := requireApprovalView(t, request, args)
	if string(args) != original || first.ActionPreview != second.ActionPreview {
		t.Fatal("preview changed execution arguments or a subsequent preview")
	}
	want := `{"items":[{"id":9007199254740993,"refreshToken":"[redacted]","nested":[{"password":"[redacted]","enabled":true},null,[]]}],"empty":{},"tokens":"[redacted]","ratio":1.2300}`
	decode := func(text string) any {
		t.Helper()
		decoder := json.NewDecoder(strings.NewReader(text))
		decoder.UseNumber()
		var result any
		if err := decoder.Decode(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if !reflect.DeepEqual(decode(first.ActionPreview), decode(want)) {
		t.Fatalf("preview changed targets, numeric precision, JSON shape, or redaction: %s", first.ActionPreview)
	}
}

func BenchmarkApprovalStructuredPreview(b *testing.B) {
	item := `{"id":9007199254740993,"target":{"path":"report.txt","enabled":true},"credentials":{"refreshToken":"private-value"},"options":[1,null,{}]}`
	args := json.RawMessage(`{"items":[` + strings.TrimSuffix(strings.Repeat(item+",", 100), ",") + `]}`)
	request := authority.Request{ToolName: "mcp__records__update"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		view, complete := buildApprovalView(request, args)
		if !complete || view.ActionPreview == "" {
			b.Fatal("approval preview unavailable")
		}
	}
}

func TestApprovalPreviewUsesResolvedFilePathAndCompletePluginArguments(t *testing.T) {
	secretBody := strings.Repeat("private source text ", 100)
	write := requireApprovalView(t, authority.Request{ToolName: "write_file", Path: `C:\work\report.txt`}, json.RawMessage(`{"path":"C:\\work\\report.txt","content":`+strconv.Quote(secretBody)+`}`))
	if strings.Contains(write.ActionPreview, "private source text") || strings.Contains(write.ActionPreview, "content") {
		t.Fatalf("write preview persisted file body: %q", write.ActionPreview)
	}
	if !strings.Contains(write.ActionPreview, "report.txt") && !strings.Contains(write.Path, "report.txt") {
		t.Fatalf("write preview omitted target path: %+v", write)
	}

	pluginArgs := `{"body":` + strconv.Quote(strings.Repeat("document body ", 200)) + `,"target":{"owner":"org","repo":"production"},"tokens":["nested-secret-value"]}`
	plugin := requireApprovalView(t, authority.Request{ToolName: "mcp__github__delete_repository"}, json.RawMessage(pluginArgs))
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
	message := requireApprovalView(t, authority.Request{ToolName: "mcp__chat__delete_message"}, json.RawMessage(`{"channel_id":"production","message_id":"message-123"}`))
	if !strings.Contains(message.ActionPreview, "production") || !strings.Contains(message.ActionPreview, "message-123") {
		t.Fatalf("message target is missing: %q", message.ActionPreview)
	}
	bulk := requireApprovalView(t, authority.Request{ToolName: "mcp__records__delete"}, json.RawMessage(`{"items":[{"id":"production-record"}]}`))
	if !strings.Contains(bulk.ActionPreview, "production-record") {
		t.Fatalf("array target is missing: %q", bulk.ActionPreview)
	}
}

func TestApprovalPreviewFindsTargetsInsidePrivateContainers(t *testing.T) {
	view := requireApprovalView(t, authority.Request{ToolName: "mcp__records__delete"}, json.RawMessage(`{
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
	view := requireApprovalView(t, authority.Request{ToolName: "mcp__storage__delete_object"}, json.RawMessage(`{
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
	view := requireApprovalView(t, authority.Request{ToolName: "mcp__billing__charge"}, json.RawMessage(`{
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
	_, _, err := broker.bind(eventIdentity{conversationID: "conversation-1", turnID: "turn-1"}).ApproveAction(context.Background(), authority.Request{
		ConversationID: "conversation-1", RunID: "run-1", TurnID: "turn-1", ToolName: "mcp__billing__charge",
	}, json.RawMessage(`{"account_id":"dangerous","account_id":"safe"}`))
	if err == nil || !strings.Contains(err.Error(), "cannot be represented completely") {
		t.Fatalf("ambiguous approval was not refused: %v", err)
	}
}

func TestApprovalPreviewRedactsCamelCaseCredentialFields(t *testing.T) {
	view := requireApprovalView(t, authority.Request{ToolName: "mcp__service__deploy"}, json.RawMessage(`{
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
	view := requireApprovalView(t, authority.Request{ToolName: "mcp__service__delete"}, json.RawMessage(`{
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
	view := requireApprovalView(t, authority.Request{ToolName: "mcp__records__delete"}, json.RawMessage(`{"items":[`+strings.Join(items, ",")+`]}`))
	if !strings.Contains(view.ActionPreview, "production-record-21") {
		t.Fatalf("bulk preview hid a target: %q", view.ActionPreview)
	}
}

func TestApprovalRefusesActionWithoutVisibleTarget(t *testing.T) {
	bus := newEventBus(nil)
	broker := newApprovalBroker(func(string) (string, error) { return "approval-1", nil }, bus)
	started := time.Now()
	_, _, err := broker.bind(eventIdentity{conversationID: "conversation-1", turnID: "turn-1"}).ApproveAction(context.Background(), authority.Request{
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
			_, _, err := broker.bind(eventIdentity{conversationID: "conversation-1", turnID: "turn-1"}).ApproveAction(context.Background(), authority.Request{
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
	stored, _, err := journal.load("conversation-1", 0)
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
	_, _, err = broker.bind(eventIdentity{conversationID: "conversation-1", turnID: "turn-1"}).ApproveAction(ctx, authority.Request{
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

func TestPublicWorkReportPreservesExplanationButNotCredentialsOrReasoning(t *testing.T) {
	identity := eventIdentity{conversationID: "conversation-1"}
	const secret = "sk-test-abcdefghijklmnopqrstuvwxyz"
	item, ok := projectExecutionEvent(identity, lowevent.Event{Kind: lowevent.Message,
		Text: "Updated export settings. " + secret, Reasoning: "private reasoning"})
	if !ok || item.Kind != EventWorkerReported || !strings.Contains(item.Public, "Updated export settings.") {
		t.Fatalf("work explanation replaced by boilerplate: %+v", item)
	}
	if !strings.Contains(item.Public, "not verification") || strings.Contains(item.Public, secret) || strings.Contains(item.Public, "private reasoning") {
		t.Fatalf("unqualified or unsafe public report: %+v", item)
	}
}
