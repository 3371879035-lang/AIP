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
	requests := model.Requests()
	if len(requests) != 1 || len(requests[0].Tools) != 1 || requests[0].Tools[0].Name != submitTurnToolName {
		t.Fatalf("request tool contract = %+v", requests)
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

func TestProviderDeciderPerformsOneFormatOnlyRepair(t *testing.T) {
	model := testutil.NewMock("interaction",
		testutil.Turn{Text: "I forgot the required final tool."},
		submitTurn(`{"disposition":"chat","message":"Repaired answer."}`),
	)

	result, err := NewProviderDecider(model).Decide(context.Background(), "Explain this function.")
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if result.Message != "Repaired answer." {
		t.Fatalf("result = %+v", result)
	}
	if model.CallCount() != 2 {
		t.Fatalf("provider calls = %d, want 2", model.CallCount())
	}
	second := model.Requests()[1]
	joined := messagesText(second.Messages)
	if !strings.Contains(joined, "format") || !strings.Contains(joined, "I forgot the required final tool") {
		t.Fatalf("repair request does not identify the format failure: %q", joined)
	}
}

func TestProviderDeciderStopsAfterSecondInvalidResult(t *testing.T) {
	model := testutil.NewMock("interaction",
		testutil.Turn{Text: "missing disposition"},
		testutil.Turn{Text: "still missing disposition"},
	)

	_, err := NewProviderDecider(model).Decide(context.Background(), "Do persistent work.")
	if !errors.Is(err, ErrInteractionFormat) {
		t.Fatalf("error = %v, want ErrInteractionFormat", err)
	}
	if model.CallCount() != 2 {
		t.Fatalf("provider calls = %d, want exactly 2", model.CallCount())
	}
}

func TestProviderDeciderRejectsUnknownContractFields(t *testing.T) {
	model := testutil.NewMock("interaction",
		submitTurn(`{
			"disposition":"run",
			"message":"working",
			"task_contract":{
				"goal":"change the configuration",
				"observable_results":["the configuration changes"],
				"language":"python"
			}
		}`),
		testutil.Turn{Text: "still invalid"},
	)

	_, err := NewProviderDecider(model).Decide(context.Background(), "Change the configuration.")
	if !errors.Is(err, ErrInteractionFormat) {
		t.Fatalf("error = %v, want strict unknown-field rejection", err)
	}
}

func messagesText(messages []provider.Message) string {
	var parts []string
	for _, message := range messages {
		parts = append(parts, message.Content)
	}
	return strings.Join(parts, "\n")
}
