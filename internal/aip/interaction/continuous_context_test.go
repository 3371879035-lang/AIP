package interaction

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/provider"
)

type conversationContextModel struct {
	summaries int
	requests  []provider.Request
	readFirst bool
}

func (*conversationContextModel) Name() string       { return "conversation-context" }
func (*conversationContextModel) ContextWindow() int { return 12000 }
func (m *conversationContextModel) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	if len(request.Tools) == 0 {
		m.summaries++
		return testutil.NewMock("summary", testutil.Turn{Text: "Earlier discussion: preserve the user's project."}).Stream(ctx, request)
	}
	m.requests = append(m.requests, request)
	if m.readFirst && len(m.requests) == 1 {
		return testutil.NewMock("read", testutil.Turn{Text: strings.Repeat("Exploration commentary. ", 3000), ToolCalls: []provider.ToolCall{{ID: "inspect", Name: "read_file", Arguments: `{"path":"notes.txt"}`}}}).Stream(ctx, request)
	}
	return testutil.NewMock("answer", testutil.Turn{Text: "We can continue discussing the idea."}).Stream(ctx, request)
}

func TestCompactedExplorationRemainsAnObservedAction(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "notes.txt"), []byte("project facts"), 0600); err != nil {
		t.Fatal(err)
	}
	r := interactionRequest("Inspect the notes.")
	r.RequestID, r.Workspace = "inspect", workspace
	var err error
	r.Authority, err = authority.NewGovernor().NewInteractionGrant("read-grant", r.ConversationID, r.TurnID, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
		ReadRoots:    []string{workspace}, DisclosureRoots: []string{workspace},
	})
	if err != nil {
		t.Fatal(err)
	}
	model := &conversationContextModel{readFirst: true}
	d, err := NewPersistentProviderDecider(model, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	result, err := d.Decide(context.Background(), r)
	if err != nil || model.summaries == 0 || result.Disposition != Explore {
		t.Fatalf("compaction erased the factual action classification: result=%+v work_requests=%d summaries=%d err=%v", result, len(model.requests), model.summaries, err)
	}
}

func TestConversationUsesSharedContextMaintenanceAndPersistsItsResult(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	model := &conversationContextModel{}
	d, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	r := interactionRequest("Keep my original files unchanged.")
	r.RequestID = "current-request"
	err = d.WithSession(r.ConversationID, func(session *agent.Session, save func([]provider.Message) error) error {
		messages := session.Snapshot()
		for i := 0; i < 60; i++ {
			messages = append(messages, provider.Message{Role: provider.RoleUser, Content: "Discuss the idea."},
				provider.Message{Role: provider.RoleAssistant, Content: strings.Repeat("Earlier project observations. ", 80)})
		}
		return save(messages)
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := d.Decide(ctx, r)
	if err != nil || result.Disposition != Chat {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if model.summaries == 0 {
		t.Fatal("ordinary conversation skipped the shared context maintenance")
	}
	messages := model.requests[0].Messages
	if len(messages) >= 122 {
		t.Fatal("compacted conversation still contains the full old transcript")
	}
	if messages[len(messages)-1].Content != r.UserInput {
		t.Fatal("current user requirement was altered")
	}
	archives, err := filepath.Glob(filepath.Join(root, "archives", "*", "*.jsonl"))
	if err != nil || len(archives) == 0 {
		t.Fatalf("original discussion was not archived: %v %v", archives, err)
	}
	previousSummaries := model.summaries
	d, err = NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	r.RequestID, r.TurnID, r.UserInput = "next", "next-turn", "Continue discussing."
	if _, err := d.Decide(ctx, r); err != nil {
		t.Fatal(err)
	}
	if model.summaries != previousSummaries {
		t.Fatal("restart restored the oversized history instead of the saved compacted conversation")
	}
	if len(model.requests[1].Messages) >= 122 {
		t.Fatal("restart lost context maintenance")
	}
}

func TestInterruptedExplorationKeepsCompletedObservationsAcrossRestart(t *testing.T) {
	for _, interruption := range []struct {
		name string
		turn testutil.Turn
	}{
		{"network failure", testutil.ErrorTurn(errors.New("connection interrupted"))},
		{"invalid decision", submitTurn(`{"disposition":"run","message":"invalid without a contract"}`)},
	} {
		t.Run(interruption.name, func(t *testing.T) {
			root, workspace := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(workspace, "notes.txt"), []byte("observed-before-network-failure"), 0600); err != nil {
				t.Fatal(err)
			}
			r := interactionRequest("Read the notes before answering.")
			r.RequestID, r.Workspace = "inspect", workspace
			grant, err := authority.NewGovernor().NewInteractionGrant("input-grant", r.ConversationID, r.TurnID, authority.Scope{
				Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
				ReadRoots:    []string{workspace}, DisclosureRoots: []string{workspace},
			})
			if err != nil {
				t.Fatal(err)
			}
			r.Authority = grant
			turns := []testutil.Turn{{ToolCalls: []provider.ToolCall{{ID: "read-notes", Name: "read_file", Arguments: `{"path":"notes.txt"}`}}}, interruption.turn}
			if interruption.name == "invalid decision" {
				turns = append(turns, testutil.ErrorTurn(errors.New("connection interrupted after rejection feedback")))
			}
			model := testutil.NewMock("reader", turns...)
			d, err := NewPersistentProviderDecider(model, root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := d.Decide(context.Background(), r); err == nil {
				t.Fatal("missing provider error")
			}
			model = testutil.NewMock("resume", testutil.Turn{Text: "The earlier read is available as history."})
			d, err = NewPersistentProviderDecider(model, root)
			if err != nil {
				t.Fatal(err)
			}
			r.RequestID, r.TurnID, r.UserInput = "resume", "resume-turn", "Continue."
			r.Workspace, r.Authority = "", authority.Grant{}
			if _, err := d.Decide(context.Background(), r); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, message := range model.Requests()[0].Messages {
				for _, call := range message.ToolCalls {
					if call.Name == submitTurnToolName {
						rejected := false
						for _, feedback := range model.Requests()[0].Messages {
							rejected = rejected || feedback.Role == provider.RoleTool && feedback.ToolCallID == call.ID && strings.Contains(feedback.Content, "invalid AIP interaction semantics")
						}
						if !rejected {
							t.Fatal("unvalidated decision survived without its rejection feedback")
						}
					}
				}
				if message.ToolCallID == "read-notes" && strings.Contains(message.Content, "observed-before-network-failure") {
					found = true
				}
			}
			if !found {
				t.Fatal("completed exploration vanished after interruption")
			}
			history, err := d.History(r.ConversationID)
			if err != nil || len(history) != 1 {
				t.Fatalf("interruption was committed as a completed response: %v %v", history, err)
			}
		})
	}
}
