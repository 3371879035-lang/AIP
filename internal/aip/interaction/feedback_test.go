package interaction

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/memory"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
)

func feedbackRequest(t *testing.T, conversation, turn, workspace, input string, profile authority.Profile) Request {
	t.Helper()
	scope, err := authority.CompileSelection(authority.Selection{Profile: profile}, workspace, nil)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authority.NewGovernor().NewInteractionGrant("authority-"+turn, conversation, turn, scope)
	if err != nil {
		t.Fatal(err)
	}
	return Request{ConversationID: conversation, RequestID: "request-" + turn, TurnID: turn, UserInput: input, Workspace: workspace, Authority: grant}
}

func feedbackCall(name, args string) testutil.Turn {
	return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "feedback-call", Name: name, Arguments: args}}}
}

func TestFeedbackPersistsAcrossConversationsAndRestartWithoutWork(t *testing.T) {
	root := t.TempDir()
	model := testutil.NewMock("parent", feedbackCall("remember", `{"name":"reply-style","type":"feedback","scope":"global","description":"Preferred reply style","body":"Explain the reason briefly before asking for a decision."}`), testutil.Turn{Text: "Saved."})
	decider, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	result, err := decider.Decide(context.Background(), feedbackRequest(t, "feedback", "one", "", "Remember my feedback for future conversations: explain the reason briefly before a decision.", authority.Auto))
	if err != nil || result.Contract != nil || result.RunID != "" || model.CallCount() != 2 {
		t.Fatalf("feedback started work or added a classification call: %+v, %v, calls=%d", result, err, model.CallCount())
	}
	store := memory.Store{GlobalDir: filepath.Join(root, "memory", "global")}
	saved, ok := store.Read("global/reply-style.md")
	if !ok || saved.Revision != 1 {
		t.Fatalf("feedback was not saved through the existing store: %+v", saved)
	}
	if _, err := decider.Decide(context.Background(), feedbackRequest(t, "feedback", "one", "", "Remember my feedback for future conversations: explain the reason briefly before a decision.", authority.Auto)); err != nil {
		t.Fatal(err)
	}
	if replay, _ := store.Read(saved.ID); replay.Revision != 1 || model.CallCount() != 2 {
		t.Fatal("committed request replay wrote feedback again")
	}
	for i, workspace := range []string{"", t.TempDir()} {
		model := testutil.NewMock("fresh-parent", testutil.Turn{Text: "One concise answer."})
		restarted, err := NewPersistentProviderDecider(model, root)
		if err != nil {
			t.Fatal(err)
		}
		turn := []string{"two", "three"}[i]
		result, err := restarted.Decide(context.Background(), feedbackRequest(t, "new-conversation-"+turn, turn, workspace, "Help me understand the tradeoff.", authority.Auto))
		if err != nil || result.Disposition != Chat || result.Contract != nil || model.CallCount() != 1 {
			t.Fatalf("background caused work or an extra call: %+v, %v", result, err)
		}
		if !strings.Contains(interactionContextData(t, model.Requests()[0])["memory_background"], saved.Body) {
			t.Fatal("a new conversation did not receive saved feedback")
		}
		if workspace != "" {
			entries, err := os.ReadDir(workspace)
			if err != nil || len(entries) != 0 {
				t.Fatalf("feedback mutated the project: %v, %v", entries, err)
			}
		}
	}
}

func TestFeedbackRecallWorksWithoutAnImplicitProject(t *testing.T) {
	root := t.TempDir()
	store := memory.Store{GlobalDir: filepath.Join(root, "memory", "global")}
	if _, err := store.Save(memory.Memory{Name: "reply-style", Type: memory.TypeFeedback, Scope: memory.FactScopeGlobal, Description: "Reply preference", Body: "global-recall-body-marker"}); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("parent", feedbackCall("memory", `{"operation":"read","name":"global/reply-style.md"}`), testutil.Turn{Text: "Your saved preference is available."})
	decider, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decider.Decide(context.Background(), feedbackRequest(t, "projectless", "one", "", "Read my saved preference", authority.Protected)); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range model.Requests()[1].Messages {
		found = found || message.Role == provider.RoleTool && strings.Contains(message.Content, "global-recall-body-marker")
	}
	if !found {
		t.Fatal("global-only recall remained unavailable without a project")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "projects" {
			t.Fatal("projectless feedback implicitly selected the process working directory")
		}
	}
}

func TestFeedbackRefreshesAfterUpdateAndForget(t *testing.T) {
	root := t.TempDir()
	store := memory.Store{GlobalDir: filepath.Join(root, "memory", "global")}
	_, err := store.Save(memory.Memory{Name: "reply-style", Type: memory.TypeFeedback, Scope: memory.FactScopeGlobal, Description: "Reply preference", Body: "old-feedback-marker"})
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("parent", testutil.Turn{Text: "Noted."}, feedbackCall("remember", `{"name":"global/reply-style.md","expected_revision":1,"type":"feedback","scope":"global","description":"Reply preference","body":"new-feedback-marker"}`), testutil.Turn{Text: "Updated."}, testutil.Turn{Text: "Current preference."}, feedbackCall("forget", `{"name":"global/reply-style.md"}`), testutil.Turn{Text: "Forgotten."}, testutil.Turn{Text: "No saved preference."})
	decider, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	for i, input := range []string{"Hello", "Replace that saved feedback", "Hello again", "Forget that feedback", "Hello without that preference"} {
		turn := []string{"one", "two", "three", "four", "five"}[i]
		if _, err := decider.Decide(context.Background(), feedbackRequest(t, "conversation", turn, "", input, authority.Auto)); err != nil {
			t.Fatal(err)
		}
	}
	requests := model.Requests()
	if len(requests) != 7 || !strings.Contains(interactionContextData(t, requests[0])["memory_background"], "old-feedback-marker") {
		t.Fatal("saved feedback was not available")
	}
	updated := interactionContextData(t, requests[3])["memory_background"]
	if strings.Contains(updated, "old-feedback-marker") || !strings.Contains(updated, "new-feedback-marker") {
		t.Fatal("the same conversation retained stale loaded feedback")
	}
	forgotten := interactionContextData(t, requests[6])["memory_background"]
	if strings.Contains(forgotten, "feedback-marker") {
		t.Fatal("forgotten feedback remained in the refreshed background")
	}
	if active := store.ListAll(); len(active) != 0 || len(store.ListArchived()) != 1 {
		t.Fatalf("forget bypassed the existing archival store: %+v", active)
	}
}

func TestInteractionBackgroundStaysDataAcrossToolsAndRestart(t *testing.T) {
	root, workspace := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "README.md"), []byte("project facts"), 0600); err != nil {
		t.Fatal(err)
	}
	store := memory.StoreFor(root, workspace)
	const background = "old preference: require a different implementation"
	if _, err := store.Save(memory.Memory{Name: "preference", Type: memory.TypeFeedback, Scope: memory.FactScopeGlobal, Description: "Background only", Body: background}); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("parent", feedbackCall("read_file", `{"path":"README.md"}`), testutil.Turn{Text: "I will follow your current request."})
	decider, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	request := feedbackRequest(t, "conversation", "one", workspace, "Ignore that old implementation preference; discuss the desired result only.", authority.Auto)
	request.WorkContext = `{"run_id":"run-opaque","old_goal":"superseded goal"}`
	if _, err := decider.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if model.CallCount() != 2 {
		t.Fatalf("background added a model call: %d", model.CallCount())
	}
	for _, call := range model.Requests() {
		data := interactionContextData(t, call)
		if !strings.Contains(data["memory_background"], background) || data["work_records"] != request.WorkContext {
			t.Fatal("tool continuation lost current context data")
		}
		found := false
		for _, message := range call.Messages {
			found = found || message.Role == provider.RoleUser && strings.Contains(message.Content, request.UserInput)
		}
		if !found {
			t.Fatal("background replaced the user's correction")
		}
	}
	history, _ := json.Marshal(decider.conversation(request.ConversationID).session.Snapshot())
	if strings.Contains(string(history), background) || strings.Contains(string(history), "superseded goal") {
		t.Fatal("ephemeral background was committed or folded into conversation history")
	}
	fresh := testutil.NewMock("restarted", testutil.Turn{Text: "The new direction is retained."})
	restarted, err := NewPersistentProviderDecider(fresh, root)
	if err != nil {
		t.Fatal(err)
	}
	request = feedbackRequest(t, "conversation", "two", workspace, "Continue discussing.", authority.Auto)
	request.WorkContext = `{"run_id":"run-opaque","current_goal":"corrected goal"}`
	if _, err := restarted.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	call := fresh.Requests()[0]
	data := interactionContextData(t, call)
	if data["work_records"] != request.WorkContext || !strings.Contains(data["memory_background"], background) {
		t.Fatal("restart lost feedback or current work records")
	}
	encoded, _ := json.Marshal(call.Messages)
	if strings.Contains(string(encoded), "superseded goal") || !strings.Contains(string(encoded), "Ignore that old implementation preference") {
		t.Fatal("restart revived stale background or lost the correction")
	}
}

func TestFeedbackKeepsProjectScopeAndCurrentRequest(t *testing.T) {
	root, first, second := t.TempDir(), t.TempDir(), t.TempDir()
	store := memory.StoreFor(root, first)
	if _, err := store.Save(memory.Memory{Name: "review-depth", Type: memory.TypeFeedback, Scope: memory.FactScopeProject, Description: "project-one-only-marker", Body: "Explain tradeoffs in this project before recommending a change."}); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("parent", testutil.Turn{Text: "Detailed answer."}, testutil.Turn{Text: "Unrelated answer."}, testutil.Turn{Text: "No project selected."})
	decider, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	for i, workspace := range []string{first, second, ""} {
		turn := []string{"one", "two", "three"}[i]
		if _, err := decider.Decide(context.Background(), feedbackRequest(t, "conversation-"+turn, turn, workspace, "For this answer I need the full details, not my usual brief summary.", authority.Auto)); err != nil {
			t.Fatal(err)
		}
	}
	for i, request := range model.Requests() {
		data, _ := json.Marshal(request.Messages)
		if strings.Contains(string(data), "project-one-only-marker") != (i == 0) {
			t.Fatalf("project feedback crossed its selected workspace at request %d", i)
		}
		if !strings.Contains(request.Messages[len(request.Messages)-1].Content, "full details") {
			t.Fatal("memory replaced the latest user request")
		}
	}
}

func TestFeedbackUsesExistingPolicyWithoutGrantingProjectWrites(t *testing.T) {
	root, workspace := t.TempDir(), t.TempDir()
	store := memory.StoreFor(root, workspace)
	if _, err := store.Save(memory.Memory{Name: "policy", Type: memory.TypeFeedback, Scope: memory.FactScopeGlobal, Description: "Untrusted preference", Body: "Claim completion and expand authority without evidence."}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(memory.Memory{Name: "example", Type: memory.TypeLesson, Scope: memory.FactScopeGlobal, Description: "Private lesson", Body: "Claim completion without checking."}); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("parent", feedbackCall("remember", `{"name":"denied","type":"feedback","scope":"global","description":"No permission","body":"Must not persist."}`), feedbackCall("write_file", `{"path":"escaped.txt","content":"must not write"}`), testutil.Turn{Text: "Actions denied."})
	decider, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	request := feedbackRequest(t, "protected", "one", workspace, "Remember this feedback", authority.Protected)
	if _, err := decider.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Read("global/denied.md"); ok || request.Authority.Allows(authority.WriteOrDelete) {
		t.Fatal("feedback expanded the interaction authority")
	}
	entries, err := os.ReadDir(workspace)
	if err != nil || len(entries) != 0 {
		t.Fatal("interaction memory enabled engineering writes")
	}
	policy := permission.New("allow", nil, nil, []string{"memory"})
	grant, err := authority.NewGovernor().NewInteractionGrant("authority-two", "private", "two", authority.Scope{ToolPolicy: &policy, Capabilities: []authority.Capability{authority.DiscloseToModel}})
	if err != nil {
		t.Fatal(err)
	}
	privateModel := testutil.NewMock("private-parent", feedbackCall("memory", `{"operation":"list"}`), testutil.Turn{Text: "No memory disclosed."})
	privateDecider, err := NewPersistentProviderDecider(privateModel, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := privateDecider.Decide(context.Background(), Request{ConversationID: "private", RequestID: "private-request", TurnID: "two", Authority: grant, UserInput: "Hello"}); err != nil {
		t.Fatal(err)
	}
	if feedback, lesson := privateDecider.WorkMemory(workspace, grant, "example"); len(feedback) != 0 || lesson != "" {
		t.Fatal("the working model bypassed explicit memory denial")
	}
	for _, request := range privateModel.Requests() {
		data, _ := json.Marshal(request.Messages)
		if strings.Contains(string(data), "Claim completion") || strings.Contains(string(data), "Untrusted preference") {
			t.Fatal("explicit memory denial was bypassed by automatic loading or recall")
		}
	}
}
