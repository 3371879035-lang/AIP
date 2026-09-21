package interaction

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
)

func TestPlainAnswerNeedsNoSubmissionTool(t *testing.T) {
	model := testutil.NewMock("interaction", testutil.Turn{Text: "Let's clarify the result you need."})
	decider := NewProviderDecider(model)
	result, err := decider.Decide(context.Background(), interactionRequest("I have an idea."))
	if err != nil || result.Disposition != Chat || result.Message != "Let's clarify the result you need." || result.Contract != nil {
		t.Fatalf("plain conversation = %+v, %v", result, err)
	}
	if model.CallCount() != 1 || model.Requests()[0].RequiredTool != "" {
		t.Fatal("ordinary conversation forced a tool or extra model call")
	}
}

func TestEarlierObservationsSurviveRestartAndRespectCurrentAuthority(t *testing.T) {
	for _, change := range []string{"same", "other-root", "deny"} {
		t.Run(change, func(t *testing.T) {
			root, store := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("observed-owner-marker"), 0600); err != nil {
				t.Fatal(err)
			}
			model := testutil.NewMock("parent",
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: `{"path":"notes.txt"}`}}},
				testutil.Turn{Text: "Unverified assistant opinion."},
			)
			decider, _ := NewPersistentProviderDecider(model, store)
			request := interactionRequest("Read the project notes.")
			request.RequestID, request.Workspace = "read-request", root
			scope := authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel}, ReadRoots: []string{root}, DisclosureRoots: []string{root}}
			grant, err := authority.NewGovernor().NewInteractionGrant("read-grant", request.ConversationID, request.TurnID, scope)
			if err != nil {
				t.Fatal(err)
			}
			request.Authority = grant
			if _, err := decider.Decide(context.Background(), request); err != nil {
				t.Fatal(err)
			}
			if change == "other-root" {
				root = t.TempDir()
				scope.ReadRoots, scope.DisclosureRoots = []string{root}, []string{root}
			}
			if change == "deny" {
				scope.ToolPolicy = &permission.Policy{Mode: permission.Allow, Deny: []permission.Rule{{Tool: "read_file"}}}
			}
			request.RequestID, request.TurnID, request.Workspace, request.UserInput = "work-request", "work-turn", root, "Now do the work."
			request.Authority, err = authority.NewGovernor().NewInteractionGrant("work-grant", request.ConversationID, request.TurnID, scope)
			if err != nil {
				t.Fatal(err)
			}
			model = testutil.NewMock("parent", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "run", Name: submitTurnToolName, Arguments: `{"disposition":"run","message":"Proceed.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`}}})
			decider, _ = NewPersistentProviderDecider(model, store)
			result, err := decider.Decide(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			facts := strings.Join(result.Observations, "\n")
			if strings.Contains(facts, "observed-owner-marker") != (change == "same") || strings.Contains(facts, "Unverified assistant opinion") {
				t.Fatalf("incorrect historical observation handoff (%s): %s", change, facts)
			}
		})
	}
}

func TestPlainAnswerPersistsWithoutCreatingTask(t *testing.T) {
	root := t.TempDir()
	first := testutil.NewMock("interaction", testutil.Turn{Text: "Use a local report."})
	decider, err := NewPersistentProviderDecider(first, root)
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRequest("Help me think through this.")
	request.RequestID = "request-one"
	if _, err := decider.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	restored, err := NewPersistentProviderDecider(testutil.NewMock("restored"), root)
	if err != nil {
		t.Fatal(err)
	}
	history, err := restored.History(request.ConversationID)
	if err != nil || len(history) != 1 || history[0].Message != "Use a local report." || history[0].Contract != nil {
		t.Fatalf("restored history = %+v, %v", history, err)
	}
}
