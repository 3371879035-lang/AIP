package interaction

import (
	"context"
	"errors"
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
