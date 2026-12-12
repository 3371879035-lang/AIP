package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/product"
	"reasonix/internal/aip/work"
)

type blockingSession struct {
	conversationID string
	started        chan struct{}
	release        <-chan struct{}
	mu             sync.Mutex
	turns          []product.Turn
}

type inputSession struct {
	*blockingSession
	inputs chan []string
}

func (s *inputSession) QueueInput(_ context.Context, runID, requestID, text string, inputs ...work.InputSpec) error {
	values := []string{runID, requestID, text}
	for _, input := range inputs {
		values = append(values, input.Path, input.DisplayName)
	}
	s.inputs <- values
	return nil
}

func TestDesktopInputDoesNotWaitForActiveSubmit(t *testing.T) {
	release := make(chan struct{})
	s := &inputSession{blockingSession: &blockingSession{conversationID: "c", started: make(chan struct{}), release: release}, inputs: make(chan []string, 1)}
	app := newAppForTest(func(context.Context, SessionRequest) (sessionAPI, error) { return s, nil })
	if _, err := app.CreateSession(SessionRequest{SessionID: "s", Workspace: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := app.Submit("s", SubmitRequest{Text: "work"}); done <- err }()
	<-s.started
	queued := make(chan error, 1)
	go func() {
		queued <- app.QueueInput("s", "run", "input", "new guidance", []InputRequest{{Path: "notes.docx", DisplayName: "Notes"}})
	}()
	select {
	case err := <-queued:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		close(release)
		<-done
		t.Fatal("input waited for work to finish")
	}
	got := <-s.inputs
	if len(got) != 5 || got[0] != "run" || got[1] != "input" || got[2] != "new guidance" || got[3] != "notes.docx" || got[4] != "Notes" {
		t.Fatalf("wrong input: %v", got)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := app.QueueInput("s", "run", "late", "do not lose", nil); err == nil {
		t.Fatal("idle work accepted input")
	}
}

func (session *blockingSession) ConversationID() string { return session.conversationID }
func (session *blockingSession) Workspace() string      { return "" }
func (session *blockingSession) Submit(ctx context.Context, turn product.Turn) (host.Receipt, error) {
	session.mu.Lock()
	session.turns = append(session.turns, turn)
	session.mu.Unlock()
	close(session.started)
	select {
	case <-session.release:
	case <-ctx.Done():
		return host.Receipt{}, ctx.Err()
	}
	return host.Receipt{ConversationID: session.conversationID, RequestID: turn.RequestID, Disposition: interaction.Chat, Message: "done"}, nil
}

func TestStopBeforeRunReceiptCancelsOnlyItsSession(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	sessions := map[string]*blockingSession{}
	app := newAppForTest(func(_ context.Context, request SessionRequest) (sessionAPI, error) {
		s := &blockingSession{conversationID: request.SessionID, started: make(chan struct{}), release: release}
		sessions[request.SessionID] = s
		return s, nil
	})
	results := map[string]chan error{}
	for _, id := range []string{"a", "b"} {
		if _, err := app.CreateSession(SessionRequest{SessionID: id, Workspace: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		results[id] = result
		go func() { _, err := app.Submit(id, SubmitRequest{Text: "inspect"}); result <- err }()
		select {
		case <-sessions[id].started:
		case <-time.After(2 * time.Second):
			t.Fatal("submit did not start")
		}
	}
	if err := app.Stop("a", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-results["a"]:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stop error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("stop did not cancel pending interaction")
	}
	select {
	case err := <-results["b"]:
		t.Fatalf("other session stopped: %v", err)
	default:
	}
	if err := app.Stop("b", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-results["b"]:
	case <-time.After(time.Second):
		t.Fatal("second stop failed")
	}
}
func (session *blockingSession) Continue(context.Context, string, string) (host.Receipt, error) {
	return host.Receipt{}, nil
}
func (session *blockingSession) Verify(context.Context, string, string) (host.Receipt, error) {
	return host.Receipt{}, nil
}
func (session *blockingSession) Subscribe(context.Context, uint64) (<-chan host.Event, func(), error) {
	events := make(chan host.Event)
	close(events)
	return events, func() {}, nil
}
func (session *blockingSession) History() ([]interaction.HistoryItem, error) { return nil, nil }
func (session *blockingSession) Inspect(string) (host.Receipt, error)        { return host.Receipt{}, nil }
func (session *blockingSession) PendingApprovals() ([]host.PendingApproval, error) {
	return nil, nil
}
func (session *blockingSession) AnswerApproval(string, bool) error  { return nil }
func (session *blockingSession) Stop(context.Context, string) error { return nil }
func (session *blockingSession) Cancel(context.Context, string, string) (host.Receipt, error) {
	return host.Receipt{}, nil
}
func (session *blockingSession) ApplyDelivery(context.Context, string, string) (host.Receipt, error) {
	return host.Receipt{}, nil
}

func (session *blockingSession) ExportBackups(runID, deliveryID, parent string) (string, error) {
	return parent, nil
}

func TestIndependentDesktopSessionsSubmitConcurrently(t *testing.T) {
	release := make(chan struct{})
	sessions := []*blockingSession{
		{conversationID: "conversation-a", started: make(chan struct{}), release: release},
		{conversationID: "conversation-b", started: make(chan struct{}), release: release},
	}
	index := 0
	app := newAppForTest(func(context.Context, SessionRequest) (sessionAPI, error) {
		session := sessions[index]
		index++
		return session, nil
	})
	if _, err := app.CreateSession(SessionRequest{SessionID: "a", Workspace: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.CreateSession(SessionRequest{SessionID: "b", Workspace: t.TempDir()}); err != nil {
		t.Fatal(err)
	}

	errors := make(chan error, 2)
	go func() { _, err := app.Submit("a", SubmitRequest{RequestID: "request-a", Text: "first"}); errors <- err }()
	go func() {
		_, err := app.Submit("b", SubmitRequest{RequestID: "request-b", Text: "second"})
		errors <- err
	}()

	for _, session := range sessions {
		select {
		case <-session.started:
		case <-time.After(2 * time.Second):
			t.Fatal("desktop serialized independent AIP sessions")
		}
	}
	close(release)
	for range sessions {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}
}

func TestDesktopProjectsBuildVersion(t *testing.T) {
	previous := version
	version = "v1.0.0-test"
	t.Cleanup(func() { version = previous })
	if got := newAppForTest(nil).Version(); got != "v1.0.0-test" {
		t.Fatalf("Version() = %q", got)
	}
}

func TestSubmitPreservesExplicitInputs(t *testing.T) {
	release := make(chan struct{})
	close(release)
	session := &blockingSession{conversationID: "conversation-a", started: make(chan struct{}), release: release}
	app := newAppForTest(func(context.Context, SessionRequest) (sessionAPI, error) { return session, nil })
	if _, err := app.CreateSession(SessionRequest{SessionID: "a", Workspace: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	input := InputRequest{Path: "brief.docx", DisplayName: "brief.docx", MediaType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document"}
	if _, err := app.Submit("a", SubmitRequest{Text: "use it", Inputs: []InputRequest{input}}); err != nil {
		t.Fatal(err)
	}
	if len(session.turns) != 1 || len(session.turns[0].Inputs) != 1 {
		t.Fatalf("turns = %+v", session.turns)
	}
	want := work.InputSpec(input)
	if session.turns[0].Inputs[0] != want {
		t.Fatalf("input = %+v, want %+v", session.turns[0].Inputs[0], want)
	}
}

func TestUpdateSessionRecomposesCapabilityWithoutChangingConversation(t *testing.T) {
	first := &blockingSession{conversationID: "conversation-a", started: make(chan struct{}), release: closedChannel()}
	second := &blockingSession{conversationID: "conversation-a", started: make(chan struct{}), release: closedChannel()}
	requests := make([]SessionRequest, 0, 2)
	app := newAppForTest(func(_ context.Context, request SessionRequest) (sessionAPI, error) {
		requests = append(requests, request)
		if len(requests) == 1 {
			return first, nil
		}
		return second, nil
	})
	workspace := t.TempDir()
	if _, err := app.CreateSession(SessionRequest{SessionID: "a", Workspace: workspace, Model: "one/model", Authority: "auto"}); err != nil {
		t.Fatal(err)
	}
	view, err := app.UpdateSession("a", SessionRequest{Workspace: workspace, Model: "two/model", Authority: "protected"})
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 || requests[1].ConversationID != "conversation-a" {
		t.Fatalf("recomposition requests = %+v", requests)
	}
	if view.ConversationID != "conversation-a" || view.Model != "two/model" || view.Authority != "protected" {
		t.Fatalf("view = %+v", view)
	}
}

func closedChannel() <-chan struct{} {
	channel := make(chan struct{})
	close(channel)
	return channel
}

func TestDesktopProjectlessSessionDoesNotAdoptProcessWorkspace(t *testing.T) {
	var requests []SessionRequest
	app := newAppForTest(func(_ context.Context, request SessionRequest) (sessionAPI, error) {
		requests = append(requests, request)
		return &blockingSession{conversationID: "idea-conversation"}, nil
	})
	if _, err := app.CreateSession(SessionRequest{SessionID: "idea"}); err != nil {
		t.Fatal(err)
	}
	if requests[0].Workspace != "" {
		t.Fatalf("chat silently adopted a workspace: %q", requests[0].Workspace)
	}
	workspace := t.TempDir()
	view, err := app.UpdateSession("idea", SessionRequest{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if view.ConversationID != "idea-conversation" || requests[1].Workspace != workspace || requests[1].ConversationID != "idea-conversation" {
		t.Fatalf("choosing the first workspace lost conversation identity: %+v, %+v", view, requests)
	}
}
