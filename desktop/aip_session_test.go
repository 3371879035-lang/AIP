package main

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/product"
	"reasonix/internal/aip/work"
	"reasonix/internal/event"
)

type fakeDesktopAIPProduct struct {
	conversationID string
	started        chan product.Turn
	release        chan struct{}
	mu             sync.Mutex
	stopped        []string
}

func (fake *fakeDesktopAIPProduct) ConversationID() string { return fake.conversationID }
func (fake *fakeDesktopAIPProduct) Submit(ctx context.Context, turn product.Turn) (host.Receipt, error) {
	fake.started <- turn
	select {
	case <-fake.release:
		return host.Receipt{ConversationID: fake.conversationID, RunID: "run-1", Message: "finished"}, nil
	case <-ctx.Done():
		return host.Receipt{}, ctx.Err()
	}
}
func (fake *fakeDesktopAIPProduct) Continue(context.Context, string, string) (host.Receipt, error) {
	return host.Receipt{}, nil
}
func (fake *fakeDesktopAIPProduct) Subscribe(context.Context, uint64) (<-chan host.Event, func(), error) {
	channel := make(chan host.Event)
	return channel, func() { close(channel) }, nil
}
func (fake *fakeDesktopAIPProduct) AnswerApproval(string, bool) error { return nil }
func (fake *fakeDesktopAIPProduct) Stop(_ context.Context, runID string) error {
	fake.mu.Lock()
	fake.stopped = append(fake.stopped, runID)
	fake.mu.Unlock()
	return nil
}
func (fake *fakeDesktopAIPProduct) Cancel(context.Context, string, string) (host.Receipt, error) {
	return host.Receipt{}, nil
}
func (fake *fakeDesktopAIPProduct) ApplyDelivery(context.Context, string, string) (host.Receipt, error) {
	return host.Receipt{}, nil
}

func TestDesktopAIPSessionsRunIndependentlyAndPreserveExplicitInputs(t *testing.T) {
	firstProduct := &fakeDesktopAIPProduct{conversationID: "conversation-1", started: make(chan product.Turn, 1), release: make(chan struct{})}
	secondProduct := &fakeDesktopAIPProduct{conversationID: "conversation-2", started: make(chan product.Turn, 1), release: make(chan struct{})}
	firstEvents, secondEvents := make(chan event.Event, 16), make(chan event.Event, 16)
	first := newDesktopAIPSession(firstProduct, event.FuncSink(func(item event.Event) { firstEvents <- item }))
	second := newDesktopAIPSession(secondProduct, event.FuncSink(func(item event.Event) { secondEvents <- item }))
	input := work.InputSpec{Path: "C:/input/report.docx", DisplayName: "report.docx"}
	if err := first.Submit(context.Background(), product.Turn{Text: "first", Inputs: []work.InputSpec{input}}); err != nil {
		t.Fatal(err)
	}
	if err := second.Submit(context.Background(), product.Turn{Text: "second"}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-firstProduct.started:
		if len(got.Inputs) != 1 || got.Inputs[0] != input {
			t.Fatalf("first inputs = %+v", got.Inputs)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first tab did not start")
	}
	select {
	case <-secondProduct.started:
	case <-time.After(2 * time.Second):
		t.Fatal("second tab was serialized behind first tab")
	}
	close(firstProduct.release)
	close(secondProduct.release)
	if err := first.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := second.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertTurnLifecycle(t, firstEvents)
	assertTurnLifecycle(t, secondEvents)
}

func TestDesktopProductEntrySubmitsStructuredInputsWithoutLegacyController(t *testing.T) {
	productEndpoint := &fakeDesktopAIPProduct{
		conversationID: "conversation-1", started: make(chan product.Turn, 1), release: make(chan struct{}),
	}
	session := newDesktopAIPSession(productEndpoint, event.Discard)
	root := t.TempDir()
	tab := &WorkspaceTab{
		ID: "tab-1", Scope: "project", WorkspaceRoot: root, TopicID: "topic-1",
		Ready: true, AIP: session, toolApprovalMode: "auto",
	}
	app := &App{tabs: map[string]*WorkspaceTab{tab.ID: tab}, tabOrder: []string{tab.ID}, activeTabID: tab.ID}
	if err := app.SubmitAIPTurnToTab(tab.ID, "visible", "use the document", []AIPInputRequest{{
		Path: filepath.Join(".aip", "attachments", "brief.docx"), DisplayName: "brief.docx",
	}}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-productEndpoint.started:
		if got.Text != "use the document" || len(got.Inputs) != 1 || got.Inputs[0].DisplayName != "brief.docx" {
			t.Fatalf("turn = %+v", got)
		}
		if got.Authority == nil || got.Authority.Profile != authority.Auto {
			t.Fatalf("Authority = %+v", got.Authority)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("AIP product turn did not start")
	}
	close(productEndpoint.release)
	if err := session.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func assertTurnLifecycle(t *testing.T, events <-chan event.Event) {
	t.Helper()
	var kinds []event.Kind
	deadline := time.After(2 * time.Second)
	for len(kinds) < 3 {
		select {
		case item := <-events:
			kinds = append(kinds, item.Kind)
		case <-deadline:
			t.Fatalf("events = %v", kinds)
		}
	}
	if kinds[0] != event.TurnStarted || kinds[len(kinds)-1] != event.TurnDone {
		t.Fatalf("events = %v", kinds)
	}
}
