package interaction

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestCommittedRequestChecksMeaningWithoutChangingHistory(t *testing.T) {
	request := Request{
		ConversationID: "conversation", RequestID: "request", TurnID: "turn", UserInput: "make a report",
		Workspace: "workspace", AuthorityFingerprint: "authority", InReplyToTurnID: "previous",
		ConfirmUnderstandingID: "understanding", Inputs: []work.InputArtifact{{ID: "input", Path: "report.txt", SHA256: "original"}},
	}
	state := newConversationState(request.ConversationID)
	if err := state.commit(request, "model input", Result{Disposition: Chat, Message: "saved response"}); err != nil {
		t.Fatal(err)
	}
	before, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Request){
		"unchanged":         func(*Request) {},
		"generated context": func(r *Request) { r.TurnID, r.WorkContext = "retry", "fresh facts" },
		"text":              func(r *Request) { r.UserInput = "different goal" },
		"workspace":         func(r *Request) { r.Workspace = "other workspace" },
		"authority":         func(r *Request) { r.AuthorityFingerprint = "broader authority" },
		"reply":             func(r *Request) { r.InReplyToTurnID = "other turn" },
		"confirmation":      func(r *Request) { r.ConfirmUnderstandingID = "other understanding" },
		"attachment":        func(r *Request) { r.Inputs[0].SHA256 = "changed" },
	} {
		t.Run(name, func(t *testing.T) {
			var restored conversationState
			if err := json.Unmarshal(before, &restored); err != nil {
				t.Fatal(err)
			}
			retry := request
			retry.Inputs = append([]work.InputArtifact(nil), request.Inputs...)
			mutate(&retry)
			result, found, err := restored.committed(retry)
			if name == "unchanged" || name == "generated context" {
				if err != nil || !found || result.TurnID != "turn" || result.Message != "saved response" {
					t.Fatalf("replay = %+v, %v, %v", result, found, err)
				}
			} else if found || !errors.Is(err, ErrInteractionSemantics) {
				t.Fatalf("changed meaning accepted: found=%v, err=%v", found, err)
			}
			if err := restored.commit(retry, "replacement", Result{Disposition: Chat, Message: "must not replace"}); !errors.Is(err, ErrInteractionSemantics) {
				t.Fatalf("duplicate commit = %v", err)
			}
			after, err := json.Marshal(restored)
			if err != nil || string(after) != string(before) {
				t.Fatalf("rejected request changed history: %s, %v", after, err)
			}
		})
	}
	request.RequestID = "next request"
	if _, found, err := state.committed(request); err != nil || found {
		t.Fatalf("new request matched old history: %v, %v", found, err)
	}
	if err := state.commit(request, "new input", Result{Disposition: Chat, Message: "next response"}); err != nil || len(state.Turns) != 2 {
		t.Fatalf("new request was not committed: %v", err)
	}
	result, found, err := state.committed(request)
	if err != nil || !found || result.Message != "next response" {
		t.Fatalf("later request replay = %+v, %v, %v", result, found, err)
	}
	request.UserInput = "replace the later request"
	if _, found, err := state.committed(request); found || !errors.Is(err, ErrInteractionSemantics) {
		t.Fatalf("later request conflict = %v, %v", found, err)
	}
}

func BenchmarkConversationCommit(b *testing.B) {
	request := Request{ConversationID: "conversation", RequestID: "request", TurnID: "turn", UserInput: strings.Repeat("input ", 10000)}
	result := Result{Disposition: Chat, Message: "response"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		state := newConversationState(request.ConversationID)
		if err := state.commit(request, request.UserInput, result); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCommittedUnderstandingDoesNotShareDraftSlices(t *testing.T) {
	state := newConversationState("conversation")
	request := Request{ConversationID: "conversation", RequestID: "request", TurnID: "turn", UserInput: "clarify"}
	draft := &work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"report exists"},
		Constraints: []string{"stay offline"}, NonGoals: []string{"no deployment"},
		UnresolvedDecisions: []string{"choose a title"},
	}
	want, err := json.Marshal(draft)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.commit(request, "clarify", Result{Disposition: Clarify, Contract: draft, UnderstandingID: "understanding"}); err != nil {
		t.Fatal(err)
	}
	replayed, found, err := state.committed(request)
	if err != nil || !found {
		t.Fatalf("replay: found=%v, %v", found, err)
	}
	for _, snapshot := range []*work.ContractDraft{draft, replayed.Contract} {
		for _, values := range [][]string{snapshot.ObservableResults, snapshot.Constraints, snapshot.NonGoals, snapshot.UnresolvedDecisions} {
			values[0] = "caller changed this"
		}
	}
	replayed, found, err = state.committed(request)
	if err != nil || !found {
		t.Fatalf("replay after caller mutation: found=%v, %v", found, err)
	}
	got, err := json.Marshal(replayed.Contract)
	if err != nil || string(got) != string(want) {
		t.Fatalf("committed understanding changed: %s, %v", got, err)
	}
}

func TestConversationRebuildPersistsCommittedState(t *testing.T) {
	for _, missing := range []string{"truncated-transcript", "metadata"} {
		t.Run(missing, func(t *testing.T) {
			store, err := newConversationStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			state := newConversationState("conversation")
			request := Request{ConversationID: "conversation", RequestID: "request", TurnID: "turn", UserInput: "read my input"}
			if err := state.commit(request, "read my input with attachment context", Result{Disposition: Chat, Message: "observed"}); err != nil {
				t.Fatal(err)
			}
			session := agent.NewSession(initialSystemPrompt)
			session.Add(provider.Message{Role: provider.RoleUser, Content: request.UserInput})
			session.Add(provider.Message{Role: provider.RoleAssistant, Content: "observed"})
			if err := store.save(session, state); err != nil {
				t.Fatal(err)
			}
			sessionPath, metadataPath := store.paths(state.ConversationID)
			if missing == "metadata" {
				if err := os.Remove(metadataPath); err != nil {
					t.Fatal(err)
				}
			} else {
				session.Rewrite(session.Snapshot()[:1])
				if err := session.SaveSnapshot(sessionPath); err != nil {
					t.Fatal(err)
				}
			}
			rebuilt, restored, err := store.load(state.ConversationID)
			if err != nil {
				t.Fatal(err)
			}
			if missing == "truncated-transcript" {
				if !reflect.DeepEqual(restored.Turns, state.Turns) || rebuilt.Len() != 3 || rebuilt.Snapshot()[1].Content != state.Turns[0].ModelInput {
					t.Fatalf("committed input lost: %+v, %+v", restored, rebuilt.Snapshot())
				}
			} else if len(restored.Turns) != 0 || rebuilt.Len() != 1 {
				t.Fatalf("uncommitted transcript resurrected: %+v", restored)
			}
			reloaded, persisted, err := store.load(state.ConversationID)
			if err != nil || !reflect.DeepEqual(persisted, restored) || !reflect.DeepEqual(reloaded.Snapshot(), rebuilt.Snapshot()) {
				t.Fatalf("rebuilt state did not survive reload: %+v, %v", persisted, err)
			}
			if persisted.MessageCount != reloaded.Len() {
				t.Fatal("metadata and transcript disagree after rebuild")
			}
		})
	}
}

func TestCommittedStateOwnsPendingUnderstanding(t *testing.T) {
	runtime := &conversationRuntime{state: newConversationState("conversation")}
	request := Request{ConversationID: "conversation", RequestID: "first", TurnID: "turn-1", UserInput: "clarify"}
	result := Result{Disposition: Clarify, UnderstandingID: "understanding-1", Contract: &work.ContractDraft{Goal: "task"}}
	if err := runtime.state.commit(request, "clarify", result); err != nil {
		t.Fatal(err)
	}
	response := Request{ConversationID: "conversation", RequestID: "second", TurnID: "turn-2", InReplyToTurnID: "turn-1", ConfirmUnderstandingID: "understanding-1"}
	if err := validateCorrelation(runtime, response); err != nil {
		t.Fatalf("committed understanding needs a second state copy: %v", err)
	}
	if err := runtime.state.commit(response, "confirmed", Result{Disposition: Run}); err != nil {
		t.Fatal(err)
	}
	if err := validateCorrelation(runtime, response); err == nil {
		t.Fatal("consumed understanding can still authorize a response")
	}
}
