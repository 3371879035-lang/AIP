package interaction

import (
	"testing"

	"reasonix/internal/aip/work"
)

func TestCommittedStateOwnsPendingUnderstanding(t *testing.T) {
	runtime := &conversationRuntime{state: newConversationState("conversation")}
	request := Request{ConversationID: "conversation", RequestID: "first", TurnID: "turn-1", UserInput: "clarify"}
	result := Result{Disposition: Clarify, UnderstandingID: "understanding-1", Contract: &work.ContractDraft{Goal: "task"}}
	if err := runtime.state.commit(request, "clarify", result, nil); err != nil {
		t.Fatal(err)
	}
	response := Request{ConversationID: "conversation", RequestID: "second", TurnID: "turn-2", InReplyToTurnID: "turn-1", ConfirmUnderstandingID: "understanding-1"}
	if err := validateCorrelation(runtime, response); err != nil {
		t.Fatalf("committed understanding needs a second state copy: %v", err)
	}
	if err := runtime.state.commit(response, "confirmed", Result{Disposition: Run}, nil); err != nil {
		t.Fatal(err)
	}
	if err := validateCorrelation(runtime, response); err == nil {
		t.Fatal("consumed understanding can still authorize a response")
	}
}
