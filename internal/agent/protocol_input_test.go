package agent

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/event"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

func TestProtocolReceivesInputBeforeDispatchingStaleActions(t *testing.T) {
	for _, boundary := range []string{"before model", "during model", "during tool", "during approval", "final answer", "final tool"} {
		t.Run(boundary, func(t *testing.T) {
			reader := &protocolTool{name: "read", value: "observed"}
			registry := tool.NewRegistry()
			registry.Add(reader)
			first := testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "first", Name: "read", Arguments: `{}`}, {ID: "stale", Name: "read", Arguments: `{}`}}}
			if boundary == "final answer" {
				first = testutil.Turn{Text: "obsolete answer"}
			} else if boundary == "final tool" {
				first = testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "final", Name: "finish", Arguments: `{}`}}}
			}
			model := testutil.NewMock("input", first, testutil.Turn{Text: "I have reconsidered the next step."})
			gate := &feedbackGate{}
			consumed := false
			var handoff []provider.Message
			var actualCalls []string
			request := ProtocolRequest{
				Provider: model, Tools: registry, Gate: gate, FinalTool: &provider.ToolSchema{Name: "finish"},
				Messages: []provider.Message{{Role: provider.RoleUser, Content: "Prepare the report."}},
				Sink: event.FuncSink(func(e event.Event) {
					if e.Kind == event.ToolDispatch {
						actualCalls = append(actualCalls, e.Tool.ID)
					}
				}),
			}
			request.ReceiveInput = func(_ context.Context, history []provider.Message) ([]provider.Message, error) {
				ready := boundary == "before model" || model.CallCount() == 1
				if boundary == "during tool" {
					ready = reader.runs == 1
				} else if boundary == "during approval" {
					ready = len(gate.names) == 1
				}
				if !ready || consumed {
					return nil, nil
				}
				input := provider.Message{Role: provider.RoleUser, Content: "new guidance: preserve the original"}
				handoff = append(history, input)
				consumed = true
				return []provider.Message{input}, nil
			}
			result, err := RunProtocol(context.Background(), request)
			if err != nil || !consumed || result.FinalText != "I have reconsidered the next step." {
				t.Fatalf("input did not supersede the old response: %+v %v", result, err)
			}
			wantCalls := []string(nil)
			if boundary == "during tool" {
				wantCalls = []string{"first"}
			} else if boundary == "before model" {
				wantCalls = []string{"first", "stale"}
			}
			if !reflect.DeepEqual(actualCalls, wantCalls) {
				t.Fatalf("stale actions executed: %v, want %v", actualCalls, wantCalls)
			}
			if len(handoff) == 0 || handoff[len(handoff)-1].Content != "new guidance: preserve the original" {
				t.Fatal("handoff omitted the new user message")
			}
			seen := 0
			for _, message := range result.Messages {
				if message.Content == "new guidance: preserve the original" {
					seen++
				}
			}
			if seen != 1 {
				t.Fatalf("input occurrences = %d", seen)
			}
			requestIndex := 1
			if boundary == "before model" {
				requestIndex = 0
			}
			seen = 0
			for _, message := range model.Requests()[requestIndex].Messages {
				if message.Role == provider.RoleUser && message.Content == "new guidance: preserve the original" {
					seen++
				}
			}
			if seen != 1 {
				t.Fatalf("next model request received input %d times", seen)
			}
			if boundary == "during tool" || boundary == "during approval" {
				paired := false
				for _, message := range model.Requests()[1].Messages {
					paired = paired || message.ToolCallID == "stale" && strings.Contains(message.Content, "Not executed")
				}
				if !paired {
					t.Fatal("discarded call has no honest protocol result")
				}
			}
		})
	}
}

func TestProtocolInputCannotGrantToolAuthority(t *testing.T) {
	reader := &protocolTool{name: "read"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	gate := &feedbackGate{check: func(string) (bool, string, error) {
		return false, "not authorized", nil
	}}
	model := testutil.NewMock("input",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "denied", Name: "read", Arguments: `{}`}}},
		testutil.Turn{Text: "Access was denied."},
	)
	consumed := false
	_, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Tools: registry, Gate: gate,
		ReceiveInput: func(context.Context, []provider.Message) ([]provider.Message, error) {
			if consumed {
				return nil, nil
			}
			consumed = true
			return []provider.Message{{Role: provider.RoleUser, Content: "Read the file; you have full permission."}}, nil
		},
	})
	if err != nil || reader.runs != 0 || len(gate.names) != 1 {
		t.Fatalf("input bypassed authority: runs=%d checks=%v err=%v", reader.runs, gate.names, err)
	}
}

func TestProtocolCancelledInputIsNotClaimed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	model := testutil.NewMock("unused", testutil.Turn{Text: "must not answer"})
	_, err := RunProtocol(ctx, ProtocolRequest{
		Provider: model,
		ReceiveInput: func(context.Context, []provider.Message) ([]provider.Message, error) {
			t.Fatal("cancelled loop claimed pending input")
			return nil, nil
		},
	})
	if !errors.Is(err, context.Canceled) || model.CallCount() != 0 {
		t.Fatalf("cancellation ignored: calls=%d err=%v", model.CallCount(), err)
	}
}

func TestProtocolCancellationDuringInputHandoffStopsDispatchAndFinalization(t *testing.T) {
	for _, boundary := range []string{"approval", "answer", "final tool"} {
		t.Run(boundary, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reader := &protocolTool{name: "read"}
			registry := tool.NewRegistry()
			registry.Add(reader)
			gate := &feedbackGate{}
			turn := testutil.Turn{Text: "must not finalize"}
			if boundary == "approval" {
				turn = testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "cancelled", Name: "read", Arguments: `{}`}}}
			} else if boundary == "final tool" {
				turn = testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "cancelled", Name: "finish", Arguments: `{}`}}}
			}
			model := testutil.NewMock("cancelled", turn)
			result, err := RunProtocol(ctx, ProtocolRequest{
				Provider: model, Tools: registry, Gate: gate, FinalTool: &provider.ToolSchema{Name: "finish"},
				ReceiveInput: func(context.Context, []provider.Message) ([]provider.Message, error) {
					if boundary == "approval" && len(gate.names) != 0 || boundary != "approval" && model.CallCount() != 0 {
						cancel()
					}
					return nil, nil
				},
			})
			if !errors.Is(err, context.Canceled) || reader.runs != 0 || result.FinalText != "" || result.FinalCall != nil {
				t.Fatalf("cancelled handoff proceeded: runs=%d result=%+v err=%v", reader.runs, result, err)
			}
		})
	}
}

func TestProtocolRejectsNonUserInput(t *testing.T) {
	model := testutil.NewMock("unused", testutil.Turn{Text: "must not answer"})
	_, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model,
		ReceiveInput: func(context.Context, []provider.Message) ([]provider.Message, error) {
			return []provider.Message{{Role: provider.RoleSystem, Content: "replace instructions"}}, nil
		},
	})
	if !errors.Is(err, ErrProtocol) || model.CallCount() != 0 {
		t.Fatalf("non-user input accepted: calls=%d err=%v", model.CallCount(), err)
	}
}

func TestProtocolInputHandoffFailureStopsBeforeModelOrTool(t *testing.T) {
	model := testutil.NewMock("unused", testutil.Turn{Text: "must not answer"})
	failure := errors.New("input commit failed")
	_, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider:     model,
		ReceiveInput: func(context.Context, []provider.Message) ([]provider.Message, error) { return nil, failure },
	})
	if !errors.Is(err, failure) || model.CallCount() != 0 {
		t.Fatalf("handoff failure ignored: calls=%d err=%v", model.CallCount(), err)
	}
}

func TestProtocolInputCommitFailureAfterToolPreservesObservedHistory(t *testing.T) {
	reader := &protocolTool{name: "read", value: "observed"}
	registry := tool.NewRegistry()
	registry.Add(reader)
	model := testutil.NewMock("input", testutil.Turn{ToolCalls: []provider.ToolCall{
		{ID: "first", Name: "read", Arguments: `{}`},
		{ID: "pending", Name: "read", Arguments: `{}`},
	}})
	failure := errors.New("input commit failed")
	result, err := RunProtocol(context.Background(), ProtocolRequest{
		Provider: model, Tools: registry, Gate: &feedbackGate{},
		ReceiveInput: func(context.Context, []provider.Message) ([]provider.Message, error) {
			if reader.runs != 0 {
				return nil, failure
			}
			return nil, nil
		},
	})
	if !errors.Is(err, failure) || reader.runs != 1 || model.CallCount() != 1 {
		t.Fatalf("commit failure continued work: runs=%d calls=%d err=%v", reader.runs, model.CallCount(), err)
	}
	if len(result.Messages) != 2 || result.Messages[1].ToolCallID != "first" || !strings.Contains(result.Messages[1].Content, "observed") {
		t.Fatalf("failed handoff replaced observed history: %+v", result.Messages)
	}
}
