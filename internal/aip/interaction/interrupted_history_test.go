package interaction

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/provider"
	"reasonix/internal/provider/openai"
)

func TestRestartRepairsToolPairingOnlyForProviderRequest(t *testing.T) {
	root := t.TempDir()
	store, err := newConversationStore(root)
	if err != nil {
		t.Fatal(err)
	}
	state := newConversationState("conversation")
	session := agent.NewSession(initialSystemPrompt)
	session.Add(provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "pending-write", Name: "write_file", Arguments: `{"path":"result.txt","content":"old plan"}`}}})
	session.Add(provider.Message{Role: provider.RoleUser, Content: "latest-correction: do not replay the old action"})
	session.Add(provider.Message{Role: provider.RoleAssistant, Content: "latest-report: work was interrupted"})
	if err := store.save(session, state); err != nil {
		t.Fatal(err)
	}
	type wireMessage struct {
		Role, Content string
		ToolCallID    string `json:"tool_call_id"`
	}
	captured := make(chan []wireMessage, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []wireMessage }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		select {
		case captured <- body.Messages:
		default:
			t.Error("unexpected additional request")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Your correction is retained.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	model, err := openai.New(provider.Config{Name: "local-fixture", Model: "fixture", BaseURL: server.URL, APIKey: "local-test-only"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := d.Decide(ctx, Request{ConversationID: state.ConversationID, RequestID: "resume", TurnID: "resume", UserInput: "Explain the current state."}); err != nil {
		t.Fatal(err)
	}
	var messages []wireMessage
	select {
	case messages = <-captured:
	case <-ctx.Done():
		t.Fatal("no provider request captured")
	}
	guidance, report, paired := false, false, false
	for _, m := range messages {
		guidance = guidance || strings.Contains(m.Content, "latest-correction")
		report = report || strings.Contains(m.Content, "latest-report")
		paired = paired || m.Role == "tool" && m.ToolCallID == "pending-write" && strings.Contains(m.Content, "interrupted")
	}
	if !guidance || !report || !paired {
		t.Fatalf("HTTP request lost history or tool pairing: %+v", messages)
	}
	loaded, _, err := store.load(state.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range loaded.Snapshot() {
		if m.Role == provider.RoleTool && m.ToolCallID == "pending-write" {
			t.Fatal("wire placeholder became a persisted execution result")
		}
	}
}

func TestRestartPreservesCommittedGuidanceAfterUnansweredTools(t *testing.T) {
	for _, pending := range []int{1, 3} {
		for _, uncommittedTail := range []bool{false, true} {
			t.Run(fmt.Sprintf("pending-%d/tail-%t", pending, uncommittedTail), func(t *testing.T) {
				root := t.TempDir()
				request := interactionRequest("Work on the original goal.")
				request.RequestID = "initial"
				d, err := NewPersistentProviderDecider(testutil.NewMock("initial",
					testutil.Turn{Text: "Goal understood."},
					testutil.Turn{Text: "latest-report: the earlier tool results are unknown"},
				), root)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := d.Decide(context.Background(), request); err != nil {
					t.Fatal(err)
				}
				err = d.WithSession(request.ConversationID, func(session *agent.Session, save func([]provider.Message) error) error {
					calls := make([]provider.ToolCall, pending)
					for i := range calls {
						calls[i] = provider.ToolCall{ID: fmt.Sprintf("unanswered-%d", i), Name: "write_file", Arguments: `{"path":"never-replay.txt","content":"old plan"}`}
					}
					session.Add(provider.Message{Role: provider.RoleAssistant, ToolCalls: calls})
					return save(session.Snapshot())
				})
				if err != nil {
					t.Fatal(err)
				}
				// Commit the correction through the real interaction entry before restart.
				request.RequestID, request.TurnID = "correction", "correction-turn"
				request.UserInput = "latest-correction: leave the original data unchanged"
				if _, err := d.Decide(context.Background(), request); err != nil {
					t.Fatal(err)
				}
				if uncommittedTail {
					err = d.WithSession(request.ConversationID, func(session *agent.Session, _ func([]provider.Message) error) error {
						sessionPath, _ := d.store.paths(request.ConversationID)
						session.Add(provider.Message{Role: provider.RoleUser, Content: "uncommitted-tail-must-not-survive"})
						return session.SaveSnapshot(sessionPath)
					})
					if err != nil {
						t.Fatal(err)
					}
				}
				for restart := 0; restart < 2; restart++ {
					model := testutil.NewMock("resumed", testutil.Turn{Text: "Continuing the discussion."})
					d, err = NewPersistentProviderDecider(model, root)
					if err != nil {
						t.Fatal(err)
					}
					request.RequestID, request.TurnID = fmt.Sprintf("resume-%d", restart), fmt.Sprintf("turn-%d", restart)
					request.UserInput = "What is the current situation?"
					if _, err := d.Decide(context.Background(), request); err != nil {
						t.Fatal(err)
					}
					if model.CallCount() != 1 {
						t.Fatal("restart added model calls")
					}
					guidance, report := false, false
					for _, message := range model.Requests()[0].Messages {
						guidance = guidance || strings.Contains(message.Content, "latest-correction")
						report = report || strings.Contains(message.Content, "latest-report")
						if strings.Contains(message.Content, "uncommitted-tail-must-not-survive") {
							t.Fatal("uncommitted input entered model context")
						}
					}
					if !guidance || !report {
						t.Fatalf("restart %d lost committed context: guidance=%t report=%t", restart, guidance, report)
					}
				}
			})
		}
	}
}
