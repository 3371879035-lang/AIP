package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"reasonix/internal/agent/testutil"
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
	if request == nil || request.RequiredTool != protocolFinalTool.Name {
		t.Fatalf("required tool = %+v", request)
	}
}

func TestProtocolToolRoundThenFinal(t *testing.T) {
	reader := &protocolTool{name: "read", value: "observed content"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("protocol",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-1", Name: "read", Arguments: `{}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "final-1", Name: protocolFinalTool.Name, Arguments: `{}`}}},
	)
	result, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Messages: []provider.Message{{Role: provider.RoleSystem, Content: "system"}},
		Tools: registry, Gate: protocolGate{allow: true}, FinalTool: &protocolFinalTool, MaxSteps: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reader.runs != 1 || model.CallCount() != 2 || result.FinalCall == nil {
		t.Fatalf("runs=%d calls=%d result=%+v", reader.runs, model.CallCount(), result)
	}
	requests := model.Requests()
	found := false
	for _, message := range requests[1].Messages {
		if message.Role == provider.RoleTool && message.ToolCallID == "read-1" && message.Content == "observed content" {
			found = true
		}
	}
	if !found {
		t.Fatalf("second request does not contain the paired tool result: %+v", requests[1].Messages)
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

func TestProtocolMixedFinalBatchExecutesNothing(t *testing.T) {
	reader := &protocolTool{name: "read", value: "must not run"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("protocol", testutil.Turn{ToolCalls: []provider.ToolCall{
		{ID: "read-1", Name: "read", Arguments: `{}`},
		{ID: "final-1", Name: protocolFinalTool.Name, Arguments: `{}`},
	}})
	_, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Messages: []provider.Message{{Role: provider.RoleSystem, Content: "system"}},
		Tools: registry, Gate: protocolGate{allow: true}, FinalTool: &protocolFinalTool, MaxSteps: 3,
	})
	if !errors.Is(err, ErrProtocol) || reader.runs != 0 {
		t.Fatalf("error=%v runs=%d", err, reader.runs)
	}
}

func TestProtocolToolWithoutGateExecutesNothing(t *testing.T) {
	reader := &protocolTool{name: "read", value: "must not run"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("protocol", testutil.Turn{ToolCalls: []provider.ToolCall{{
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
