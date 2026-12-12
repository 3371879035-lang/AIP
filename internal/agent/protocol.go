package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"reasonix/internal/event"
	"reasonix/internal/nilutil"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

var ErrProtocol = errors.New("invalid model-tool protocol")

type privateTextFilterKey struct{}

// WithPrivateTextFilter binds the caller's private values to this conversation
// only. The model provider and tool implementations need no access to them.
func WithPrivateTextFilter(ctx context.Context, filter func(string) string) context.Context {
	return context.WithValue(ctx, privateTextFilterKey{}, filter)
}

func filterPrivateText(ctx context.Context, text string) string {
	if filter, _ := ctx.Value(privateTextFilterKey{}).(func(string) string); filter != nil {
		return filter(text)
	}
	return text
}

// ProtocolRequest describes the model/tool protocol mechanics shared by AIP
// Interaction and Execution. It carries no Run, Authority issuer, acceptance,
// delivery, recovery, or user-facing product state.
type ProtocolRequest struct {
	Provider provider.Provider
	Messages []provider.Message
	// ContextData is a caller-owned current view, not conversation history.
	// It is user-level data, placed after a closed reply when work resumes.
	// It is neither saved nor summarized.
	ContextData string
	Tools       *tool.Registry
	Gate        Gate
	Sink        event.Sink
	FinalTool   *provider.ToolSchema
	// ValidateFinal belongs to the caller; errors use ordinary tool feedback.
	ValidateFinal func(provider.ToolCall) error
	// RequiredTool forwards an explicit structured-response requirement, not authority.
	RequiredTool string
	// MaxSteps is an optional caller budget; zero runs until response or cancellation.
	MaxSteps int
	// AfterTool observes facts before the next call, without owning tool policy.
	AfterTool func(context.Context) (string, error)
	// ReceiveInput commits queued user input with the supplied history before
	// acknowledging it. It returns only the appended user messages, or nil.
	// The conversation owner supplies persistence and queue identity; this
	// loop owns neither. Supplied history may include cancelled tool calls.
	ReceiveInput func(context.Context, []provider.Message) ([]provider.Message, error)
	// SaveMessages persists protocol history, not task state or verification.
	SaveMessages      func([]provider.Message) error
	ContextArchiveDir string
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
func RunProtocol(ctx context.Context, request ProtocolRequest) (result ProtocolResult, resultErr error) {
	if nilutil.IsNil(request.Provider) {
		return ProtocolResult{}, fmt.Errorf("%w: provider is required", ErrProtocol)
	}
	messages := append([]provider.Message(nil), request.Messages...)
	// Restored conversations and input documents can predate the current turn.
	request.ContextData = filterPrivateText(ctx, request.ContextData)
	for i := range messages {
		messages[i].Content = filterPrivateText(ctx, messages[i].Content)
	}
	defer func() { result.Messages = messages }()
	save := func() error {
		if request.SaveMessages == nil {
			return nil
		}
		if err := request.SaveMessages(append([]provider.Message(nil), messages...)); err != nil {
			return fmt.Errorf("persist execution context: %w", err)
		}
		return nil
	}
	receiveInput := func(pending []provider.ToolCall) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if request.ReceiveInput == nil {
			return false, nil
		}
		history := append([]provider.Message(nil), messages...)
		for _, call := range pending {
			history = append(history, provider.Message{Role: provider.RoleTool, ToolCallID: call.ID, Name: call.Name,
				Content: "Not executed: new user input superseded queued actions."})
		}
		inputs, err := request.ReceiveInput(ctx, history)
		if err != nil {
			return false, fmt.Errorf("receive conversation input: %w", err)
		}
		if len(inputs) == 0 {
			return false, ctx.Err()
		}
		for _, input := range inputs {
			if input.Role != provider.RoleUser || len(input.ToolCalls) != 0 || input.ToolCallID != "" {
				return false, fmt.Errorf("%w: conversation input must contain only user messages", ErrProtocol)
			}
		}
		messages = append(history, inputs...)
		for i := len(history); i < len(messages); i++ {
			messages[i].Content = filterPrivateText(ctx, messages[i].Content)
		}
		return true, ctx.Err()
	}
	for step := 0; request.MaxSteps <= 0 || step < request.MaxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return ProtocolResult{}, err
		}
		if _, err := receiveInput(nil); err != nil {
			return ProtocolResult{}, err
		}
		var err error
		messages, err = compactProtocolContext(ctx, request, messages)
		if err != nil {
			return ProtocolResult{}, err
		}
		if err := save(); err != nil {
			return ProtocolResult{}, err
		}
		turn, err := collectProtocolTurn(ctx, request, messages)
		if err != nil {
			return ProtocolResult{}, err
		}
		if changed, err := receiveInput(nil); err != nil {
			return ProtocolResult{}, err
		} else if changed {
			// The response was generated before the new input. Do not commit
			// its final answer or dispatch any of its proposed actions.
			continue
		}
		assistant := provider.Message{
			Role: provider.RoleAssistant, Content: turn.text,
			ReasoningContent: turn.reasoning, ReasoningSignature: turn.signature,
			ToolCalls: append([]provider.ToolCall(nil), turn.calls...),
		}
		messages = append(messages, assistant)
		// Save intent before dispatch. Recovery observes incomplete calls; it
		// never replays them automatically after a crash.
		if err := save(); err != nil {
			return ProtocolResult{}, err
		}
		if turn.text != "" {
			emitProtocol(request.Sink, event.Event{Kind: event.Message, Text: turn.text, Reasoning: turn.reasoning})
		}
		if len(turn.calls) == 0 {
			return ProtocolResult{Messages: messages, FinalText: turn.text}, nil
		}
		// Commentary may accompany any tool call. Only the structured final
		// call is returned as a decision; commentary cannot declare completion.
		final, err := protocolFinalCall(request.FinalTool, turn.calls)
		if err != nil {
			return ProtocolResult{}, err
		}
		var finalError error
		if final != nil && len(turn.calls) == 1 {
			if request.ValidateFinal != nil {
				finalError = request.ValidateFinal(*final)
			}
			if finalError == nil {
				copyCall := *final
				return ProtocolResult{Messages: messages, FinalCall: &copyCall}, nil
			}
		}
		for index, call := range turn.calls {
			if changed, err := receiveInput(turn.calls[index:]); err != nil {
				return ProtocolResult{}, err
			} else if changed {
				break
			}
			item, err := prepareProtocolCall(ctx, request, call)
			if finalError != nil {
				item, err = protocolCall{call: call, blocked: "Final submission was not accepted: " + finalError.Error()}, nil
			}
			if err != nil {
				return ProtocolResult{}, err
			}
			if changed, err := receiveInput(turn.calls[index:]); err != nil {
				return ProtocolResult{}, err
			} else if changed {
				break
			}
			output, images, _ := executeProtocolCall(ctx, request.Sink, item)
			// Transport correlation IDs are not necessarily visible to the model.
			// Expose the exact reference for later evidence citations; event facts
			// keep the unmodified output and remain the validation authority.
			messages = append(messages, provider.Message{
				Role: provider.RoleTool, Content: "Tool call ID: " + item.call.ID + "\n" + output, Images: images,
				ToolCallID: item.call.ID, Name: item.call.Name,
			})
			if err := save(); err != nil {
				return ProtocolResult{}, err
			}
			if ctx.Err() != nil {
				return ProtocolResult{}, ctx.Err()
			}
			if request.AfterTool != nil {
				note, err := request.AfterTool(ctx)
				if err != nil {
					return ProtocolResult{}, err
				}
				if note != "" {
					for _, pending := range turn.calls[index+1:] {
						messages = append(messages, provider.Message{Role: provider.RoleTool, ToolCallID: pending.ID, Name: pending.Name,
							Content: "Not executed: review guidance requires reconsidering queued actions."})
					}
					messages = append(messages, provider.Message{Role: provider.RoleUser, Content: filterPrivateText(ctx, note)})
					if err := save(); err != nil {
						return ProtocolResult{}, err
					}
					break
				}
			}
		}
	}
	return ProtocolResult{}, fmt.Errorf("%w: model exceeded %d protocol steps", ErrProtocol, request.MaxSteps)
}

func (r ProtocolRequest) schemas() []provider.ToolSchema {
	var schemas []provider.ToolSchema
	if r.Tools != nil {
		schemas = r.Tools.Schemas()
		if gate, ok := r.Gate.(interface{ CanOfferTool(string) bool }); ok {
			schemas = slices.DeleteFunc(schemas, func(s provider.ToolSchema) bool { return !gate.CanOfferTool(s.Name) })
		}
	}
	if r.FinalTool != nil {
		schemas = append(schemas, *r.FinalTool)
	}
	return schemas
}

func collectProtocolTurn(ctx context.Context, request ProtocolRequest, messages []provider.Message) (protocolTurn, error) {
	transport := provider.Request{Messages: provider.ModelMessages(messages), Tools: request.schemas(), RequiredTool: request.RequiredTool}
	if request.ContextData != "" {
		head := 0
		for head < len(transport.Messages) && transport.Messages[head].Role == provider.RoleSystem {
			head++
		}
		// A resumed or newly admitted task must follow the previous final reply,
		// rather than ask the model to continue that closed assistant response.
		if n := len(transport.Messages); n != 0 && transport.Messages[n-1].Role == provider.RoleAssistant && len(transport.Messages[n-1].ToolCalls) == 0 {
			head = n
		}
		projected := make([]provider.Message, 0, len(transport.Messages)+1)
		projected = append(projected, transport.Messages[:head]...)
		projected = append(projected, provider.Message{Role: provider.RoleUser, Content: request.ContextData})
		transport.Messages = append(projected, transport.Messages[head:]...)
	}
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
	if message, abnormal := finishReasonMessage(result.usage); abnormal {
		return protocolTurn{}, fmt.Errorf("%w: %s (finish_reason=%s)", ErrProtocol, message, result.usage.FinishReason)
	}
	return result, nil
}

func protocolFinalCall(schema *provider.ToolSchema, calls []provider.ToolCall) (*provider.ToolCall, error) {
	if schema == nil {
		return nil, nil
	}
	var final *provider.ToolCall
	for index := range calls {
		if calls[index].Name == schema.Name {
			if final != nil {
				return nil, fmt.Errorf("%w: multiple final submissions in one response", ErrProtocol)
			}
			final = &calls[index]
		}
	}
	return final, nil
}

func prepareProtocolCall(ctx context.Context, request ProtocolRequest, call provider.ToolCall) (protocolCall, error) {
	if request.FinalTool != nil && call.Name == request.FinalTool.Name {
		return protocolCall{call: call, blocked: "Final submission was not accepted: submit it on its own after observing pending tool results."}, nil
	}
	if request.Tools == nil {
		return protocolCall{}, fmt.Errorf("%w: executable tools were returned without a registry", ErrProtocol)
	}
	if nilutil.IsNil(request.Gate) {
		return protocolCall{}, fmt.Errorf("%w: executable tools were returned without an authority gate", ErrProtocol)
	}
	visible, exists := request.Tools.Get(call.Name)
	if !exists || visible == nil {
		// An unavailable model-selected capability is feedback, not a
		// broken host. Never dispatch it or ask for authority on its behalf.
		return protocolCall{call: call, blocked: fmt.Sprintf("tool %q is not registered", call.Name)}, nil
	}
	allowed, reason, err := request.Gate.Check(ctx, call.Name, jsonRaw(call.Arguments), visible.ReadOnly())
	if err != nil {
		return protocolCall{}, err
	}
	return protocolCall{call: call, visible: visible, allowed: allowed, blocked: strings.TrimSpace(reason)}, nil
}

func executeProtocolCall(ctx context.Context, sink event.Sink, item protocolCall) (string, []string, error) {
	readOnly := item.visible != nil && item.visible.ReadOnly()
	emitProtocol(sink, event.Event{Kind: event.ToolDispatch, Tool: event.Tool{
		ID: item.call.ID, Name: item.call.Name, Args: item.call.Arguments, ReadOnly: readOnly,
	}})
	if !item.allowed {
		output := "blocked: " + item.blocked
		if item.blocked == "" {
			output = "blocked by current Authority"
		}
		if item.visible == nil {
			output = "error: " + item.blocked
		}
		emitProtocol(sink, event.Event{Kind: event.ToolResult, Tool: event.Tool{
			ID: item.call.ID, Name: item.call.Name, Output: output, Err: output, ReadOnly: readOnly,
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
	// Filter before truncation, evidence collection, and conversation storage.
	modelOutput, truncationNotice := truncateToolOutput(filterPrivateText(ctx, output))
	errText := ""
	exitObserved := false
	if err != nil {
		errText = filterPrivateText(ctx, err.Error())
		var exitErr interface{ ExitCode() int }
		exitObserved = errors.As(err, &exitErr)
		if strings.TrimSpace(modelOutput) == "" {
			modelOutput = "error: " + errText
		}
	}
	emitProtocol(sink, event.Event{Kind: event.ToolResult, Tool: event.Tool{
		ID: item.call.ID, Name: item.call.Name, Output: modelOutput, Err: errText,
		ReadOnly: item.visible.ReadOnly(), Truncated: truncationNotice != "", ExitObserved: exitObserved,
	}})
	// Model history must carry both partial output and failure; evidence keeps
	// stdout/stderr and the execution error in their existing separate fields.
	if err != nil && strings.TrimSpace(output) != "" {
		modelOutput += "\nerror: " + errText
	}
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
