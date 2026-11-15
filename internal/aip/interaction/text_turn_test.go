package interaction

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
)

func TestOrdinaryRepliesRemainConversationNotTaskEnvelopes(t *testing.T) {
	const answer = "Consider a local report.\nNo changes have been made."
	for _, kind := range []string{"text", "structured-chat", "explore"} {
		for _, recovery := range []string{"live", "restart", "missing-transcript"} {
			t.Run(kind+"/"+recovery, func(t *testing.T) {
				root, workspace := t.TempDir(), t.TempDir()
				request := interactionRequest("Help me understand the project.")
				request.RequestID, request.Workspace = "first", workspace
				turns := []testutil.Turn{{Text: answer}}
				want := Chat
				if kind == "structured-chat" {
					encoded, _ := json.Marshal(Result{Disposition: Chat, Message: answer})
					turns = []testutil.Turn{submitTurn(string(encoded))}
				}
				if kind == "explore" {
					want = Explore
					if err := os.WriteFile(filepath.Join(workspace, "notes.txt"), []byte("observed-project-fact"), 0600); err != nil {
						t.Fatal(err)
					}
					grant, err := authority.NewGovernor().NewInteractionGrant("read-grant", request.ConversationID, request.TurnID, authority.Scope{
						Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
						ReadRoots:    []string{workspace}, DisclosureRoots: []string{workspace},
					})
					if err != nil {
						t.Fatal(err)
					}
					request.Authority = grant
					turns = append([]testutil.Turn{{ToolCalls: []provider.ToolCall{{ID: "read-notes", Name: "read_file", Arguments: `{"path":"notes.txt"}`}}}}, turns...)
				}
				model := testutil.NewMock("conversation", append(turns, testutil.Turn{Text: "Let's continue."})...)
				d, err := NewPersistentProviderDecider(model, root)
				if err != nil {
					t.Fatal(err)
				}
				first, err := d.Decide(context.Background(), request)
				if err != nil || first.Disposition != want || first.Contract != nil || first.RunID != "" {
					t.Fatalf("ordinary turn became work: %+v %v", first, err)
				}
				if recovery == "missing-transcript" {
					path, _ := d.store.paths(request.ConversationID)
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				}
				if recovery != "live" {
					d, err = NewPersistentProviderDecider(model, root)
					if err != nil {
						t.Fatal(err)
					}
				}
				if replay, err := d.Decide(context.Background(), request); err != nil || replay.Message != answer || model.CallCount() != len(turns) {
					t.Fatalf("replay changed the answer or called the model: %+v %v", replay, err)
				}
				request.RequestID, request.TurnID, request.UserInput = "second", "turn-2", "Continue discussing."
				request.Authority = authority.Grant{}
				if _, err := d.Decide(context.Background(), request); err != nil {
					t.Fatal(err)
				}
				messages := model.Requests()[len(turns)].Messages
				reply := messages[len(messages)-2]
				if reply.Role != provider.RoleAssistant || reply.Content != answer || len(reply.ToolCalls) != 0 {
					t.Fatalf("ordinary reply was rewritten into a product envelope: %+v", reply)
				}
				if model.CallCount() != len(turns)+1 {
					t.Fatal("projection added a model call")
				}
				if kind == "explore" && recovery != "missing-transcript" {
					found := false
					for _, message := range messages {
						if message.ToolCallID == "read-notes" && strings.Contains(message.Content, "observed-project-fact") {
							found = true
						}
					}
					if !found {
						t.Fatal("simplified reply lost actual tool history")
					}
				}
				history, err := d.History(request.ConversationID)
				if err != nil || len(history) != 2 || history[0].Disposition != want || history[0].Message != answer {
					t.Fatalf("product records changed: %+v %v", history, err)
				}
			})
		}
	}
}

func TestLegacyConversationEnvelopeRemainsReadable(t *testing.T) {
	root := t.TempDir()
	request := interactionRequest("Explain the project.")
	request.RequestID = "legacy-request"
	result := Result{Disposition: Chat, Message: "A legacy answer.", TurnID: request.TurnID}
	state := newConversationState(request.ConversationID)
	if err := state.commit(request, request.UserInput, result); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(result)
	legacyReply := "Prior AIP turn result: " + string(encoded)
	session := agent.NewSession(initialSystemPrompt)
	session.Add(provider.Message{Role: provider.RoleUser, Content: request.UserInput})
	session.Add(provider.Message{Role: provider.RoleAssistant, Content: legacyReply})
	store, err := newConversationStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.save(session, state); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("restored", testutil.Turn{Text: "Continue the discussion."})
	d, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	request.RequestID, request.TurnID = "next", "next-turn"
	if _, err := d.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if got := model.Requests()[0].Messages[2].Content; got != legacyReply {
		t.Fatalf("legacy history was migrated or lost: %q", got)
	}
}

func TestTaskRepliesPreserveDialogueAndCommittedMeaning(t *testing.T) {
	for _, kind := range []Disposition{Run, Clarify} {
		for _, recovery := range []string{"live", "restart", "missing-transcript"} {
			t.Run(string(kind)+"/"+recovery, func(t *testing.T) {
				ctx, root := context.Background(), t.TempDir()
				request := interactionRequest("Prepare a report, preserving the original data.")
				request.RequestID = "initial"
				initial := Result{Disposition: kind, Message: "You will get a report; the original data will stay unchanged.",
					Contract: &work.ContractDraft{Goal: "Prepare a report", ObservableResults: []string{"a report"}, Constraints: []string{"preserve original data"}}}
				encoded, err := json.Marshal(initial)
				if err != nil {
					t.Fatal(err)
				}
				model := testutil.NewMock("dialogue", submitTurn(string(encoded)),
					submitTurn(`{"disposition":"continue","message":"Use a chart instead, without changing the original data.","run_id":"run-1","base_contract_id":"task-contract-0001","task_contract":{"goal":"Prepare a chart","observable_results":["a chart"],"constraints":["preserve original data"]}}`))
				d, err := NewPersistentProviderDecider(model, root)
				if err != nil {
					t.Fatal(err)
				}
				first, err := d.Decide(ctx, request)
				if err != nil {
					t.Fatal(err)
				}
				if recovery == "missing-transcript" {
					path, _ := d.store.paths(request.ConversationID)
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				}
				if recovery != "live" {
					d, err = NewPersistentProviderDecider(model, root)
					if err != nil {
						t.Fatal(err)
					}
				}
				replay, err := d.Decide(ctx, request)
				if err != nil || !reflect.DeepEqual(replay, first) || len(model.Requests()) != 1 {
					t.Fatalf("task meaning or confirmation changed on replay: %+v %v", replay, err)
				}
				request.RequestID, request.TurnID, request.UserInput = "correction", "corrected-turn", "Use a chart instead; still preserve the original data."
				request.WorkContext = `[{"run_id":"run-1","run_status":"blocked","contract_revision_id":"task-contract-0001","understanding":{"goal":"Prepare a report","constraints":["preserve original data"]}}]`
				corrected, err := d.Decide(ctx, request)
				if err != nil || corrected.Disposition != Continue || corrected.Contract.Goal != "Prepare a chart" {
					t.Fatalf("correction lost the current task: %+v %v", corrected, err)
				}
				messages := model.Requests()[1].Messages
				prior := messages[len(messages)-2]
				if prior.Role != provider.RoleAssistant || prior.Content != initial.Message || len(prior.ToolCalls) != 0 {
					t.Fatalf("AIP replaced its explanation with an internal task envelope: %+v", prior)
				}
				if messages[len(messages)-1].Content != request.UserInput || !strings.Contains(messages[1].Content, "task-contract-0001") {
					t.Fatal("current work facts or the latest user correction were lost")
				}
				history, err := d.History(request.ConversationID)
				if err != nil || len(history) != 2 || !reflect.DeepEqual(history[0].Contract, initial.Contract) || history[0].UnderstandingID != first.UnderstandingID {
					t.Fatalf("simplified dialogue discarded the original understanding: %+v %v", history, err)
				}
			})
		}
	}
}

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

func TestConversationSurvivesRestartButNewReadsUseCurrentAuthority(t *testing.T) {
	for _, change := range []string{"same", "other-root", "deny"} {
		t.Run(change, func(t *testing.T) {
			root, store := t.TempDir(), t.TempDir()
			notesPath := filepath.Join(root, "notes.txt")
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
			pathJSON, _ := json.Marshal(notesPath)
			model = testutil.NewMock("parent",
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "new-read", Name: "read_file", Arguments: `{"path":` + string(pathJSON) + `}`}}},
				testutil.Turn{Text: "Current facts inspected."},
			)
			decider, _ = NewPersistentProviderDecider(model, store)
			_, err = decider.Decide(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			messages := model.Requests()[1].Messages
			var fresh string
			for _, message := range messages {
				if message.ToolCallID == "new-read" {
					fresh = message.Content
				}
			}
			if strings.Contains(fresh, "observed-owner-marker") != (change == "same") {
				t.Fatalf("new read bypassed current environment/authority (%s): %s", change, fresh)
			}
			if change == "deny" && !strings.Contains(fresh, "blocked") {
				t.Fatal("revoked read was not blocked")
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
