package interaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"reasonix/internal/provider"
)

const submitTurnToolName = "aip_submit_turn"

var (
	// ErrInteractionFormat means the provider failed to return the explicit turn
	// contract after the single allowed format-only repair.
	ErrInteractionFormat = errors.New("invalid AIP interaction format")

	submitTurnSchema = provider.ToolSchema{
		Name:        submitTurnToolName,
		Description: "Return the user-visible answer and the explicit AIP disposition for this turn.",
		Parameters: json.RawMessage(`{
			"type":"object",
			"properties":{
				"disposition":{"type":"string","enum":["chat","explore","clarify","run"]},
				"message":{"type":"string"},
				"task_contract":{
					"type":["object","null"],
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
Choose chat for a direct answer that needs no persistent work.
Choose explore for read-only investigation without an engineering write grant.
Choose clarify only when exactly one user decision is genuinely required.
Choose run for clear persistent work and include only the goal, observable results, constraints, non-goals, and unresolved decisions.
Do not place implementation choices such as language, framework, algorithm, file names, or commands in the task contract unless the user explicitly made them an outcome or constraint.`

// ProviderDecider obtains the visible response and explicit disposition from
// the same provider turn. It does not perform a separate classification call.
type ProviderDecider struct {
	provider provider.Provider
}

func NewProviderDecider(model provider.Provider) *ProviderDecider {
	return &ProviderDecider{provider: model}
}

// Decide allows one format-only repair. Provider transport errors are returned
// directly because retrying semantic work as a format repair would be false.
func (d *ProviderDecider) Decide(ctx context.Context, userInput string) (Result, error) {
	if d == nil || d.provider == nil {
		return Result{}, fmt.Errorf("interaction provider is required")
	}
	firstRequest := provider.Request{
		Messages: []provider.Message{
			{Role: provider.RoleSystem, Content: initialSystemPrompt},
			{Role: provider.RoleUser, Content: userInput},
		},
		Tools: []provider.ToolSchema{submitTurnSchema},
	}
	firstRaw, err := d.complete(ctx, firstRequest)
	if err != nil {
		return Result{}, err
	}
	result, formatErr := decodeResult(firstRaw)
	if formatErr == nil {
		return result, nil
	}

	repairRequest := provider.Request{
		Messages: []provider.Message{
			{
				Role:    provider.RoleSystem,
				Content: "Repair only the AIP response format. Preserve the meaning already present in the malformed result. Return exactly one " + submitTurnToolName + " tool call and do not add implementation choices.",
			},
			{
				Role:    provider.RoleUser,
				Content: fmt.Sprintf("Malformed result:\n%s\n\nMechanical format error:\n%s", firstRaw, formatErr),
			},
		},
		Tools: []provider.ToolSchema{submitTurnSchema},
	}
	repairedRaw, err := d.complete(ctx, repairRequest)
	if err != nil {
		return Result{}, err
	}
	repaired, repairErr := decodeResult(repairedRaw)
	if repairErr != nil {
		return Result{}, fmt.Errorf("%w: first: %v; repair: %v", ErrInteractionFormat, formatErr, repairErr)
	}
	return repaired, nil
}

func (d *ProviderDecider) complete(ctx context.Context, request provider.Request) (string, error) {
	stream, err := d.provider.Stream(ctx, request)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	var submissions []provider.ToolCall
	for chunk := range stream {
		switch chunk.Type {
		case provider.ChunkText:
			text.WriteString(chunk.Text)
		case provider.ChunkToolCall:
			if chunk.ToolCall != nil && chunk.ToolCall.Name == submitTurnToolName {
				submissions = append(submissions, *chunk.ToolCall)
			}
		case provider.ChunkError:
			if chunk.Err != nil {
				return "", chunk.Err
			}
		}
	}
	if len(submissions) == 1 {
		return submissions[0].Arguments, nil
	}
	if len(submissions) > 1 {
		return fmt.Sprintf("provider returned %d %s calls", len(submissions), submitTurnToolName), nil
	}
	return text.String(), nil
}

func decodeResult(raw string) (Result, error) {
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
	if err := Validate(result); err != nil {
		return Result{}, err
	}
	return result, nil
}
