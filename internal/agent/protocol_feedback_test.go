package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/event"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

type feedbackGate struct {
	names []string
	err   error
	check func(string) (bool, string, error)
}

func (g *feedbackGate) Check(_ context.Context, name string, _ json.RawMessage, _ bool) (bool, string, error) {
	g.names = append(g.names, name)
	if g.check != nil {
		return g.check(name)
	}
	return true, "", g.err
}

func TestProtocolReviewPrecedesAuthorityForRemainingCalls(t *testing.T) {
	reader := &protocolTool{name: "read"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	gate := &feedbackGate{}
	model := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{
			{ID: "first", Name: "read", Arguments: `{}`},
			{ID: "obsolete", Name: "read", Arguments: `{}`},
		}},
		testutil.Turn{Text: "Reconsidered the next action."},
	)
	_, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Tools: registry, Gate: gate,
		AfterTool: func(context.Context) (string, error) { return "Inspect the assumption before continuing.", nil },
	})
	if err != nil || reader.runs != 1 || len(gate.names) != 1 {
		t.Fatalf("reviewed-away actions were sent for permission: runs=%d checks=%v err=%v", reader.runs, gate.names, err)
	}
}

func TestProtocolChecksAuthorityAtEachDispatch(t *testing.T) {
	reader := &protocolTool{name: "read"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	gate := &feedbackGate{check: func(string) (bool, string, error) {
		return reader.runs == 0, "scope changed after the first operation", nil
	}}
	model := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{
			{ID: "first", Name: "read", Arguments: `{}`},
			{ID: "second", Name: "read", Arguments: `{}`},
		}},
		testutil.Turn{Text: "Only the first operation was authorized."},
	)
	_, err := RunProtocol(context.Background(), ProtocolRequest{Provider: model, Tools: registry, Gate: gate})
	if err != nil || reader.runs != 1 || len(gate.names) != 2 {
		t.Fatalf("batch used stale permission: runs=%d checks=%v err=%v", reader.runs, gate.names, err)
	}
}

func TestProtocolCancellationDuringApprovalDoesNotDispatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader := &protocolTool{name: "read"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	gate := &feedbackGate{check: func(string) (bool, string, error) {
		cancel()
		return true, "", nil
	}}
	model := testutil.NewMock("worker", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "cancelled", Name: "read", Arguments: `{}`}}})
	_, err := RunProtocol(ctx, ProtocolRequest{Provider: model, Tools: registry, Gate: gate})
	if !errors.Is(err, context.Canceled) || reader.runs != 0 {
		t.Fatalf("cancelled approval dispatched a tool: runs=%d err=%v", reader.runs, err)
	}
}

func TestProtocolUnknownToolReturnsFeedbackWithoutGrantingCapability(t *testing.T) {
	reader := &protocolTool{name: "read", value: "actual file contents"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	gate := &feedbackGate{}
	model := testutil.NewMock("correcting-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "unavailable", Name: "invented_tool", Arguments: `{}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "available", Name: "read", Arguments: `{}`}}},
		testutil.Turn{Text: "Read the file using an available tool."},
	)
	var events []event.Event
	var saved []provider.Message
	result, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Tools: registry, Gate: gate,
		Sink:         event.FuncSink(func(e event.Event) { events = append(events, e) }),
		SaveMessages: func(messages []provider.Message) error { saved = messages; return nil },
	})
	if err != nil || model.CallCount() != 3 || reader.runs != 1 || result.FinalText == "" {
		t.Fatalf("ordinary correction aborted: calls=%d runs=%d result=%+v err=%v", model.CallCount(), reader.runs, result, err)
	}
	if len(gate.names) != 1 || gate.names[0] != "read" {
		t.Fatalf("unknown tool reached authority or known tool bypassed it: %v", gate.names)
	}
	want := `tool "invented_tool" is not registered`
	if got := model.Requests()[1].Messages[1]; got.ToolCallID != "unavailable" || !strings.Contains(got.Content, want) {
		t.Fatalf("model did not receive correlated failure: %+v", got)
	}
	if len(saved) != 5 || saved[1].ToolCallID != "unavailable" || !strings.Contains(saved[1].Content, want) {
		t.Fatalf("failure was lost from persisted work: %+v", saved)
	}
	found := false
	for _, e := range events {
		if e.Kind == event.ToolResult && e.Tool.ID == "unavailable" {
			found = strings.Contains(e.Tool.Err, want)
		}
	}
	if !found {
		t.Fatal("unavailable call was not reported as failed evidence")
	}
}

type failingOutputTool struct{ protocolTool }

func (t *failingOutputTool) Execute(context.Context, json.RawMessage) (string, error) {
	t.runs++
	return t.value, errors.New("input record is invalid")
}

func TestProtocolReturnsFailureAlongsidePartialOutput(t *testing.T) {
	check := &failingOutputTool{protocolTool{name: "check", value: "processed the first two records"}}
	registry := tool.NewRegistry()
	registry.Add(check)
	model := testutil.NewMock("checking-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "check-1", Name: "check", Arguments: `{}`}}},
		testutil.Turn{Text: "The check failed after two records."},
	)
	var observed event.Tool
	_, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Tools: registry, Gate: protocolGate{allow: true},
		Sink: event.FuncSink(func(e event.Event) {
			if e.Kind == event.ToolResult {
				observed = e.Tool
			}
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := model.Requests()[1].Messages[1].Content
	if !strings.Contains(got, check.value) || !strings.Contains(got, "input record is invalid") {
		t.Fatalf("partial output hid the error from the model: %q", got)
	}
	if observed.Output != check.value || observed.Err != "input record is invalid" {
		t.Fatalf("fact channels were rewritten: %+v", observed)
	}
}

func TestProtocolAuthorityFailureStillStopsDispatch(t *testing.T) {
	reader := &protocolTool{name: "read"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	failure := errors.New("authority store unavailable")
	model := testutil.NewMock("worker", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-1", Name: "read", Arguments: `{}`}}})
	_, err := RunProtocol(context.Background(), ProtocolRequest{Provider: model, Tools: registry, Gate: &feedbackGate{err: failure}})
	if !errors.Is(err, failure) || reader.runs != 0 || model.CallCount() != 1 {
		t.Fatalf("authority failure was treated as executable permission: runs=%d calls=%d err=%v", reader.runs, model.CallCount(), err)
	}
}
