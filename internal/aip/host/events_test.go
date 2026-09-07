package host

import (
	"context"
	"testing"
	"time"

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
