package interaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
	sessionstore "reasonix/internal/store"
)

func interactionRequest(input string) Request {
	return Request{ConversationID: "conversation-1", TurnID: "turn-1", UserInput: input}
}

func submitTurn(arguments string) testutil.Turn {
	return testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID:        "submit-1",
		Name:      submitTurnToolName,
		Arguments: arguments,
	}}}
}

func interactionContextData(t *testing.T, request provider.Request) map[string]string {
	t.Helper()
	if len(request.Messages) == 0 || request.Messages[0].Role != provider.RoleSystem || request.Messages[0].Content != initialSystemPrompt {
		t.Fatal("conversation data changed the product instructions")
	}
	var data map[string]string
	if len(request.Messages) > 1 && request.Messages[1].Role == provider.RoleUser {
		_ = json.Unmarshal([]byte(request.Messages[1].Content), &data)
	}
	return data
}

func TestProviderDeciderReturnsValidChatInOneCall(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"chat",
		"message":"A direct answer."
	}`))
	decider := NewProviderDecider(model)

	result, err := decider.Decide(context.Background(), interactionRequest("Explain this function."))
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if result.Disposition != Chat || result.Message != "A direct answer." {
		t.Fatalf("result = %+v", result)
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d, want 1", model.CallCount())
	}
	request := model.Requests()[0]
	if len(request.Tools) != 1 || request.Tools[0].Name != submitTurnToolName || request.RequiredTool != "" {
		t.Fatalf("request tool contract = %+v", request)
	}
}

func TestInteractionSubmissionRequiresOneJSONValue(t *testing.T) {
	const answer = `{"disposition":"chat","message":"A direct answer."}`
	for _, suffix := range []string{"", " \r\n\t", " {}", " null", " []", " true", " 1", ` "extra"`, " garbage", " {"} {
		t.Run(fmt.Sprintf("suffix=%q", suffix), func(t *testing.T) {
			model := testutil.NewMock("interaction", submitTurn(answer+suffix))
			result, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("Explain this function."))
			if strings.TrimSpace(suffix) == "" {
				if err != nil || result.Disposition != Chat || result.Message != "A direct answer." {
					t.Fatalf("valid answer changed: %+v, %v", result, err)
				}
			} else if !errors.Is(err, ErrInteractionFormat) || result.Disposition != "" {
				t.Fatalf("trailing content accepted: %+v, %v", result, err)
			}
			if model.CallCount() != 1 {
				t.Fatalf("parsing caused another model call: %d", model.CallCount())
			}
		})
	}
}

func TestWorkContextIsRefreshedWithoutPersistingASecondStatusHistory(t *testing.T) {
	model := testutil.NewMock("parent", testutil.Turn{Text: "Noted."}, testutil.Turn{Text: "Noted again."})
	decider := NewProviderDecider(model)
	request := interactionRequest("Status?")
	request.WorkContext = "old-work-state-marker"
	if _, err := decider.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if got := interactionContextData(t, model.Requests()[0])["work_records"]; got != request.WorkContext {
		t.Fatalf("current work records were not supplied as data: %q", got)
	}
	history, _ := json.Marshal(decider.conversation(request.ConversationID).session.Snapshot())
	if strings.Contains(string(history), request.WorkContext) {
		t.Fatal("current work projection became persistent conversation history")
	}
	request.TurnID = "turn-2"
	request.WorkContext = "current-work-state-marker"
	if _, err := decider.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(model.Requests()[1])
	if strings.Contains(string(data), "old-work-state-marker") || !strings.Contains(string(data), "current-work-state-marker") {
		t.Fatal("old work state was persisted into the conversation")
	}
	if got := interactionContextData(t, model.Requests()[1])["work_records"]; got != request.WorkContext || model.CallCount() != 2 {
		t.Fatalf("refresh lost current records or added a call: %q, calls=%d", got, model.CallCount())
	}
}

func TestProviderDeciderReturnsValidRunInOneCall(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"run",
		"message":"I will update the configuration.",
		"task_contract":{
			"goal":"Enable export in the application configuration.",
			"observable_results":["export is enabled","the export directory is output"],
			"constraints":["preserve unrelated configuration values"]
		}
	}`))

	result, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("Enable export and preserve unrelated settings."))
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if result.Disposition != Run || result.Contract == nil || result.Contract.Goal == "" {
		t.Fatalf("result = %+v", result)
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d, want 1", model.CallCount())
	}
}

func TestTaskContractSchemaDescribesIntentWithoutRestrictingImplementation(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"run","message":"I will keep the requested interface.",
		"task_contract":{"goal":"Keep the requested command interface",
		"observable_results":["node report.js prints the requested report"],
		"constraints":["remain offline"]}
	}`))
	result, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("Use node report.js as the command interface and remain offline. Implement it."))
	if err != nil || result.Contract == nil || result.Contract.ObservableResults[0] != "node report.js prints the requested report" || len(result.Contract.Constraints) != 1 || result.Contract.Constraints[0] != "remain offline" || model.CallCount() != 1 {
		t.Fatalf("user-required technical outcome was filtered or reinterpreted: result=%+v err=%v", result, err)
	}
	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
			Properties  map[string]struct {
				Description string `json:"description"`
				Items       struct {
					Enum []string `json:"enum"`
				} `json:"items"`
			} `json:"properties"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(model.Requests()[0].Tools[0].Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	contract := schema.Properties["task_contract"]
	if _, exists := contract.Properties["non_goals"]; exists {
		t.Fatal("intake should not solicit extra exclusions alongside actual user constraints")
	}
	for _, field := range []string{"observable_results", "constraints"} {
		if contract.Description == "" || contract.Properties[field].Description == "" || len(contract.Properties[field].Items.Enum) != 0 {
			t.Fatalf("%s has no intent semantics or limits the model to preset implementations", field)
		}
	}
}

func TestProviderDeciderRepairsSingleJSONFenceLocally(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn("```json\n"+
		`{"disposition":"chat","message":"Repaired without reinterpretation."}`+"\n```"))

	result, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("Explain this function."))
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if result.Message != "Repaired without reinterpretation." {
		t.Fatalf("result = %+v", result)
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d, want exactly 1", model.CallCount())
	}
}

func TestProviderDeciderCanClarifyRejectedMeaningWithoutHostTargetValidator(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"run",
		"message":"working"
	}`), testutil.Turn{Text: "What result should this work produce?"})

	result, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("Do persistent work."))
	if err != nil || result.Message != "What result should this work produce?" || result.Contract != nil || result.RunID != "" {
		t.Fatalf("rejected meaning was accepted or could not be clarified: %+v %v", result, err)
	}
	if len(model.Requests()) != 2 {
		t.Fatalf("provider calls = %d, want one rejected submission and its ordinary continuation", len(model.Requests()))
	}
}

func TestProviderDeciderTreatsMissingDispositionAsFormatFailure(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{"message":"missing disposition"}`))

	_, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("Hello."))
	if !errors.Is(err, ErrInteractionFormat) {
		t.Fatalf("error = %v, want ErrInteractionFormat", err)
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d, want exactly 1", model.CallCount())
	}
}

func TestProviderDeciderRejectsUnknownContractFieldsWithoutRetry(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"run",
		"message":"working",
		"task_contract":{
			"goal":"change the configuration",
			"observable_results":["the configuration changes"],
			"language":"python"
		}
	}`))

	_, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("Change the configuration."))
	if !errors.Is(err, ErrInteractionFormat) {
		t.Fatalf("error = %v, want ErrInteractionFormat", err)
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d, want exactly 1", model.CallCount())
	}
}

func TestProviderDeciderRejectsMixedOrIncompleteStreams(t *testing.T) {
	valid := provider.ToolCall{ID: "submit-1", Name: submitTurnToolName, Arguments: `{"disposition":"chat","message":"ok"}`}
	unknown := provider.ToolCall{ID: "other-1", Name: "other", Arguments: `{}`}
	cases := []struct {
		name string
		turn testutil.Turn
	}{
		{name: "two required calls", turn: testutil.Turn{ToolCalls: []provider.ToolCall{valid, valid}}},
		{name: "required plus unknown", turn: testutil.Turn{ToolCalls: []provider.ToolCall{valid, unknown}}},
		{name: "unknown only", turn: testutil.Turn{ToolCalls: []provider.ToolCall{unknown}}},
		{name: "missing done", turn: testutil.Turn{Chunks: []provider.Chunk{{Type: provider.ChunkToolCall, ToolCall: &valid}}}},
		{name: "partial tool only", turn: testutil.Turn{Chunks: []provider.Chunk{{Type: provider.ChunkToolCallStart, ToolCall: &provider.ToolCall{ID: "submit-1", Name: submitTurnToolName}}}}},
		{name: "data after done", turn: testutil.Turn{Chunks: []provider.Chunk{{Type: provider.ChunkDone}, {Type: provider.ChunkToolCall, ToolCall: &valid}}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model := testutil.NewMock("interaction", tc.turn)
			_, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("hello"))
			if !errors.Is(err, ErrInteractionFormat) {
				t.Fatalf("error = %v, want ErrInteractionFormat", err)
			}
			if model.CallCount() != 1 {
				t.Fatalf("provider calls = %d, want 1", model.CallCount())
			}
		})
	}
}

func TestProviderDeciderUsesStructuredMessageNotAccompanyingCompletionClaim(t *testing.T) {
	turn := submitTurn(`{"disposition":"chat","message":"No execution was requested."}`)
	turn.Text = "All work is completed and verified."
	model := testutil.NewMock("interaction", turn)
	result, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("hello"))
	if err != nil || result.Disposition != Chat || result.Message != "No execution was requested." || model.CallCount() != 1 {
		t.Fatalf("result=%+v error=%v calls=%d", result, err, model.CallCount())
	}
}

func TestProviderDeciderReturnsStreamFailureWithoutRetry(t *testing.T) {
	streamErr := errors.New("stream interrupted")
	model := testutil.NewMock("interaction", testutil.Turn{ChunkError: streamErr})

	_, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("hello"))
	if !errors.Is(err, streamErr) {
		t.Fatalf("error = %v, want stream failure", err)
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d, want 1", model.CallCount())
	}
}

func TestProviderDeciderCarriesValidatedTurnsInOneParentConversation(t *testing.T) {
	model := testutil.NewMock("interaction",
		submitTurn(`{"disposition":"chat","message":"AIP is the product."}`),
		submitTurn(`{"disposition":"chat","message":"We were discussing AIP."}`),
	)
	decider := NewProviderDecider(model)

	if _, err := decider.Decide(context.Background(), interactionRequest("What is AIP?")); err != nil {
		t.Fatal(err)
	}
	if _, err := decider.Decide(context.Background(), interactionRequest("What were we discussing?")); err != nil {
		t.Fatal(err)
	}
	if model.CallCount() != 2 {
		t.Fatalf("provider calls = %d, want one per turn", model.CallCount())
	}
	requests := model.Requests()
	if len(requests) != 2 || len(requests[0].Messages) != 2 || len(requests[1].Messages) != 4 {
		t.Fatalf("request message counts = %d/%d", len(requests[0].Messages), len(requests[1].Messages))
	}
	prior := requests[1].Messages
	if prior[1].Role != provider.RoleUser || prior[1].Content != "What is AIP?" ||
		prior[2].Role != provider.RoleAssistant || prior[2].Content != "AIP is the product." ||
		prior[3].Role != provider.RoleUser || prior[3].Content != "What were we discussing?" {
		t.Fatalf("second-turn conversation = %+v", prior)
	}
}

func TestProviderDeciderDoesNotCommitUnreadableTurnToConversation(t *testing.T) {
	model := testutil.NewMock("interaction",
		submitTurn(`{not-json`),
		submitTurn(`{"disposition":"chat","message":"A clean answer."}`),
	)
	decider := NewProviderDecider(model)

	if _, err := decider.Decide(context.Background(), interactionRequest("Invalid turn")); !errors.Is(err, ErrInteractionFormat) {
		t.Fatalf("first error = %v", err)
	}
	if _, err := decider.Decide(context.Background(), interactionRequest("Start clean")); err != nil {
		t.Fatal(err)
	}
	second := model.Requests()[1].Messages
	if len(second) != 3 || second[1].Role != provider.RoleUser || second[1].Content != "Invalid turn" || second[2].Content != "Start clean" {
		t.Fatalf("user input was lost or invalid model output leaked into next request: %+v", second)
	}
	history, err := decider.History("conversation-1")
	if err != nil || len(history) != 1 || history[0].Message != "A clean answer." {
		t.Fatalf("invalid model turn became a committed response: %+v %v", history, err)
	}
}

func TestProviderDeciderConversationsAreIsolated(t *testing.T) {
	leftModel := testutil.NewMock("left",
		submitTurn(`{"disposition":"chat","message":"left one"}`),
		submitTurn(`{"disposition":"chat","message":"left two"}`),
	)
	rightModel := testutil.NewMock("right", submitTurn(`{"disposition":"chat","message":"right one"}`))
	left := NewProviderDecider(leftModel)
	right := NewProviderDecider(rightModel)

	if _, err := left.Decide(context.Background(), interactionRequest("left history")); err != nil {
		t.Fatal(err)
	}
	if _, err := right.Decide(context.Background(), interactionRequest("right history")); err != nil {
		t.Fatal(err)
	}
	if _, err := left.Decide(context.Background(), interactionRequest("left follow-up")); err != nil {
		t.Fatal(err)
	}
	if got := rightModel.Requests()[0].Messages; len(got) != 2 || strings.Contains(got[1].Content, "left") {
		t.Fatalf("right conversation contains left history: %+v", got)
	}
	if got := leftModel.Requests()[1].Messages; len(got) != 4 || strings.Contains(got[2].Content, "right") {
		t.Fatalf("left conversation contains right history: %+v", got)
	}
}

func TestProviderDeciderCarriesClarificationMeaningIntoCorrectionTurn(t *testing.T) {
	model := testutil.NewMock("interaction",
		submitTurn(`{
			"disposition":"clarify",
			"message":"Should the report be JSON or CSV?",
			"task_contract":{
				"goal":"Produce an offline task summary.",
				"observable_results":["the summary contains status counts"],
				"constraints":["do not modify source data"],
				"unresolved_decisions":["Choose JSON or CSV output."]
			}
		}`),
		submitTurn(`{
			"disposition":"run",
			"message":"I will produce JSON without changing the source data.",
			"task_contract":{
				"goal":"Produce an offline task summary.",
				"observable_results":["the JSON summary contains status counts"],
				"constraints":["do not modify source data"]
			}
		}`),
	)
	decider := NewProviderDecider(model)

	first, err := decider.Decide(context.Background(), interactionRequest("Create an offline task summary."))
	if err != nil || first.Disposition != Clarify {
		t.Fatalf("first result = %+v, %v", first, err)
	}
	second, err := decider.Decide(context.Background(), interactionRequest("Use JSON."))
	if err != nil || second.Disposition != Run {
		t.Fatalf("second result = %+v, %v", second, err)
	}
	var contextRecord string
	for _, message := range model.Requests()[1].Messages {
		if message.Role == provider.RoleUser && strings.Contains(message.Content, `"pending_understanding"`) {
			contextRecord = message.Content
		}
	}
	for _, required := range []string{
		`"goal":"Produce an offline task summary."`,
		`"constraints":["do not modify source data"]`,
		`"unresolved_decisions":["Choose JSON or CSV output."]`,
	} {
		if !strings.Contains(contextRecord, required) {
			t.Fatalf("prior clarification lost %s: %s", required, contextRecord)
		}
	}
}

func TestProviderDeciderRejectsStaleUnderstandingBeforeCallingModel(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"clarify",
		"message":"Does this understanding match?",
		"task_contract":{
			"goal":"Create the report.",
			"observable_results":["A readable report exists."],
			"unresolved_decisions":[]
		}
	}`))
	decider := NewProviderDecider(model)
	first, err := decider.Decide(context.Background(), interactionRequest("Create a report."))
	if err != nil {
		t.Fatal(err)
	}
	request := Request{
		ConversationID: "conversation-1", TurnID: "turn-2", UserInput: "Yes.",
		InReplyToTurnID: "turn-1", ConfirmUnderstandingID: "understanding-stale",
	}
	if _, err := decider.Decide(context.Background(), request); !errors.Is(err, ErrInteractionSemantics) {
		t.Fatalf("error = %v, want stale understanding rejection", err)
	}
	if first.UnderstandingID == "" || model.CallCount() != 1 {
		t.Fatalf("first understanding/calls = %q/%d", first.UnderstandingID, model.CallCount())
	}
}

func TestProviderDeciderConfirmationCannotChangeMeaning(t *testing.T) {
	model := testutil.NewMock("interaction",
		submitTurn(`{
			"disposition":"clarify",
			"message":"Does this understanding match?",
			"task_contract":{
				"goal":"Create the report.",
				"observable_results":["A readable report exists."],
				"unresolved_decisions":[]
			}
		}`),
		submitTurn(`{
			"disposition":"run",
			"message":"I will build a dashboard instead.",
			"task_contract":{
				"goal":"Build a dashboard.",
				"observable_results":["An interactive dashboard exists."]
			}
		}`),
	)
	decider := NewProviderDecider(model)
	first, err := decider.Decide(context.Background(), interactionRequest("Create a report."))
	if err != nil {
		t.Fatal(err)
	}
	request := Request{
		ConversationID: "conversation-1", TurnID: "turn-2", UserInput: "Yes.",
		InReplyToTurnID: "turn-1", ConfirmUnderstandingID: first.UnderstandingID,
	}
	confirmed, err := decider.Decide(context.Background(), request)
	if err != nil || confirmed.Contract == nil || confirmed.Contract.Goal != first.Contract.Goal || model.CallCount() != 1 {
		t.Fatalf("confirmation must accept the displayed contract without regeneration: %+v, %v, calls=%d", confirmed, err, model.CallCount())
	}
}

func TestProviderDeciderConfirmationAdmitsUnchangedMeaning(t *testing.T) {
	model := testutil.NewMock("interaction",
		submitTurn(`{
			"disposition":"clarify",
			"message":"Does this understanding match?",
			"task_contract":{
				"goal":"Create the report.",
				"observable_results":["A readable report exists."],
				"unresolved_decisions":[]
			}
		}`),
		submitTurn(`{
			"disposition":"run",
			"message":"I will create the report.",
			"task_contract":{
				"goal":"Create the report.",
				"observable_results":["A readable report exists."]
			}
		}`),
	)
	decider := NewProviderDecider(model)
	first, err := decider.Decide(context.Background(), interactionRequest("Create a report."))
	if err != nil {
		t.Fatal(err)
	}
	request := Request{
		ConversationID: "conversation-1", TurnID: "turn-2", UserInput: "Yes.",
		InReplyToTurnID: "turn-1", ConfirmUnderstandingID: first.UnderstandingID,
	}
	second, err := decider.Decide(context.Background(), request)
	if err != nil || second.Disposition != Run || second.UnderstandingID != first.UnderstandingID {
		t.Fatalf("confirmed result = %+v, %v", second, err)
	}
	second.Contract.ObservableResults[0] = "caller mutation"
	history, err := decider.History(request.ConversationID)
	if err != nil || len(history) != 2 {
		t.Fatalf("confirmed history = %+v, %v", history, err)
	}
	for _, item := range history {
		if item.Contract == nil || len(item.Contract.ObservableResults) != 1 || item.Contract.ObservableResults[0] != "A readable report exists." {
			t.Fatal("confirmation result shares the saved understanding")
		}
	}
	if model.CallCount() != 1 {
		t.Fatal("confirmation called the model again")
	}
}

func TestProviderDeciderAllowsOneQuestionBeforeObservableResultsAreKnown(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"clarify",
		"message":"What result would be useful to you first?",
		"task_contract":{
			"goal":"Shape the user's early idea.",
			"unresolved_decisions":["What result would be useful first?"]
		}
	}`))
	result, err := NewProviderDecider(model).Decide(context.Background(), interactionRequest("I only have a rough idea."))
	if err != nil || result.Disposition != Clarify || result.Contract == nil || len(result.Contract.ObservableResults) != 0 {
		t.Fatalf("provisional understanding = %+v, %v", result, err)
	}
}

func TestConfirmationCannotEraseAnUnresolvedUserDecision(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"clarify","message":"JSON or CSV?",
		"task_contract":{"goal":"Create a report.","observable_results":["A report exists."],
		"unresolved_decisions":["JSON or CSV?"]}}`))
	decider := NewProviderDecider(model)
	first, err := decider.Decide(context.Background(), interactionRequest("Create a report."))
	if err != nil {
		t.Fatal(err)
	}
	_, err = decider.Decide(context.Background(), Request{
		ConversationID: "conversation-1", TurnID: "turn-2", UserInput: "Yes.",
		InReplyToTurnID: "turn-1", ConfirmUnderstandingID: first.UnderstandingID,
	})
	if !errors.Is(err, ErrInteractionSemantics) || model.CallCount() != 1 {
		t.Fatalf("unanswered decision was accepted: %v, calls=%d", err, model.CallCount())
	}
}

func TestProviderDeciderRecordsReadToolUseAsExploreFact(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "facts.txt")
	if err := os.WriteFile(path, []byte("fact"), 0o600); err != nil {
		t.Fatal(err)
	}
	governor := authority.NewGovernor()
	grant, err := governor.NewInteractionGrant("authority-1", "conversation-1", "turn-1", authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
		ReadRoots:       []string{root},
		DisclosureRoots: []string{root},
	})
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("interaction",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-1", Name: "read_file", Arguments: `{"path":"facts.txt"}`}}},
		submitTurn(`{"disposition":"chat","message":"The fact was read."}`),
	)
	result, err := NewProviderDecider(model).Decide(context.Background(), Request{
		ConversationID: "conversation-1", TurnID: "turn-1", UserInput: "Read the facts.",
		Workspace: root, Authority: grant,
	})
	if err != nil || result.Disposition != Explore {
		t.Fatalf("read interaction = %+v, %v", result, err)
	}
}

func TestExplorationUsesExistingSearchToolsWithoutRunOrWriteAuthority(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "facts.txt"), []byte("observable search fact"), 0600); err != nil {
		t.Fatal(err)
	}
	grant, err := authority.NewGovernor().NewInteractionGrant("a", "c", "t", authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel}, ReadRoots: []string{root}, DisclosureRoots: []string{root},
	})
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("search",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "find", Name: "glob", Arguments: `{"pattern":"**/*.txt"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "search", Name: "grep", Arguments: `{"pattern":"observable","path":"."}`}}},
		testutil.Turn{Text: "The project contains the search fact."},
	)
	result, err := NewProviderDecider(model).Decide(context.Background(), Request{ConversationID: "c", TurnID: "t", UserInput: "Locate the relevant facts, without changes.", Workspace: root, Authority: grant})
	if err != nil || result.Disposition != Explore || result.Contract != nil {
		t.Fatalf("exploration=%+v %v", result, err)
	}
	var observations string
	for _, msg := range model.Requests()[2].Messages {
		if msg.Role == provider.RoleTool {
			observations += msg.Content
		}
	}
	if !strings.Contains(observations, "facts.txt") || !strings.Contains(observations, "observable search fact") {
		t.Fatalf("search unavailable: %s", observations)
	}
	for _, schema := range model.Requests()[0].Tools {
		if schema.Name == "bash" || schema.Name == "write_file" || schema.Name == "edit_file" || schema.Name == "web_fetch" {
			t.Fatalf("exploration gained unauthorized capability: %s", schema.Name)
		}
	}
}

func TestExplorationNetworkAndDisclosureAreSeparatePermissions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "public retrieval fact") }))
	defer server.Close()
	for _, caps := range [][]authority.Capability{{authority.SendToNetwork, authority.DiscloseToModel}, {authority.SendToNetwork}, {authority.DiscloseToModel}, nil} {
		t.Run(fmt.Sprint(caps), func(t *testing.T) {
			policy := permission.New("allow", nil, nil, nil)
			grant, err := authority.NewGovernor().NewInteractionGrant("a", "c", "t", authority.Scope{Capabilities: caps, ToolPolicy: &policy})
			if err != nil {
				t.Fatal(err)
			}
			model := testutil.NewMock("parent", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "fetch", Name: "web_fetch", Arguments: `{"url":` + strconv.Quote(server.URL) + `}`}}}, testutil.Turn{Text: "Retrieval inspected."})
			result, err := NewProviderDecider(model).Decide(context.Background(), Request{ConversationID: "c", TurnID: "t", UserInput: "Inspect this URL.", Authority: grant})
			if err != nil || result.Contract != nil {
				t.Fatalf("retrieval=%+v %v", result, err)
			}
			found := false
			for _, msg := range model.Requests()[1].Messages {
				found = found || msg.Role == provider.RoleTool && strings.Contains(msg.Content, "public retrieval fact")
			}
			if found != (len(caps) == 2) {
				t.Fatalf("network or disclosure boundary changed: found=%v caps=%v", found, caps)
			}
			for _, schema := range model.Requests()[0].Tools {
				if schema.Name == "bash" || schema.Name == "read_file" || schema.Name == "write_file" {
					t.Fatalf("web retrieval granted local access: %s", schema.Name)
				}
			}
		})
	}
}

func TestExplorationSearchRetainsNestedPathDenials(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{"public.txt": "search allowed fact", "private.txt": "search denied fact"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	policy := permission.New("allow", nil, nil, nil)
	for _, name := range []string{"glob", "grep"} {
		policy.Deny = append(policy.Deny, permission.Rule{Tool: name, Subject: filepath.Join(root, "private.txt"), Literal: true})
	}
	grant, err := authority.NewGovernor().NewInteractionGrant("a", "c", "t", authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel}, ToolPolicy: &policy, ReadRoots: []string{root}, DisclosureRoots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("parent", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "find", Name: "glob", Arguments: `{"pattern":"**/*.txt"}`}, {ID: "search", Name: "grep", Arguments: `{"path":".","pattern":"search"}`}}}, testutil.Turn{Text: "Search inspected."})
	if _, err := NewProviderDecider(model).Decide(context.Background(), Request{ConversationID: "c", TurnID: "t", UserInput: "Search project facts.", Workspace: root, Authority: grant}); err != nil {
		t.Fatal(err)
	}
	var observations string
	for _, msg := range model.Requests()[1].Messages {
		if msg.Role == provider.RoleTool {
			observations += msg.Content
		}
	}
	if !strings.Contains(observations, "public.txt") || !strings.Contains(observations, "search allowed fact") || strings.Contains(observations, "private.txt") || strings.Contains(observations, "search denied fact") {
		t.Fatalf("nested policy lost: %s", observations)
	}
}

func TestExplorationSearchDoesNotDiscloseSymlinkTargetsOutsideAuthority(t *testing.T) {
	root, outside := t.TempDir(), filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside private fact"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "alias.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	grant, err := authority.NewGovernor().NewInteractionGrant("a", "c", "t", authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel}, ReadRoots: []string{root}, DisclosureRoots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("parent", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "find", Name: "glob", Arguments: `{"pattern":"**/*.txt"}`}, {ID: "search", Name: "grep", Arguments: `{"path":".","pattern":"private"}`}}}, testutil.Turn{Text: "Search inspected."})
	if _, err := NewProviderDecider(model).Decide(context.Background(), Request{ConversationID: "c", TurnID: "t", UserInput: "Inspect project.", Workspace: root, Authority: grant}); err != nil {
		t.Fatal(err)
	}
	for _, msg := range model.Requests()[1].Messages {
		if msg.Role == provider.RoleTool && (strings.Contains(msg.Content, "alias.txt") || strings.Contains(msg.Content, "outside private fact")) {
			t.Fatalf("search crossed canonical authority: %s", msg.Content)
		}
	}
}

func TestPersistentProviderDeciderRestoresConversationAndPendingUnderstanding(t *testing.T) {
	root := t.TempDir()
	firstModel := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"clarify",
		"message":"Please confirm this summary goal.",
		"task_contract":{
			"goal":"Create a task summary.",
			"observable_results":["A readable summary exists."],
			"unresolved_decisions":[]
		}
	}`))
	first, err := NewPersistentProviderDecider(firstModel, root)
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRequest("Create a summary.")
	request.RequestID = "request-1"
	path := filepath.Join(t.TempDir(), "brief.txt")
	if err := os.WriteFile(path, []byte("Summary brief."), 0600); err != nil {
		t.Fatal(err)
	}
	request.Inputs, err = work.RegisterInputs([]work.InputSpec{{Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := first.Decide(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}

	secondModel := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"run",
		"message":"I will create the JSON summary.",
		"task_contract":{
			"goal":"Create a task summary.",
			"observable_results":["A readable summary exists."]
		}
	}`))
	restored, err := NewPersistentProviderDecider(secondModel, root)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := restored.History("conversation-1")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(saved)
	if !strings.Contains(string(data), request.Inputs[0].SHA256) {
		t.Fatal("restored clarification lost input identity")
	}
	confirmed, err := restored.Decide(context.Background(), Request{
		ConversationID: "conversation-1", RequestID: "request-2", TurnID: "turn-2", UserInput: "Yes.",
		InReplyToTurnID: "turn-1", ConfirmUnderstandingID: result.UnderstandingID,
		Inputs: request.Inputs,
	})
	if err != nil || confirmed.Disposition != Run {
		t.Fatalf("restored decision = %+v, %v", confirmed, err)
	}
	if secondModel.CallCount() != 0 {
		t.Fatal("confirmation called the model after restart")
	}
	history, err := restored.History("conversation-1")
	if err != nil || len(history) != 2 || history[1].Contract.Goal != history[0].Contract.Goal {
		t.Fatalf("confirmed history = %+v, %v", history, err)
	}
	if _, err := restored.Decide(context.Background(), Request{
		ConversationID: "conversation-1", RequestID: "request-2", TurnID: "retry-turn", UserInput: "Yes.",
		InReplyToTurnID: "turn-1", ConfirmUnderstandingID: result.UnderstandingID,
		Inputs: request.Inputs,
	}); err != nil {
		t.Fatalf("confirmation retry must return the committed result: %v", err)
	}
}

func TestPersistentProviderDeciderReturnsCommittedRequestWithoutModelCall(t *testing.T) {
	root := t.TempDir()
	model := testutil.NewMock("interaction", submitTurn(`{"disposition":"chat","message":"Persisted answer."}`))
	first, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRequest("What is AIP?")
	request.RequestID = "request-1"
	want, err := first.Decide(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}

	retryModel := testutil.NewMock("must-not-run")
	restored, err := NewPersistentProviderDecider(retryModel, root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := restored.Decide(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if got.Message != want.Message || got.Disposition != want.Disposition || got.TurnID != want.TurnID || retryModel.CallCount() != 0 {
		t.Fatalf("deduplicated result = %+v, calls=%d", got, retryModel.CallCount())
	}
}

func TestPersistentClarifyRetryReturnsOriginalTurnIdentity(t *testing.T) {
	root := t.TempDir()
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"clarify",
		"message":"Which output should be produced?",
		"task_contract":{"goal":"Produce output.","unresolved_decisions":["Which output should be produced?"]}
	}`))
	first, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRequest("Produce output.")
	request.RequestID = "request-clarify"
	want, err := first.Decide(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	retry := request
	retry.TurnID = "turn-retry"
	restored, err := NewPersistentProviderDecider(testutil.NewMock("must-not-run"), root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := restored.Decide(context.Background(), retry)
	if err != nil {
		t.Fatal(err)
	}
	if got.TurnID != want.TurnID || got.TurnID != request.TurnID {
		t.Fatalf("retry TurnID = %q, want %q", got.TurnID, request.TurnID)
	}
}

func TestConversationTranscriptAheadOfMetadataPreservesCommittedWork(t *testing.T) {
	root := t.TempDir()
	seed := testutil.NewMock("seed", submitTurn(`{"disposition":"chat","message":"committed"}`))
	first, err := NewPersistentProviderDecider(seed, root)
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRequest("first")
	request.RequestID = "request-1"
	if _, err := first.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if err := first.WithSession(request.ConversationID, func(session *agent.Session, save func([]provider.Message) error) error {
		session.Add(provider.Message{Role: provider.RoleAssistant, Content: "committed working history"})
		return save(session.Snapshot())
	}); err != nil {
		t.Fatal(err)
	}
	sessions, err := filepath.Glob(filepath.Join(root, "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var sessionPath string
	for _, path := range sessions {
		if !strings.HasSuffix(path, ".events.jsonl") {
			sessionPath = path
			break
		}
	}
	if sessionPath == "" {
		t.Fatal("conversation transcript was not persisted")
	}
	session, err := agent.LoadSession(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	session.Add(provider.Message{Role: provider.RoleUser, Content: "uncommitted tail"})
	if err := session.SaveSnapshot(sessionPath); err != nil {
		t.Fatal(err)
	}
	nextModel := testutil.NewMock("next", submitTurn(`{"disposition":"chat","message":"continued"}`))
	restored, err := NewPersistentProviderDecider(nextModel, root)
	if err != nil {
		t.Fatal(err)
	}
	next := interactionRequest("second")
	next.RequestID, next.TurnID = "request-2", "turn-2"
	if _, err := restored.Decide(context.Background(), next); err != nil {
		t.Fatalf("continue after interrupted transcript commit: %v", err)
	}
	retainedWork := false
	for _, message := range nextModel.Requests()[0].Messages {
		retainedWork = retainedWork || strings.Contains(message.Content, "committed working history")
		if strings.Contains(message.Content, "uncommitted tail") {
			t.Fatal("uncommitted transcript tail entered the next model turn")
		}
	}
	if !retainedWork {
		t.Fatal("recovery discarded committed working history")
	}
}

func TestPersistentProviderDeciderRejectsRequestIDReuseWithDifferentInput(t *testing.T) {
	root := t.TempDir()
	model := testutil.NewMock("interaction", submitTurn(`{"disposition":"chat","message":"Persisted answer."}`))
	decider, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRequest("First input.")
	request.RequestID = "request-1"
	if _, err := decider.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	restored, err := NewPersistentProviderDecider(testutil.NewMock("must-not-run"), root)
	if err != nil {
		t.Fatal(err)
	}
	request = interactionRequest("Different input.")
	request.RequestID = "request-1"
	if _, err := restored.Decide(context.Background(), request); !errors.Is(err, ErrInteractionSemantics) {
		t.Fatalf("request ID reuse error = %v", err)
	}
}

func TestPersistentProviderDeciderRejectsCorruptConversationMetadata(t *testing.T) {
	root := t.TempDir()
	model := testutil.NewMock("interaction", submitTurn(`{"disposition":"chat","message":"Persisted answer."}`))
	decider, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRequest("First input.")
	request.RequestID = "request-1"
	if _, err := decider.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	metadata, err := filepath.Glob(filepath.Join(root, "*.meta.json"))
	if err != nil || len(metadata) != 1 {
		t.Fatalf("metadata paths = %v, %v", metadata, err)
	}
	if err := os.WriteFile(metadata[0], []byte(`{"schema":1,"conversation_id":"other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	restored, err := NewPersistentProviderDecider(testutil.NewMock("must-not-run"), root)
	if err != nil {
		t.Fatal(err)
	}
	request.RequestID = "request-2"
	request.TurnID = "turn-2"
	if _, err := restored.Decide(context.Background(), request); err == nil {
		t.Fatal("corrupt conversation metadata was accepted")
	}
}

func TestPersistentProviderDeciderDetectsStaleConversationWriter(t *testing.T) {
	root := t.TempDir()
	seed := testutil.NewMock("seed", submitTurn(`{"disposition":"chat","message":"seed"}`))
	first, err := NewPersistentProviderDecider(seed, root)
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRequest("seed")
	request.RequestID = "request-1"
	if _, err := first.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}

	left, err := NewPersistentProviderDecider(testutil.NewMock("left", submitTurn(`{"disposition":"chat","message":"left"}`)), root)
	if err != nil {
		t.Fatal(err)
	}
	right, err := NewPersistentProviderDecider(testutil.NewMock("right", submitTurn(`{"disposition":"chat","message":"right"}`)), root)
	if err != nil {
		t.Fatal(err)
	}
	leftRequest := interactionRequest("left")
	leftRequest.RequestID, leftRequest.TurnID = "request-2", "turn-2"
	rightRequest := interactionRequest("right")
	rightRequest.RequestID, rightRequest.TurnID = "request-3", "turn-3"
	// Both runtimes first restore the same committed prefix.
	if err := left.loadConversation(left.conversation("conversation-1"), "conversation-1"); err != nil {
		t.Fatal(err)
	}
	if err := right.loadConversation(right.conversation("conversation-1"), "conversation-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := left.Decide(context.Background(), leftRequest); err != nil {
		t.Fatal(err)
	}
	if _, err := right.Decide(context.Background(), rightRequest); err == nil {
		t.Fatal("stale conversation writer replaced newer history")
	}
}

func TestPersistentProviderDeciderHostsMultipleConversations(t *testing.T) {
	model := testutil.NewMock("shared",
		submitTurn(`{"disposition":"chat","message":"left"}`),
		submitTurn(`{"disposition":"chat","message":"right"}`),
		submitTurn(`{"disposition":"chat","message":"left again"}`),
	)
	decider, err := NewPersistentProviderDecider(model, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	left := interactionRequest("left one")
	left.RequestID = "left-1"
	if _, err := decider.Decide(context.Background(), left); err != nil {
		t.Fatal(err)
	}
	right := interactionRequest("right one")
	right.ConversationID, right.RequestID = "conversation-2", "right-1"
	if _, err := decider.Decide(context.Background(), right); err != nil {
		t.Fatal(err)
	}
	left.UserInput, left.RequestID, left.TurnID = "left two", "left-2", "turn-2"
	if _, err := decider.Decide(context.Background(), left); err != nil {
		t.Fatal(err)
	}

	requests := model.Requests()
	if got := requests[1].Messages; len(got) != 2 || strings.Contains(got[1].Content, "left") {
		t.Fatalf("right conversation contains left history: %+v", got)
	}
	if got := requests[2].Messages; len(got) != 4 || strings.Contains(got[2].Content, "right") {
		t.Fatalf("left conversation contains right history: %+v", got)
	}
}

func TestPersistentProviderDeciderKeepsConversationsIsolatedOnDisk(t *testing.T) {
	root := t.TempDir()
	left, err := NewPersistentProviderDecider(testutil.NewMock("left", submitTurn(`{"disposition":"chat","message":"left"}`)), root)
	if err != nil {
		t.Fatal(err)
	}
	right, err := NewPersistentProviderDecider(testutil.NewMock("right", submitTurn(`{"disposition":"chat","message":"right"}`)), root)
	if err != nil {
		t.Fatal(err)
	}
	leftRequest := interactionRequest("left")
	leftRequest.RequestID = "request-left"
	rightRequest := interactionRequest("right")
	rightRequest.ConversationID, rightRequest.RequestID = "conversation-2", "request-right"
	if _, err := left.Decide(context.Background(), leftRequest); err != nil {
		t.Fatal(err)
	}
	if _, err := right.Decide(context.Background(), rightRequest); err != nil {
		t.Fatal(err)
	}
	metadata, err := filepath.Glob(filepath.Join(root, "*.meta.json"))
	if err != nil || len(metadata) != 2 {
		t.Fatalf("conversation metadata = %v, %v", metadata, err)
	}
}

func TestPersistentProviderDeciderRecoversTruncatedSessionEventTail(t *testing.T) {
	root := t.TempDir()
	seed := testutil.NewMock("seed", submitTurn(`{"disposition":"chat","message":"seed answer"}`))
	first, err := NewPersistentProviderDecider(seed, root)
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRequest("seed question")
	request.RequestID = "request-1"
	if _, err := first.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	sessions, err := filepath.Glob(filepath.Join(root, "*.jsonl"))
	if err == nil {
		filtered := sessions[:0]
		for _, path := range sessions {
			if !strings.HasSuffix(path, ".events.jsonl") {
				filtered = append(filtered, path)
			}
		}
		sessions = filtered
	}
	if err != nil || len(sessions) != 1 {
		t.Fatalf("session paths = %v, %v", sessions, err)
	}
	events, err := os.OpenFile(sessionstore.SessionEventLog(sessions[0]), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := events.WriteString(`{"schema_version":1`); err != nil {
		_ = events.Close()
		t.Fatal(err)
	}
	if err := events.Close(); err != nil {
		t.Fatal(err)
	}

	nextModel := testutil.NewMock("next", submitTurn(`{"disposition":"chat","message":"continued"}`))
	restored, err := NewPersistentProviderDecider(nextModel, root)
	if err != nil {
		t.Fatal(err)
	}
	next := interactionRequest("continue")
	next.RequestID, next.TurnID = "request-2", "turn-2"
	if _, err := restored.Decide(context.Background(), next); err != nil {
		t.Fatalf("continue after truncated event tail: %v", err)
	}
	if got := nextModel.Requests()[0].Messages; len(got) < 4 || !strings.Contains(got[2].Content, "seed answer") {
		t.Fatalf("recovered conversation = %+v", got)
	}
}
