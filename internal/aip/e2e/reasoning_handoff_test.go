package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestThinkingConversationStartsWorkAfterRestartWithoutProtocolRepair(t *testing.T) {
	const discussionThought = "private-discussion-thought"
	const admissionThought = "private-admission-thought"
	const userRequest = "Enable export; choose the method yourself."
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Role      string  `json:"role"`
				Content   string  `json:"content"`
				Reasoning *string `json:"reasoning_content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		stage := calls.Add(1)
		tools := make(map[string]bool)
		for _, schema := range request.Tools {
			tools[schema.Function.Name] = true
		}
		if stage == 2 && (!tools["aip_submit_turn"] || tools["write_file"]) {
			http.Error(w, "exploration must expose admission, not project editing", http.StatusBadRequest)
			return
		}
		if stage == 3 && !tools["write_file"] {
			http.Error(w, "authorized admission did not attach working tools", http.StatusBadRequest)
			return
		}
		seenDiscussion, seenAdmission, seenUser := false, false, false
		for _, message := range request.Messages {
			if message.Role == "assistant" {
				if message.Reasoning == nil {
					http.Error(w, "reasoning_content must be passed back for the tool conversation", http.StatusBadRequest)
					return
				}
				seenDiscussion = seenDiscussion || *message.Reasoning == discussionThought
				seenAdmission = seenAdmission || *message.Reasoning == admissionThought
			}
			seenUser = seenUser || message.Role == "user" && strings.Contains(message.Content, userRequest)
		}
		if stage >= 3 && (!seenDiscussion || !seenAdmission || !seenUser) {
			http.Error(w, "the original conversation was replaced by a task projection", http.StatusBadRequest)
			return
		}
		delta := map[string]any{}
		finish := "stop"
		toolCall := func(id, name, arguments string) {
			finish = "tool_calls"
			delta["tool_calls"] = []any{map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": arguments}}}
		}
		switch stage {
		case 1:
			delta["reasoning_content"], delta["content"] = discussionThought, "We can discuss the intended result before changing files."
		case 2:
			delta["reasoning_content"] = admissionThought
			toolCall("admit", "aip_submit_turn", `{"disposition":"run","message":"Enable export.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`)
		case 3:
			delta["reasoning_content"] = "private-work-thought"
			toolCall("write", "write_file", `{"path":"config/app.json","content":`+quoted(correctConfig)+`}`)
		case 4:
			delta["reasoning_content"], delta["content"] = "private-result-thought", "The configuration is updated."
		default:
			http.Error(w, "unexpected extra model request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
	}))
	defer server.Close()
	backend, err := provider.New("openai", provider.Config{Name: "thinking-replay", BaseURL: server.URL, APIKey: "test-key", Model: "deepseek-flash",
		Extra: map[string]any{"reasoning_protocol": "deepseek", "thinking": "enabled"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	source := copyFixture(t)
	before, err := treeHash(source)
	if err != nil {
		t.Fatal(err)
	}
	options := app.Options{InteractionProvider: backend, ExecutionProvider: backend, Harness: newAppConfigHarness(t, source), StateRoot: t.TempDir(), CandidateRoot: t.TempDir()}
	h, err := app.Compose(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	request := host.TurnRequest{ConversationID: "thinking-replay", RequestID: "discuss", UserInput: "Discuss enabling export first; do not change files yet.", Workspace: source, Authority: authority.Selection{Profile: authority.Auto}}
	first, err := h.HandleTurn(ctx, request)
	if err != nil || first.RunID != "" || calls.Load() != 1 {
		t.Fatalf("discussion did not remain an ordinary conversation: %+v, %v", first, err)
	}
	if after, err := treeHash(source); err != nil || after != before {
		t.Fatal("ordinary discussion changed project files")
	}
	h, err = app.Compose(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	request.RequestID, request.UserInput = "start", userRequest
	worked, err := h.HandleTurn(ctx, request)
	if err != nil || worked.RunStatus != work.RunCompleted || calls.Load() != 4 {
		t.Fatalf("valid thinking history blocked work or added a repair call: %+v, calls=%d, %v", worked, calls.Load(), err)
	}
	candidateHash, candidateErr := treeHash(worked.View.Candidate)
	if after, err := treeHash(source); err != nil || candidateErr != nil || after != candidateHash || worked.Delivery != outcome.Delivered {
		t.Fatal("automatic work did not apply its authenticated result")
	}
	history, err := h.ConversationHistory(request.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	public, err := json.Marshal(history)
	if err != nil || strings.Contains(string(public), "private-") {
		t.Fatal("private protocol fields entered public history")
	}
}
