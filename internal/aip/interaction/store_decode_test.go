package interaction

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestConversationMetadataDecodingPreservesCommittedUnderstanding(t *testing.T) {
	store, err := newConversationStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := newConversationState("conversation")
	request := Request{ConversationID: "conversation", RequestID: "request", TurnID: "turn", UserInput: "prepare a report"}
	result := Result{Disposition: Clarify, Message: "confirm the report scope", UnderstandingID: "understanding",
		Contract: &work.ContractDraft{Goal: "prepare a report", UnresolvedDecisions: []string{"which period?"}}}
	if err := state.commit(request, request.UserInput, result); err != nil {
		t.Fatal(err)
	}
	session := agent.NewSession(initialSystemPrompt)
	session.Add(provider.Message{Role: provider.RoleUser, Content: request.UserInput})
	session.Add(provider.Message{Role: provider.RoleAssistant, Content: result.Message})
	state.MessageCount = session.Len()
	if err := store.save(session, state); err != nil {
		t.Fatal(err)
	}
	sessionPath, metadataPath := store.paths(state.ConversationID)
	transcript, err := os.ReadFile(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(metadataPath)
	if err != nil {
		t.Fatal(err)
	}
	var extended map[string]json.RawMessage
	if err := json.Unmarshal(data, &extended); err != nil {
		t.Fatal(err)
	}
	extended["unexpected"] = json.RawMessage(`true`)
	unknown, err := json.Marshal(extended)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, content string
		valid         bool
	}{
		{"original", string(data), true},
		{"whitespace", " \n" + string(data) + "\t\r\n", true},
		{"unknown field", string(unknown), false},
		{"second object", string(data) + `{}`, false},
		{"second null", string(data) + `null`, false},
		{"trailing garbage", string(data) + `!`, false},
		{"truncated", strings.TrimSuffix(strings.TrimSpace(string(data)), "}"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(metadataPath, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			restoredSession, restoredState, err := store.load(state.ConversationID)
			if tc.valid {
				if err != nil || !reflect.DeepEqual(restoredState, state) || !reflect.DeepEqual(restoredSession.Snapshot(), session.Snapshot()) {
					t.Fatalf("committed understanding or transcript lost: %+v, %v", restoredState, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "decode conversation metadata") {
				t.Fatalf("invalid metadata was not rejected during decoding: %v", err)
			}
			stored, err := os.ReadFile(sessionPath)
			if err != nil || string(stored) != string(transcript) {
				t.Fatalf("metadata inspection changed transcript: %v", err)
			}
			stored, err = os.ReadFile(metadataPath)
			if err != nil || string(stored) != tc.content {
				t.Fatalf("metadata inspection overwrote input: %v", err)
			}
		})
	}
}
