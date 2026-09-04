package interaction

import (
	"context"
	"errors"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/provider"
)

func submitTurn(arguments string) testutil.Turn {
	return testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID:        "submit-1",
		Name:      submitTurnToolName,
		Arguments: arguments,
	}}}
}

func TestProviderDeciderReturnsValidChatInOneCall(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"chat",
		"message":"A direct answer."
	}`))
	decider := NewProviderDecider(model)

	result, err := decider.Decide(context.Background(), "Explain this function.")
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
	if len(request.Tools) != 1 || request.Tools[0].Name != submitTurnToolName || request.RequiredTool != submitTurnToolName {
		t.Fatalf("request tool contract = %+v", request)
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

	result, err := NewProviderDecider(model).Decide(context.Background(), "Enable export and preserve unrelated settings.")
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

func TestProviderDeciderRepairsSingleJSONFenceLocally(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn("```json\n"+
		`{"disposition":"chat","message":"Repaired without reinterpretation."}`+"\n```"))

	result, err := NewProviderDecider(model).Decide(context.Background(), "Explain this function.")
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

func TestProviderDeciderDoesNotRetrySemanticFailure(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{
		"disposition":"run",
		"message":"working"
	}`))

	_, err := NewProviderDecider(model).Decide(context.Background(), "Do persistent work.")
	if !errors.Is(err, ErrInteractionSemantics) {
		t.Fatalf("error = %v, want ErrInteractionSemantics", err)
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d, want exactly 1", model.CallCount())
	}
}

func TestProviderDeciderTreatsMissingDispositionAsFormatFailure(t *testing.T) {
	model := testutil.NewMock("interaction", submitTurn(`{"message":"missing disposition"}`))

	_, err := NewProviderDecider(model).Decide(context.Background(), "Hello.")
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

	_, err := NewProviderDecider(model).Decide(context.Background(), "Change the configuration.")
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
		{name: "visible text plus tool", turn: testutil.Turn{Text: "also text", ToolCalls: []provider.ToolCall{valid}}},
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
			_, err := NewProviderDecider(model).Decide(context.Background(), "hello")
			if !errors.Is(err, ErrInteractionFormat) {
				t.Fatalf("error = %v, want ErrInteractionFormat", err)
			}
			if model.CallCount() != 1 {
				t.Fatalf("provider calls = %d, want 1", model.CallCount())
			}
		})
	}
}

func TestProviderDeciderReturnsStreamFailureWithoutRetry(t *testing.T) {
	streamErr := errors.New("stream interrupted")
	model := testutil.NewMock("interaction", testutil.Turn{ChunkError: streamErr})

	_, err := NewProviderDecider(model).Decide(context.Background(), "hello")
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

	if _, err := decider.Decide(context.Background(), "What is AIP?"); err != nil {
		t.Fatal(err)
	}
	if _, err := decider.Decide(context.Background(), "What were we discussing?"); err != nil {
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
		prior[2].Role != provider.RoleAssistant || !strings.Contains(prior[2].Content, `"message":"AIP is the product."`) ||
		prior[3].Role != provider.RoleUser || prior[3].Content != "What were we discussing?" {
		t.Fatalf("second-turn conversation = %+v", prior)
	}
}

func TestProviderDeciderDoesNotCommitInvalidTurnToConversation(t *testing.T) {
	model := testutil.NewMock("interaction",
		submitTurn(`{"disposition":"run","message":"invalid without a contract"}`),
		submitTurn(`{"disposition":"chat","message":"A clean answer."}`),
	)
	decider := NewProviderDecider(model)

	if _, err := decider.Decide(context.Background(), "Invalid turn"); !errors.Is(err, ErrInteractionSemantics) {
		t.Fatalf("first error = %v", err)
	}
	if _, err := decider.Decide(context.Background(), "Start clean"); err != nil {
		t.Fatal(err)
	}
	second := model.Requests()[1].Messages
	if len(second) != 2 || second[1].Content != "Start clean" {
		t.Fatalf("invalid turn leaked into next request: %+v", second)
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

	if _, err := left.Decide(context.Background(), "left history"); err != nil {
		t.Fatal(err)
	}
	if _, err := right.Decide(context.Background(), "right history"); err != nil {
		t.Fatal(err)
	}
	if _, err := left.Decide(context.Background(), "left follow-up"); err != nil {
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

	first, err := decider.Decide(context.Background(), "Create an offline task summary.")
	if err != nil || first.Disposition != Clarify {
		t.Fatalf("first result = %+v, %v", first, err)
	}
	second, err := decider.Decide(context.Background(), "Use JSON.")
	if err != nil || second.Disposition != Run {
		t.Fatalf("second result = %+v, %v", second, err)
	}
	contextRecord := model.Requests()[1].Messages[2].Content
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
