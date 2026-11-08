package interaction

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/provider"
)

func TestTurnCommitPreservesInputAndPriorSnapshots(t *testing.T) {
	for _, response := range []struct {
		name string
		turn testutil.Turn
	}{
		{"chat", testutil.Turn{Text: "Here is the answer."}},
		{"clarify", submitTurn(`{"disposition":"clarify","message":"A separate report?","task_contract":{"goal":"Create a separate report","observable_results":["A report exists"]}}`)},
		{"run", submitTurn(`{"disposition":"run","message":"Create the report.","task_contract":{"goal":"Create a separate report","observable_results":["A report exists"]}}`)},
	} {
		t.Run(response.name, func(t *testing.T) {
			root := t.TempDir()
			model := testutil.NewMock("commit", testutil.Turn{Text: "Earlier answer."}, response.turn)
			d, err := NewPersistentProviderDecider(model, root)
			if err != nil {
				t.Fatal(err)
			}
			r := interactionRequest("Discuss the report.")
			r.Workspace = t.TempDir()
			r.RequestID = "first"
			if _, err := d.Decide(context.Background(), r); err != nil {
				t.Fatal(err)
			}
			runtime := d.conversation(r.ConversationID)
			priorMessages := runtime.session.Snapshot()
			wantMessages := append([]provider.Message(nil), priorMessages...)
			// Keep spare capacity observable: a new commit must not overwrite it.
			priorTurns := append(runtime.state.Turns, committedTurn{RequestID: "sentinel"})
			runtime.state.Turns = priorTurns[:1]
			r.RequestID, r.TurnID, r.UserInput = "second", "second-turn", "Preserve the original; produce a separate report."
			r.Authority, err = authority.NewGovernor().NewInteractionGrant("input-grant", r.ConversationID, r.TurnID, authority.Scope{
				Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
				ReadRoots:    []string{r.Workspace}, DisclosureRoots: []string{r.Workspace},
			})
			if err != nil {
				t.Fatal(err)
			}
			result, err := d.Decide(context.Background(), r)
			if err != nil {
				t.Fatal(err)
			}
			if priorTurns[1].RequestID != "sentinel" || !reflect.DeepEqual(priorMessages, wantMessages) {
				t.Fatal("commit overwrote an earlier snapshot")
			}
			sent := model.Requests()[1].Messages
			committed := runtime.state.Turns[1]
			if committed.ModelInput != sent[len(sent)-1].Content || committed.UserInput != r.UserInput || committed.ModelInput == r.UserInput {
				t.Fatal("stored user input differs from the submitted message")
			}
			reply := conversationReply(result)
			messages := runtime.session.Snapshot()
			if !reflect.DeepEqual(messages[len(messages)-1], reply) {
				t.Fatal("unvalidated provider reply remained in the conversation")
			}
			restarted, err := NewPersistentProviderDecider(model, root)
			if err != nil {
				t.Fatal(err)
			}
			replayed, err := restarted.Decide(context.Background(), r)
			if err != nil || !reflect.DeepEqual(replayed, result) || model.CallCount() != 2 {
				t.Fatalf("restart changed committed result or called the model: %+v, %v", replayed, err)
			}
		})
	}
}

func BenchmarkDecideTranscriptCommit(b *testing.B) {
	for _, count := range []int{10, 1000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			messages := []provider.Message{{Role: provider.RoleSystem, Content: initialSystemPrompt}}
			for range count {
				messages = append(messages, provider.Message{Role: provider.RoleUser, Content: "Earlier input."}, provider.Message{Role: provider.RoleAssistant, Content: "Earlier answer."})
			}
			r := interactionRequest("Continue discussing.")
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				d := NewProviderDecider(testutil.NewMock("commit", testutil.Turn{Text: "Current answer."}))
				runtime := d.conversation(r.ConversationID)
				runtime.session = agent.NewSession("")
				runtime.session.Replace(messages)
				runtime.state, runtime.loaded = newConversationState(r.ConversationID), true
				b.StartTimer()
				if _, err := d.Decide(context.Background(), r); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
