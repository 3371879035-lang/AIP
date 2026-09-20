package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"reasonix/internal/event"
	"reasonix/internal/nilutil"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

var ErrProtocol = errors.New("invalid model-tool protocol")

// ProtocolRequest describes the model/tool protocol mechanics shared by AIP
// Interaction and Execution. It carries no Run, Authority issuer, acceptance,
// delivery, recovery, or user-facing product state.
type ProtocolRequest struct {
	Provider  provider.Provider
	Messages  []provider.Message
	Tools     *tool.Registry
	Gate      Gate
	Sink      event.Sink
	FinalTool *provider.ToolSchema
	MaxSteps  int
}

type ProtocolResult struct {
	Messages  []provider.Message
	FinalText string
	FinalCall *provider.ToolCall
}

type protocolTurn struct {
	text      string
	reasoning string
	signature string
	calls     []provider.ToolCall
	usage     *provider.Usage
}

type protocolCall struct {
	call    provider.ToolCall
	visible tool.Tool
	allowed bool
	blocked string
}

// RunProtocol performs only provider streaming, tool-call pairing, gating and
// tool execution. A final answer or final tool call ends this protocol; it does
// not imply that any AIP Run or delivery is complete.
func RunProtocol(ctx context.Context, request ProtocolRequest) (ProtocolResult, error) {
	if nilutil.IsNil(request.Provider) {
		return ProtocolResult{}, fmt.Errorf("%w: provider is required", ErrProtocol)
	}
	if request.MaxSteps <= 0 {
		request.MaxSteps = 32
	}
	messages := append([]provider.Message(nil), request.Messages...)
	for step := 0; step < request.MaxSteps; step++ {
		turn, err := collectProtocolTurn(ctx, request, messages)
		if err != nil {
			return ProtocolResult{}, err
		}
		assistant := provider.Message{
			Role: provider.RoleAssistant, Content: turn.text,
			ReasoningContent: turn.reasoning, ReasoningSignature: turn.signature,
			ToolCalls: append([]provider.ToolCall(nil), turn.calls...),
		}
		messages = append(messages, assistant)
		if len(turn.calls) == 0 {
			if request.FinalTool != nil {
				return ProtocolResult{}, fmt.Errorf("%w: model returned text instead of %s", ErrProtocol, request.FinalTool.Name)
			}
			emitProtocol(request.Sink, event.Event{Kind: event.Message, Text: turn.text, Reasoning: turn.reasoning})
			return ProtocolResult{Messages: messages, FinalText: turn.text}, nil
		}
		if request.FinalTool != nil && strings.TrimSpace(turn.text) != "" {
			return ProtocolResult{}, fmt.Errorf("%w: model mixed visible text with tool calls", ErrProtocol)
		}
		if final := protocolFinalCall(request.FinalTool, turn.calls); final != nil {
			if len(turn.calls) != 1 {
				return ProtocolResult{}, fmt.Errorf("%w: final tool call was mixed with executable tools", ErrProtocol)
			}
			copyCall := *final
			return ProtocolResult{Messages: messages, FinalCall: &copyCall}, nil
		}
		prepared, err := prepareProtocolCalls(ctx, request, turn.calls)
		if err != nil {
			return ProtocolResult{}, err
		}
		for _, item := range prepared {
			output, images, callErr := executeProtocolCall(ctx, request.Sink, item)
			messages = append(messages, provider.Message{
				Role: provider.RoleTool, Content: output, Images: images,
				ToolCallID: item.call.ID, Name: item.call.Name,
			})
			if callErr != nil && ctx.Err() != nil {
				return ProtocolResult{}, ctx.Err()
			}
		}
	}
	return ProtocolResult{}, fmt.Errorf("%w: model exceeded %d protocol steps", ErrProtocol, request.MaxSteps)
}

func collectProtocolTurn(ctx context.Context, request ProtocolRequest, messages []provider.Message) (protocolTurn, error) {
	schemas := []provider.ToolSchema(nil)
	if request.Tools != nil {
		schemas = request.Tools.Schemas()
	}
	if request.FinalTool != nil {
		schemas = append(schemas, *request.FinalTool)
	}
	required := ""
	if request.FinalTool != nil && (request.Tools == nil || request.Tools.Len() == 0) {
		required = request.FinalTool.Name
	}
	transport := provider.Request{Messages: provider.ModelMessages(messages), Tools: schemas, RequiredTool: required}
	if err := provider.ValidateRequiredTool(transport); err != nil {
		return protocolTurn{}, fmt.Errorf("%w: %v", ErrProtocol, err)
	}
	stream, err := request.Provider.Stream(ctx, transport)
	if err != nil {
		return protocolTurn{}, err
	}
	var result protocolTurn
	var text, reasoning strings.Builder
	done := false
	for chunk := range stream {
		if done {
			return protocolTurn{}, fmt.Errorf("%w: provider emitted data after completion", ErrProtocol)
		}
		switch chunk.Type {
		case provider.ChunkReasoning:
			reasoning.WriteString(chunk.Text)
			if chunk.Signature != "" {
				result.signature = chunk.Signature
			}
			emitProtocol(request.Sink, event.Event{Kind: event.Reasoning, Text: chunk.Text})
		case provider.ChunkText:
			text.WriteString(chunk.Text)
			emitProtocol(request.Sink, event.Event{Kind: event.Text, Text: chunk.Text})
		case provider.ChunkToolCall:
			if chunk.ToolCall == nil {
				return protocolTurn{}, fmt.Errorf("%w: completed tool event has no call", ErrProtocol)
			}
			result.calls = append(result.calls, *chunk.ToolCall)
		case provider.ChunkUsage:
			result.usage = chunk.Usage
		case provider.ChunkDone:
			done = true
		case provider.ChunkError:
			if chunk.Err != nil {
				return protocolTurn{}, chunk.Err
			}
			return protocolTurn{}, fmt.Errorf("provider stream failed without an error detail")
		}
	}
	if err := ctx.Err(); err != nil {
		return protocolTurn{}, err
	}
	if !done {
		return protocolTurn{}, fmt.Errorf("%w: provider stream ended without completion", ErrProtocol)
	}
	result.text = text.String()
	result.reasoning = reasoning.String()
	if result.usage != nil {
		emitProtocol(request.Sink, event.Event{Kind: event.Usage, Usage: result.usage})
	}
	return result, nil
}

func protocolFinalCall(schema *provider.ToolSchema, calls []provider.ToolCall) *provider.ToolCall {
	if schema == nil {
		return nil
	}
	for index := range calls {
		if calls[index].Name == schema.Name {
			return &calls[index]
		}
	}
	return nil
}

func prepareProtocolCalls(ctx context.Context, request ProtocolRequest, calls []provider.ToolCall) ([]protocolCall, error) {
	if request.Tools == nil {
		return nil, fmt.Errorf("%w: executable tools were returned without a registry", ErrProtocol)
	}
	if nilutil.IsNil(request.Gate) {
		return nil, fmt.Errorf("%w: executable tools were returned without an authority gate", ErrProtocol)
	}
	prepared := make([]protocolCall, 0, len(calls))
	for _, call := range calls {
		visible, exists := request.Tools.Get(call.Name)
		if !exists || visible == nil {
			return nil, fmt.Errorf("%w: tool %q is not registered", ErrProtocol, call.Name)
		}
		allowed, reason, err := request.Gate.Check(ctx, call.Name, jsonRaw(call.Arguments), visible.ReadOnly())
		if err != nil {
			return nil, err
		}
		prepared = append(prepared, protocolCall{
			call: call, visible: visible, allowed: allowed, blocked: strings.TrimSpace(reason),
		})
	}
	return prepared, nil
}

func executeProtocolCall(ctx context.Context, sink event.Sink, item protocolCall) (string, []string, error) {
	emitProtocol(sink, event.Event{Kind: event.ToolDispatch, Tool: event.Tool{
		ID: item.call.ID, Name: item.call.Name, Args: item.call.Arguments, ReadOnly: item.visible.ReadOnly(),
	}})
	if !item.allowed {
		output := "blocked: " + item.blocked
		if item.blocked == "" {
			output = "blocked by current Authority"
		}
		emitProtocol(sink, event.Event{Kind: event.ToolResult, Tool: event.Tool{
			ID: item.call.ID, Name: item.call.Name, Output: output, Err: output, ReadOnly: item.visible.ReadOnly(),
		}})
		return output, nil, errors.New(output)
	}
	var output string
	var images []string
	var err error
	if imageTool, ok := item.visible.(tool.ImageTool); ok {
		output, images, err = imageTool.ExecuteWithImages(ctx, jsonRaw(item.call.Arguments))
	} else {
		output, err = item.visible.Execute(ctx, jsonRaw(item.call.Arguments))
	}
	modelOutput, truncationNotice := truncateToolOutput(output)
	errText := ""
	exitObserved := false
	if err != nil {
		errText = err.Error()
		var exitErr *exec.ExitError
		exitObserved = errors.As(err, &exitErr)
		if strings.TrimSpace(modelOutput) == "" {
			modelOutput = "error: " + errText
		}
	}
	emitProtocol(sink, event.Event{Kind: event.ToolResult, Tool: event.Tool{
		ID: item.call.ID, Name: item.call.Name, Output: modelOutput, Err: errText,
		ReadOnly: item.visible.ReadOnly(), Truncated: truncationNotice != "", ExitObserved: exitObserved,
	}})
	return modelOutput, append([]string(nil), images...), err
}

func jsonRaw(value string) []byte {
	return []byte(value)
}

func emitProtocol(sink event.Sink, item event.Event) {
	if !nilutil.IsNil(sink) {
		sink.Emit(item)
	}
}
