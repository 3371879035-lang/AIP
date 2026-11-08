package interaction

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/provider"
)

func TestInteractionPreservesProviderReasoningForWorkAfterRestart(t *testing.T) {
	const reasoning, signature = "private-provider-reasoning", "opaque-provider-signature"
	for _, structured := range []bool{false, true} {
		name := "plain-answer"
		response := provider.Chunk{Type: provider.ChunkText, Text: "We can discuss the result."}
		if structured {
			name = "work-proposal"
			response = provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
				ID: "proposal", Name: submitTurnToolName,
				Arguments: `{"disposition":"run","message":"Enable export.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`,
			}}
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			model := testutil.NewMock("interaction", testutil.Turn{Chunks: []provider.Chunk{
				{Type: provider.ChunkReasoning, Text: reasoning, Signature: signature}, response, {Type: provider.ChunkDone},
			}})
			d, err := NewPersistentProviderDecider(model, root)
			if err != nil {
				t.Fatal(err)
			}
			request := interactionRequest("Enable export; choose how to work.")
			request.RequestID = "original"
			result, err := d.Decide(context.Background(), request)
			if err != nil || model.CallCount() != 1 {
				t.Fatalf("interaction added a call or failed: %+v, %v", result, err)
			}
			d, err = NewPersistentProviderDecider(testutil.NewMock("must-not-reinterpret"), root)
			if err != nil {
				t.Fatal(err)
			}
			if err := d.WithSession(request.ConversationID, func(session *agent.Session, _ func([]provider.Message) error) error {
				messages := session.Snapshot()
				last := messages[len(messages)-1]
				if last.ReasoningContent != reasoning || last.ReasoningSignature != signature {
					t.Error("conversation-to-work handoff lost the provider's replay fields")
				}
				if strings.Contains(last.Content, reasoning) || strings.Contains(last.Content, signature) {
					t.Error("private replay fields were appended to the visible reply")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			history, err := d.History(request.ConversationID)
			if err != nil {
				t.Fatal(err)
			}
			public, err := json.Marshal(history)
			if err != nil || len(history) != 1 || strings.Contains(string(public), reasoning) || strings.Contains(string(public), signature) {
				t.Fatal("private replay fields entered public task history")
			}
		})
	}
}
