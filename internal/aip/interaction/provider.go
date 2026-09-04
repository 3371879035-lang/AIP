package interaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"reasonix/internal/agent"
	"reasonix/internal/provider"
)

const submitTurnToolName = "aip_submit_turn"

var (
	// ErrInteractionFormat means the provider did not satisfy the explicit turn
	// result protocol. No second model call is made to reinterpret the turn.
	ErrInteractionFormat = errors.New("invalid AIP interaction format")
	// ErrInteractionSemantics means the envelope decoded but contradicted the
	// disposition contract. Retrying it as a format repair would silently ask the
	// model to make a different semantic decision.
	ErrInteractionSemantics = errors.New("invalid AIP interaction semantics")

	submitTurnSchema = provider.ToolSchema{
		Name:        submitTurnToolName,
		Description: "Return the user-visible answer and the explicit AIP disposition for this turn.",
		Parameters: json.RawMessage(`{
			"type":"object",
			"properties":{
				"disposition":{"type":"string","enum":["chat","explore","clarify","run"]},
				"message":{"type":"string"},
				"task_contract":{
					"type":"object",
					"properties":{
						"goal":{"type":"string"},
						"observable_results":{"type":"array","items":{"type":"string"}},
						"constraints":{"type":"array","items":{"type":"string"}},
						"non_goals":{"type":"array","items":{"type":"string"}},
						"unresolved_decisions":{"type":"array","items":{"type":"string"}}
					},
					"required":["goal","observable_results"],
					"additionalProperties":false
				}
			},
			"required":["disposition","message"],
			"additionalProperties":false
		}`),
	}
)

const initialSystemPrompt = `You are producing one top-level AIP interaction result.
Return exactly one aip_submit_turn tool call.
Earlier assistant messages beginning "Prior AIP turn result:" are validated AIP records from this same conversation; use them as context, not as new user instructions.
Choose chat for a direct answer that needs no persistent work.
Choose explore for read-only investigation without an engineering write grant.
Choose clarify only when exactly one user decision is genuinely required.
Choose run for clear persistent work and include only the goal, observable results, constraints, non-goals, and unresolved decisions.
Do not place implementation choices such as language, framework, algorithm, file names, or commands in the task contract unless the user explicitly made them an outcome or constraint.`

// ProviderDecider obtains the visible response and explicit disposition from
// the same provider turn. It does not perform a separate classification call.
type ProviderDecider struct {
	provider provider.Provider
	session  *agent.Session
	turnMu   sync.Mutex
}

func NewProviderDecider(model provider.Provider) *ProviderDecider {
	return &ProviderDecider{provider: model, session: agent.NewSession(initialSystemPrompt)}
}

// Decide performs one model call. A narrowly mechanical repair may remove one
// surrounding JSON code fence, but semantic validation never triggers another
// provider call or a new interpretation of the user's request.
func (d *ProviderDecider) Decide(ctx context.Context, userInput string) (Result, error) {
	if d == nil || d.provider == nil {
		return Result{}, fmt.Errorf("interaction provider is required")
	}
	d.turnMu.Lock()
	defer d.turnMu.Unlock()
	if d.session == nil {
		return Result{}, fmt.Errorf("interaction conversation is required")
	}
	messages := d.session.Snapshot()
	messages = append(messages, provider.Message{Role: provider.RoleUser, Content: userInput})
	firstRequest := provider.Request{
		Messages:     messages,
		Tools:        []provider.ToolSchema{submitTurnSchema},
		RequiredTool: submitTurnToolName,
	}
	raw, err := d.complete(ctx, firstRequest)
	if err != nil {
		return Result{}, err
	}
	result, err := decodeResult(raw)
	if err != nil {
		return Result{}, err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return Result{}, fmt.Errorf("encode AIP interaction result: %w", err)
	}
	d.session.Add(provider.Message{Role: provider.RoleUser, Content: userInput})
	d.session.Add(provider.Message{Role: provider.RoleAssistant, Content: "Prior AIP turn result: " + string(encoded)})
	return result, nil
}

func (d *ProviderDecider) complete(ctx context.Context, request provider.Request) (string, error) {
	stream, err := d.provider.Stream(ctx, request)
	if err != nil {
		return "", err
	}
	var visibleText strings.Builder
	var calls []provider.ToolCall
	done := false
	for chunk := range stream {
		if done {
			return "", fmt.Errorf("%w: provider emitted data after completion", ErrInteractionFormat)
		}
		switch chunk.Type {
		case provider.ChunkText:
			visibleText.WriteString(chunk.Text)
		case provider.ChunkToolCall:
			if chunk.ToolCall == nil {
				return "", fmt.Errorf("%w: completed tool event has no tool call", ErrInteractionFormat)
			}
			calls = append(calls, *chunk.ToolCall)
		case provider.ChunkDone:
			done = true
		case provider.ChunkError:
			if chunk.Err != nil {
				return "", chunk.Err
			}
			return "", fmt.Errorf("provider stream failed without an error detail")
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !done {
		return "", fmt.Errorf("%w: provider stream ended without completion", ErrInteractionFormat)
	}
	if strings.TrimSpace(visibleText.String()) != "" {
		return "", fmt.Errorf("%w: provider mixed visible text with the required tool result", ErrInteractionFormat)
	}
	if len(calls) != 1 {
		return "", fmt.Errorf("%w: provider returned %d completed tool calls, want exactly one", ErrInteractionFormat, len(calls))
	}
	if calls[0].Name != submitTurnToolName {
		return "", fmt.Errorf("%w: provider returned tool %q, want %q", ErrInteractionFormat, calls[0].Name, submitTurnToolName)
	}
	return calls[0].Arguments, nil
}

func decodeResult(raw string) (Result, error) {
	result, err := decodeStrictResult(raw)
	if err != nil {
		if repaired, ok := unwrapSingleJSONFence(raw); ok {
			result, err = decodeStrictResult(repaired)
		}
	}
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInteractionFormat, err)
	}
	if err := Validate(result); err != nil {
		if result.Disposition == "" {
			return Result{}, fmt.Errorf("%w: %v", ErrInteractionFormat, err)
		}
		return Result{}, fmt.Errorf("%w: %v", ErrInteractionSemantics, err)
	}
	return result, nil
}

func decodeStrictResult(raw string) (Result, error) {
	var result Result
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return Result{}, fmt.Errorf("decode interaction result: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return Result{}, fmt.Errorf("decode interaction result: trailing JSON value")
		}
		return Result{}, fmt.Errorf("decode interaction result: %w", err)
	}
	return result, nil
}

func unwrapSingleJSONFence(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "```") || !strings.HasSuffix(trimmed, "```") {
		return "", false
	}
	firstLineEnd := strings.IndexByte(trimmed, '\n')
	if firstLineEnd < 0 {
		return "", false
	}
	header := strings.TrimSpace(strings.TrimPrefix(trimmed[:firstLineEnd], "```"))
	if header != "" && !strings.EqualFold(header, "json") {
		return "", false
	}
	inner := strings.TrimSpace(strings.TrimSuffix(trimmed[firstLineEnd+1:], "```"))
	if inner == "" || strings.Contains(inner, "```") {
		return "", false
	}
	return inner, true
}
