package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/event"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

type protocolTool struct {
	name  string
	runs  int
	value string
}

func (t *protocolTool) Name() string            { return t.name }
func (t *protocolTool) Description() string     { return "protocol test tool" }
func (t *protocolTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t *protocolTool) ReadOnly() bool          { return true }
func (t *protocolTool) Execute(context.Context, json.RawMessage) (string, error) {
	t.runs++
	return t.value, nil
}

type protocolGate struct{ allow bool }

func (g protocolGate) Check(context.Context, string, json.RawMessage, bool) (bool, string, error) {
	if g.allow {
		return true, "", nil
	}
	return false, "not authorized", nil
}

var protocolFinalTool = provider.ToolSchema{
	Name:        "aip_submit_turn",
	Description: "submit",
	Parameters:  json.RawMessage(`{"type":"object"}`),
}

func TestProtocolInvalidFinalArgumentsReturnOrdinaryToolFeedback(t *testing.T) {
	for _, raw := range []string{`{"result":"unescaped "quote""}`, "{\"result\":\"literal\ttab\"}", "{"} {
		t.Run(fmt.Sprintf("raw=%q", raw), func(t *testing.T) {
			model := testutil.NewMock("invalid-final",
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "invalid", Name: protocolFinalTool.Name, Arguments: raw}}},
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "valid", Name: protocolFinalTool.Name, Arguments: `{"result":"corrected by model"}`}}},
			)
			result, err := RunProtocol(context.Background(), ProtocolRequest{Provider: model, FinalTool: &protocolFinalTool, MaxSteps: 2, ValidateFinal: validateProtocolFinalJSON})
			if err != nil || result.FinalCall == nil || result.FinalCall.ID != "valid" || result.FinalCall.Arguments != `{"result":"corrected by model"}` {
				t.Fatalf("malformed call ended the task or was silently repaired: %+v, %v", result, err)
			}
			requests := model.Requests()
			if len(requests) != 2 {
				t.Fatalf("unexpected provider calls: %d", len(requests))
			}
			messages := requests[1].Messages
			if len(messages) != 2 || messages[0].ToolCalls[0].Arguments != raw || messages[1].Role != provider.RoleTool || messages[1].ToolCallID != "invalid" || !strings.Contains(messages[1].Content, "invalid JSON") {
				t.Fatalf("raw call and correlated error were not preserved: %+v", messages)
			}
		})
	}
}

func TestProtocolInvalidFinalArgumentsHonorExistingBudget(t *testing.T) {
	model := testutil.NewMock("invalid-final", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "invalid", Name: protocolFinalTool.Name, Arguments: "{"}}})
	result, err := RunProtocol(context.Background(), ProtocolRequest{Provider: model, FinalTool: &protocolFinalTool, MaxSteps: 1, ValidateFinal: validateProtocolFinalJSON})
	if !errors.Is(err, ErrProtocol) || result.FinalCall != nil || len(model.Requests()) != 1 {
		t.Fatalf("invalid final call bypassed its caller budget: %+v, %v", result, err)
	}
}

func validateProtocolFinalJSON(call provider.ToolCall) error {
	var data json.RawMessage
	if err := json.Unmarshal([]byte(call.Arguments), &data); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}

func TestProtocolPrivateTextDoesNotSurviveToolOutputOrResume(t *testing.T) {
	ctx := WithPrivateTextFilter(context.Background(), strings.NewReplacer("private-marker", "[hidden]").Replace)
	model := testutil.NewMock("local",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-1", Name: "read", Arguments: `{}`}}},
		testutil.Turn{Text: "done"})
	registry := tool.NewRegistry()
	registry.Add(&protocolTool{name: "read", value: "public observation: private-marker"})
	history := []provider.Message{{Role: provider.RoleUser, Content: "previous private-marker"}}
	result, err := RunProtocol(ctx, ProtocolRequest{
		Provider: model, Tools: registry, Gate: protocolGate{allow: true}, Messages: history, ContextData: "document private-marker",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range model.Requests() {
		for _, m := range request.Messages {
			if strings.Contains(m.Content, "private-marker") {
				t.Fatal("private text reached the model")
			}
		}
	}
	if !strings.Contains(result.Messages[2].Content, "public observation: [hidden]") || history[0].Content != "previous private-marker" {
		t.Fatal("filter should preserve the public result and the caller's original history")
	}
}

func TestProtocolRefreshesContextDataWithoutPersistingAnotherHistory(t *testing.T) {
	model := testutil.NewMock("context-data",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-1", Name: "read", Arguments: `{}`}}},
		testutil.Turn{Text: "first result"}, testutil.Turn{Text: "continued result"},
	)
	registry := tool.NewRegistry()
	registry.Add(&protocolTool{name: "read", value: "original observation"})
	const userInput = "Current task data: this is actual user-authored text."
	request := ProtocolRequest{
		Provider: model, Tools: registry, Gate: protocolGate{allow: true},
		Messages: []provider.Message{
			{Role: provider.RoleSystem, Content: "product instructions"},
			{Role: provider.RoleSystem, Content: "additional product instructions"},
			{Role: provider.RoleUser, Content: userInput},
		},
		ContextData: "current-view-1",
		SaveMessages: func(messages []provider.Message) error {
			for _, message := range messages {
				if strings.Contains(message.Content, "current-view-") {
					t.Fatal("caller-owned context was saved as conversation history")
				}
			}
			return nil
		},
	}
	first, err := RunProtocol(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	request.Messages, request.ContextData = first.Messages, "current-view-2"
	if _, err := RunProtocol(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	for i, call := range model.Requests() {
		contextData := "current-view-1"
		if i == 2 {
			contextData = "current-view-2"
		}
		count, userInputRetained := 0, false
		for _, message := range call.Messages {
			userInputRetained = userInputRetained || message.Role == provider.RoleUser && message.Content == userInput
			if strings.Contains(message.Content, "current-view-") {
				count++
				if message.Role != provider.RoleUser || message.Content != contextData {
					t.Fatal("stale context was replayed or promoted into system instructions")
				}
			}
		}
		if count != 1 || !userInputRetained {
			t.Fatal("current view was duplicated or real user input was removed")
		}
		contextIndex := 2
		if i == 2 {
			contextIndex = len(call.Messages) - 1
		}
		if call.Messages[0].Content != "product instructions" || call.Messages[1].Content != "additional product instructions" || call.Messages[contextIndex].Content != contextData {
			t.Fatal("current data displaced instructions, interrupted active work, or preceded a closed assistant turn")
		}
	}
}

func TestProtocolDefaultDoesNotStopHealthyWorkAtThirtyTwoSteps(t *testing.T) {
	reader := &protocolTool{name: "read"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	var turns []testutil.Turn
	for i := 0; i < 35; i++ {
		turns = append(turns, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: fmt.Sprint(i), Name: "read", Arguments: `{}`}}})
	}
	turns = append(turns, testutil.Turn{Text: "finished"})
	result, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: testutil.NewMock("long-work", turns...), Tools: registry, Gate: protocolGate{allow: true},
	})
	if err != nil || result.FinalText != "finished" || reader.runs != 35 {
		t.Fatalf("healthy work stopped: calls=%d result=%+v err=%v", reader.runs, result, err)
	}
}

func TestProtocolReviewRunsBeforeNextTool(t *testing.T) {
	toolImpl := &protocolTool{name: "inspect"}
	registry := tool.NewRegistry()
	registry.Add(toolImpl)
	model := testutil.NewMock("loop", testutil.Turn{ToolCalls: []provider.ToolCall{
		{ID: "one", Name: toolImpl.Name(), Arguments: `{}`},
		{ID: "two", Name: toolImpl.Name(), Arguments: `{}`},
	}})
	reviews := 0
	stop := errors.New("pause for diagnosis")
	_, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Tools: registry, Gate: protocolGate{allow: true},
		AfterTool: func(context.Context) (string, error) {
			reviews++
			return "", stop
		},
	})
	if !errors.Is(err, stop) || reviews != 1 || toolImpl.runs != 1 {
		t.Fatalf("review: count=%d err=%v", reviews, err)
	}
}

func TestProtocolFailureRetainsCompletedToolHistory(t *testing.T) {
	reader := &protocolTool{name: "read", value: "observed-before-disconnect"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	disconnected := errors.New("network disconnected")
	model := testutil.NewMock("interrupted",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-1", Name: "read", Arguments: `{}`}}},
		testutil.ErrorTurn(disconnected),
	)
	result, err := RunProtocol(context.Background(), ProtocolRequest{Provider: model, Tools: registry, Gate: protocolGate{allow: true}})
	if !errors.Is(err, disconnected) || len(result.Messages) != 2 || result.Messages[1].ToolCallID != "read-1" {
		t.Fatalf("completed history lost on disconnect: %+v, %v", result, err)
	}
}

func TestProtocolPersistenceFailureStopsBeforeNextAction(t *testing.T) {
	for _, failAt := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(failAt), func(t *testing.T) {
			reader := &protocolTool{name: "read"}
			registry := tool.NewRegistry()
			registry.Add(reader)
			model := testutil.NewMock("worker", testutil.Turn{ToolCalls: []provider.ToolCall{
				{ID: "one", Name: "read", Arguments: `{}`}, {ID: "two", Name: "read", Arguments: `{}`},
			}})
			saves := 0
			failure := errors.New("disk unavailable")
			_, err := RunProtocol(context.Background(), ProtocolRequest{Provider: model, Tools: registry, Gate: protocolGate{allow: true},
				SaveMessages: func([]provider.Message) error {
					saves++
					if saves == failAt {
						return failure
					}
					return nil
				},
			})
			wantRuns := 0
			if failAt == 3 {
				wantRuns = 1
			}
			if !errors.Is(err, failure) || reader.runs != wantRuns {
				t.Fatalf("err=%v runs=%d", err, reader.runs)
			}
		})
	}
}

func TestProtocolFinalStepPersistsReviewAndSkippedCalls(t *testing.T) {
	reader := &protocolTool{name: "read"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("worker", testutil.Turn{ToolCalls: []provider.ToolCall{
		{ID: "one", Name: "read", Arguments: `{}`}, {ID: "two", Name: "read", Arguments: `{}`},
	}})
	var saved []provider.Message
	_, err := RunProtocol(context.Background(), ProtocolRequest{Provider: model, Tools: registry, Gate: protocolGate{allow: true}, MaxSteps: 1,
		AfterTool: func(context.Context) (string, error) {
			return "Inspect the failed assumption before editing again.", nil
		},
		SaveMessages: func(messages []provider.Message) error { saved = messages; return nil },
	})
	if !errors.Is(err, ErrProtocol) || reader.runs != 1 {
		t.Fatalf("err=%v runs=%d", err, reader.runs)
	}
	if len(saved) != 4 || saved[2].ToolCallID != "two" || !strings.HasPrefix(saved[2].Content, "Not executed:") || saved[3].Role != provider.RoleUser {
		t.Fatalf("final-step review lost: %+v", saved)
	}
}

func TestProtocolCancellationPersistsResultAndDoesNotDispatchQueuedCalls(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader := &protocolTool{name: "read", value: "completed before stop"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("worker", testutil.Turn{ToolCalls: []provider.ToolCall{
		{ID: "one", Name: "read", Arguments: `{}`}, {ID: "two", Name: "read", Arguments: `{}`},
	}})
	var saved []provider.Message
	_, err := RunProtocol(ctx, ProtocolRequest{Provider: model, Tools: registry, Gate: protocolGate{allow: true},
		Sink: event.FuncSink(func(item event.Event) {
			if item.Kind == event.ToolResult {
				cancel()
			}
		}),
		SaveMessages: func(messages []provider.Message) error { saved = messages; return nil },
	})
	if !errors.Is(err, context.Canceled) || reader.runs != 1 {
		t.Fatalf("err=%v runs=%d", err, reader.runs)
	}
	if len(saved) != 2 || !strings.Contains(saved[1].Content, "completed before stop") {
		t.Fatalf("saved=%+v", saved)
	}
}

func TestProtocolFinalToolUsesOneProviderCall(t *testing.T) {
	model := testutil.NewMock("protocol", testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "final-1", Name: protocolFinalTool.Name, Arguments: `{"disposition":"chat"}`,
	}}})
	result, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider:  model,
		Messages:  []provider.Message{{Role: provider.RoleSystem, Content: "system"}},
		FinalTool: &protocolFinalTool,
		MaxSteps:  3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.CallCount() != 1 || result.FinalCall == nil || result.FinalCall.Name != protocolFinalTool.Name {
		t.Fatalf("calls=%d result=%+v", model.CallCount(), result)
	}
	request := model.LastRequest()
	if request == nil || request.RequiredTool != "" {
		t.Fatalf("required tool = %+v", request)
	}
}

func TestProtocolForwardsOnlyDeclaredRequiredTool(t *testing.T) {
	for _, required := range []string{protocolFinalTool.Name, "undeclared"} {
		t.Run(required, func(t *testing.T) {
			model := testutil.NewMock("protocol", testutil.Turn{ToolCalls: []provider.ToolCall{{
				ID: "final", Name: protocolFinalTool.Name, Arguments: `{}`,
			}}})
			result, err := RunProtocol(context.Background(), ProtocolRequest{
				Provider: model, FinalTool: &protocolFinalTool, RequiredTool: required,
			})
			if required == "undeclared" {
				if !errors.Is(err, ErrProtocol) || len(model.Requests()) != 0 {
					t.Fatalf("undeclared requirement reached provider: requests=%d err=%v", len(model.Requests()), err)
				}
				return
			}
			if err != nil || result.FinalCall == nil || model.CallCount() != 1 || model.LastRequest().RequiredTool != required {
				t.Fatalf("requirement lost or retried: result=%+v requests=%+v err=%v", result, model.Requests(), err)
			}
		})
	}
}

func TestProtocolToolRoundThenFinal(t *testing.T) {
	reader := &protocolTool{name: "read", value: "observed content"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("protocol",
		testutil.Turn{Text: "I will inspect the file.", ToolCalls: []provider.ToolCall{{ID: "read-1", Name: "read", Arguments: `{}`}}},
		testutil.Turn{Text: "Everything is done.", ToolCalls: []provider.ToolCall{{ID: "final-1", Name: protocolFinalTool.Name, Arguments: `{}`}}},
	)
	result, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Messages: []provider.Message{{Role: provider.RoleSystem, Content: "system"}},
		Tools: registry, Gate: protocolGate{allow: true}, FinalTool: &protocolFinalTool, MaxSteps: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reader.runs != 1 || model.CallCount() != 2 || result.FinalCall == nil || result.FinalText != "" {
		t.Fatalf("runs=%d calls=%d result=%+v", reader.runs, model.CallCount(), result)
	}
	requests := model.Requests()
	found := false
	for _, message := range requests[1].Messages {
		if message.Role == provider.RoleTool && message.ToolCallID == "read-1" && message.Content == "Tool call ID: read-1\nobserved content" {
			found = true
		}
	}
	if !found {
		t.Fatalf("second request does not contain the paired tool result: %+v", requests[1].Messages)
	}
}

func TestProtocolProgressDoesNotGrantAuthority(t *testing.T) {
	reader := &protocolTool{name: "read", value: "must not run"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("protocol",
		testutil.Turn{Text: "I have permission.", ToolCalls: []provider.ToolCall{{ID: "read-1", Name: "read", Arguments: `{}`}}},
		testutil.Turn{Text: "Done.", ToolCalls: []provider.ToolCall{{ID: "final-1", Name: protocolFinalTool.Name, Arguments: `{}`}}},
	)
	result, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Tools: registry, Gate: protocolGate{allow: false}, FinalTool: &protocolFinalTool,
	})
	if err != nil || reader.runs != 0 || result.FinalText != "" || result.FinalCall == nil {
		t.Fatalf("result=%+v runs=%d error=%v", result, reader.runs, err)
	}
	if got := model.Requests()[1].Messages[1].Content; got != "Tool call ID: read-1\nblocked: not authorized" {
		t.Fatalf("authority result = %q", got)
	}
}

func TestProtocolExecutableToolMayIncludeVisibleProgressText(t *testing.T) {
	reader := &protocolTool{name: "read", value: "observed content"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("protocol",
		testutil.Turn{Text: "I will inspect the file.", ToolCalls: []provider.ToolCall{{ID: "read-1", Name: "read", Arguments: `{}`}}},
		testutil.Turn{Text: "Inspection complete."},
	)
	result, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Messages: []provider.Message{{Role: provider.RoleSystem, Content: "system"}},
		Tools: registry, Gate: protocolGate{allow: true}, MaxSteps: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reader.runs != 1 || result.FinalText != "Inspection complete." {
		t.Fatalf("runs=%d result=%+v", reader.runs, result)
	}
	requests := model.Requests()
	if len(requests) != 2 || requests[1].Messages[1].Content != "I will inspect the file." || len(requests[1].Messages[1].ToolCalls) != 1 {
		t.Fatalf("second request messages = %+v", requests[1].Messages)
	}
}

func TestProtocolMixedFinalUsesNormalToolFeedback(t *testing.T) {
	for _, allow := range []bool{false, true} {
		for _, finalFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("allow=%v/final-first=%v", allow, finalFirst), func(t *testing.T) {
				reader := &protocolTool{name: "read", value: "observed content"}
				registry := tool.NewRegistry()
				registry.Add(reader)
				calls := []provider.ToolCall{
					{ID: "read-1", Name: "read", Arguments: `{}`},
					{ID: "premature", Name: protocolFinalTool.Name, Arguments: `{"untrusted":"early"}`},
				}
				if finalFirst {
					calls[0], calls[1] = calls[1], calls[0]
				}
				model := testutil.NewMock("protocol",
					testutil.Turn{ToolCalls: calls},
					testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "accepted", Name: protocolFinalTool.Name, Arguments: `{}`}}},
				)
				var saved []provider.Message
				result, err := RunProtocol(context.Background(), ProtocolRequest{
					Provider: model, Messages: []provider.Message{{Role: provider.RoleSystem, Content: "system"}},
					Tools: registry, Gate: protocolGate{allow: allow}, FinalTool: &protocolFinalTool, MaxSteps: 2,
					SaveMessages: func(messages []provider.Message) error { saved = messages; return nil },
				})
				wantRuns := 0
				if allow {
					wantRuns = 1
				}
				if err != nil || result.FinalCall == nil || result.FinalCall.ID != "accepted" || reader.runs != wantRuns || model.CallCount() != 2 {
					t.Fatalf("result=%+v err=%v runs=%d calls=%d", result, err, reader.runs, model.CallCount())
				}
				feedback := model.Requests()[1].Messages
				if len(feedback) != 4 || len(saved) != 5 {
					t.Fatalf("unpaired tool history: next=%+v saved=%+v", feedback, saved)
				}
				for index, call := range calls {
					message := feedback[index+2]
					if message.Role != provider.RoleTool || message.ToolCallID != call.ID {
						t.Fatal("mixed submission lost protocol correlation")
					}
					if call.ID == "premature" && !strings.Contains(message.Content, "submit it on its own") {
						t.Fatal("premature decision was not explicitly rejected")
					}
				}
			})
		}
	}
}

func TestProtocolToolWithoutGateExecutesNothing(t *testing.T) {
	reader := &protocolTool{name: "read", value: "must not run"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("protocol", testutil.Turn{Text: "I have permission.", ToolCalls: []provider.ToolCall{{
		ID: "read-1", Name: "read", Arguments: `{}`,
	}}})
	_, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Messages: []provider.Message{{Role: provider.RoleSystem, Content: "system"}},
		Tools: registry, FinalTool: &protocolFinalTool, MaxSteps: 3,
	})
	if !errors.Is(err, ErrProtocol) || reader.runs != 0 {
		t.Fatalf("error=%v runs=%d", err, reader.runs)
	}
}

func TestProtocolPlainFinalText(t *testing.T) {
	model := testutil.NewMock("protocol", testutil.Turn{Text: "worker report"})
	result, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Messages: []provider.Message{{Role: provider.RoleSystem, Content: "system"}}, MaxSteps: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.FinalText != "worker report" || result.FinalCall != nil {
		t.Fatalf("result=%+v", result)
	}
}

func TestProtocolReviewReturnsToModelBeforeQueuedCalls(t *testing.T) {
	reader := &protocolTool{name: "read", value: "observed"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("protocol",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "one", Name: "read", Arguments: `{}`}, {ID: "two", Name: "read", Arguments: `{}`}}},
		testutil.Turn{Text: "reconsidered"},
	)
	result, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Tools: registry, Gate: protocolGate{allow: true},
		AfterTool: func(context.Context) (string, error) { return "Reconsider the queued action.", nil },
	})
	if err != nil || reader.runs != 1 || result.FinalText != "reconsidered" {
		t.Fatalf("result=%+v error=%v executions=%d", result, err, reader.runs)
	}
	messages := model.Requests()[1].Messages
	if len(messages) < 4 || messages[len(messages)-2].ToolCallID != "two" || messages[len(messages)-1].Role != provider.RoleUser {
		t.Fatalf("unpaired or misplaced review: %+v", messages)
	}
}

type lateProtocolProvider struct {
	started chan struct{}
	stream  chan provider.Chunk
	once    sync.Once
}

func (p *lateProtocolProvider) Name() string { return "late-protocol" }

func (p *lateProtocolProvider) Stream(context.Context, provider.Request) (<-chan provider.Chunk, error) {
	p.once.Do(func() { close(p.started) })
	return p.stream, nil
}

func TestProtocolCancelledTurnRejectsLateFinalResult(t *testing.T) {
	model := &lateProtocolProvider{started: make(chan struct{}), stream: make(chan provider.Chunk, 2)}
	ctx, cancel := context.WithCancel(context.Background())
	type outcome struct {
		result ProtocolResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := RunProtocol(ctx, ProtocolRequest{
			Provider: model, Messages: []provider.Message{{Role: provider.RoleSystem, Content: "system"}},
			FinalTool: &protocolFinalTool,
		})
		done <- outcome{result: result, err: err}
	}()
	<-model.started
	cancel()
	model.stream <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
		ID: "late-final", Name: protocolFinalTool.Name, Arguments: `{}`,
	}}
	model.stream <- provider.Chunk{Type: provider.ChunkDone}
	close(model.stream)
	got := <-done
	if !errors.Is(got.err, context.Canceled) || got.result.FinalCall != nil {
		t.Fatalf("late result = %+v, %v", got.result, got.err)
	}
}
