package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/event"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

func TestProtocolAbnormalTerminationDoesNotCommitOrDispatch(t *testing.T) {
	for _, reason := range []string{"length", "content_filter", "repetition_truncation", "client_reasoning_limit", "incomplete"} {
		for _, response := range []string{"text", "tool", "final"} {
			t.Run(reason+"/"+response, func(t *testing.T) {
				reader := &protocolTool{name: "read", value: "retained observation"}
				registry := tool.NewRegistry()
				registry.Add(reader)
				turn := testutil.Turn{Text: "partial reply", Usage: &provider.Usage{FinishReason: reason, TotalTokens: 17}}
				if response != "text" {
					name := reader.Name()
					if response == "final" {
						name = protocolFinalTool.Name
					}
					turn.ToolCalls = []provider.ToolCall{{ID: "incomplete-response", Name: name, Arguments: `{}`}}
				}
				model := testutil.NewMock("termination",
					testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "first-read", Name: reader.Name(), Arguments: `{}`}}}, turn,
				)
				var saved []provider.Message
				var usages []provider.Usage
				dispatches := 0
				result, err := RunProtocol(context.Background(), ProtocolRequest{
					Provider: model, Tools: registry, Gate: protocolGate{allow: true}, FinalTool: &protocolFinalTool,
					SaveMessages: func(messages []provider.Message) error { saved = messages; return nil },
					Sink: event.FuncSink(func(item event.Event) {
						if item.Kind == event.Usage && item.Usage != nil {
							usages = append(usages, *item.Usage)
						}
						if item.Kind == event.ToolDispatch {
							dispatches++
						}
					}),
				})
				if !errors.Is(err, ErrProtocol) || !strings.Contains(err.Error(), reason) || result.FinalCall != nil || result.FinalText != "" {
					t.Fatalf("abnormal response accepted or cause lost: result=%+v error=%v", result, err)
				}
				if reader.runs != 1 || dispatches != 1 || model.CallCount() != 2 {
					t.Fatalf("abnormal response dispatched or retried: runs=%d dispatches=%d calls=%d", reader.runs, dispatches, model.CallCount())
				}
				if len(result.Messages) != 2 || len(saved) != 2 || saved[1].ToolCallID != "first-read" || !strings.Contains(saved[1].Content, reader.value) {
					t.Fatalf("completed history lost or incomplete response committed: %+v / %+v", result.Messages, saved)
				}
				if len(usages) != 1 || usages[0].FinishReason != reason || usages[0].TotalTokens != 17 {
					t.Fatalf("termination usage lost: %+v", usages)
				}
			})
		}
	}
}

func TestProtocolNormalTerminationRemainsAccepted(t *testing.T) {
	for _, reason := range []string{"", "stop", "tool_calls"} {
		t.Run(reason, func(t *testing.T) {
			model := testutil.NewMock("complete", testutil.Turn{
				ToolCalls: []provider.ToolCall{{ID: "final", Name: protocolFinalTool.Name, Arguments: `{}`}},
				Usage:     &provider.Usage{FinishReason: reason},
			})
			result, err := RunProtocol(context.Background(), ProtocolRequest{Provider: model, FinalTool: &protocolFinalTool})
			if err != nil || result.FinalCall == nil || model.CallCount() != 1 {
				t.Fatalf("normal or unspecified termination rejected: %+v, %v", result, err)
			}
		})
	}
}
