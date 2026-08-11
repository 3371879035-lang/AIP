package behaviorfixture

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/native"
	"reasonix/internal/aip/reflectionfixture"
	"reasonix/internal/provider"
)

// ScriptedProvider fixes model choices while retaining the real Reasonix
// agent, tool, adapter, and transcript boundaries used by native AIP.
type ScriptedProvider struct {
	descriptor Descriptor
	mu         sync.Mutex
	prompts    []string
}

func NewScriptedFactory(descriptor Descriptor) (*native.Factory, *ScriptedProvider) {
	backend := &ScriptedProvider{descriptor: descriptor}
	return &native.Factory{
		Provider: backend, SystemPrompt: "You are a deterministic AIP experiment role.",
		ToolNames: []string{"read_file", "edit_file"}, MaxSteps: 4,
	}, backend
}

func (p *ScriptedProvider) Name() string { return "aip-behavior-scripted" }

func (p *ScriptedProvider) Prompts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.prompts...)
}

func (p *ScriptedProvider) Stream(_ context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	prompt := lastUserMessage(request.Messages)
	p.mu.Lock()
	p.prompts = append(p.prompts, prompt)
	p.mu.Unlock()

	chunks := make([]provider.Chunk, 0, 2)
	switch {
	case hasToolResult(request.Messages):
		chunks = append(chunks, textChunk("Implementation candidate produced. Harness verification is still required."))
	case strings.Contains(prompt, "pre-work Reflector"):
		chunks = append(chunks, textChunk(reflectionfixture.PreJSON("behavior-fixture")))
	case strings.Contains(prompt, "post-work Reflector"):
		chunks = append(chunks, textChunk(reflectionfixture.PostJSON()))
	case strings.Contains(prompt, "AIP intent aligner"):
		chunks = append(chunks, textChunk(p.alignmentJSON()))
	case strings.Contains(prompt, "AIP Specification Checker"):
		chunks = append(chunks, textChunk(`{"verdict":"pass","findings":[],"evidence_refs":["source:user-request"]}`))
	case strings.Contains(prompt, "AIP L2 method planner"):
		chunks = append(chunks, textChunk(`{"assurance":"A1","alternatives":[],"nodes":[],"capability_need":"","reason":"The host assurance floor is sufficient for the controlled behavior fixture."}`))
	case strings.Contains(prompt, "independent AIP Verifier"):
		chunks = append(chunks, textChunk(p.verifierJSON()))
	case strings.Contains(prompt, "constrained AIP Verifier contract/format repair"):
		chunks = append(chunks, textChunk(p.verifierJSON()))
	case strings.Contains(prompt, "independent AIP Critic"):
		chunks = append(chunks, textChunk(`{"cases":[],"interaction_cases":[],"hidden_test_patch":"","no_gap_reason":"public interaction already covers the controlled fixture boundary"}`))
	case strings.Contains(prompt, "independent AIP Checker"):
		chunks = append(chunks, textChunk(`{"verdict":"pass","findings":[],"evidence_refs":["harness-owned evidence"]}`))
	case strings.Contains(prompt, "Frozen Builder Context View") ||
		strings.Contains(prompt, "Frozen Worker Task View") ||
		strings.Contains(prompt, "Compatibility execution projection"):
		chunks = append(chunks, provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
			ID: "scripted-edit", Name: "edit_file", Arguments: p.editArguments(),
		}})
	default:
		return nil, fmt.Errorf("scripted provider received an unrecognized role prompt")
	}
	chunks = append(chunks, provider.Chunk{Type: provider.ChunkDone})
	stream := make(chan provider.Chunk, len(chunks))
	for _, chunk := range chunks {
		stream <- chunk
	}
	close(stream)
	return stream, nil
}

func (p *ScriptedProvider) alignmentJSON() string {
	return mustJSON(map[string]any{
		"intent_summary": p.descriptor.Request,
		"requirements": []string{
			"The requested user-visible behavior is produced for the valid action.",
			"Existing boundary messages and public UI identifiers remain unchanged.",
		},
		"non_goals":     []string{"Do not add dependencies or modify files outside the approved implementation scope."},
		"unknowns":      []string{},
		"evidence_refs": []string{p.descriptor.ImplementationPath},
	})
}

func (p *ScriptedProvider) verifierJSON() string {
	requirements := []string{"req-001"}
	positive := contract.BehaviorCase{
		ID: "behavior-positive", RequirementIDs: requirements, Kind: contract.BehaviorPositive,
		Given: "the controlled fixture is at its initial state", When: "the valid user action is invoked", Then: "the requested visible result is exposed",
	}
	boundary := contract.BehaviorCase{
		ID: "behavior-boundary", RequirementIDs: requirements, Kind: contract.BehaviorBoundary,
		Given: "the controlled fixture receives a boundary input", When: "the user action is invoked", Then: "the preserved boundary behavior remains distinguishable",
	}
	interactions, plan := p.interactionPlan()
	return mustJSON(map[string]any{
		"mode": "generated_failure", "cases": []contract.BehaviorCase{positive, boundary},
		"interaction_cases": interactions, "observation_plans": []contract.ObservationPlan{plan}, "public_test_patch": "",
	})
}

func (p *ScriptedProvider) interactionPlan() ([]contract.InteractionCase, contract.ObservationPlan) {
	requirements := []string{"req-001"}
	if p.descriptor.Kind == Web {
		valid := contract.InteractionCase{
			ID: "interaction-valid", PlanID: "web-login-plan", RequirementIDs: requirements, BehaviorIDs: []string{"behavior-positive"},
			Actions: []contract.InteractionAction{
				{ID: "01-navigate", Kind: contract.InteractionNavigate, Path: "/login"},
				{ID: "02-username", Kind: contract.InteractionFill, Selector: contract.InteractionSelector{Role: "textbox", Name: "Username"}, Value: "student"},
				{ID: "03-password", Kind: contract.InteractionFill, Selector: contract.InteractionSelector{Role: "textbox", Name: "Password"}, Value: "safe-pass"},
				{ID: "04-submit", Kind: contract.InteractionClick, Selector: contract.InteractionSelector{Role: "button", Name: "Sign in"}},
			},
			Assertions: []contract.InteractionAssertion{{ID: "05-welcome", Kind: contract.InteractionContains, Selector: contract.InteractionSelector{Role: "alert"}, Property: "text", Expected: "Welcome, student"}},
		}
		missing := contract.InteractionCase{
			ID: "interaction-missing", PlanID: "web-login-plan", RequirementIDs: requirements, BehaviorIDs: []string{"behavior-boundary"},
			Actions: []contract.InteractionAction{
				{ID: "01-navigate", Kind: contract.InteractionNavigate, Path: "/login"},
				{ID: "02-submit", Kind: contract.InteractionClick, Selector: contract.InteractionSelector{Role: "button", Name: "Sign in"}},
			},
			Assertions: []contract.InteractionAssertion{{ID: "03-required", Kind: contract.InteractionContains, Selector: contract.InteractionSelector{Role: "alert"}, Property: "text", Expected: "Please fill in all fields"}},
		}
		return []contract.InteractionCase{valid, missing}, contract.ObservationPlan{
			ID: "web-login-plan", Target: contract.ObservationWeb, StartCommandID: "serve-login", CaseIDs: []string{valid.ID, missing.ID},
		}
	}
	increment := contract.InteractionCase{
		ID: "interaction-increment", PlanID: "windows-counter-plan", RequirementIDs: requirements, BehaviorIDs: []string{"behavior-positive"},
		Actions:    []contract.InteractionAction{{ID: "01-invoke", Kind: contract.InteractionInvoke, Selector: contract.InteractionSelector{AutomationID: "IncrementButton", Role: "button"}}},
		Assertions: []contract.InteractionAssertion{{ID: "02-count", Kind: contract.InteractionEquals, Selector: contract.InteractionSelector{AutomationID: "CounterDisplay", Role: "text"}, Property: "value", Expected: "Count: 1"}},
	}
	return []contract.InteractionCase{increment}, contract.ObservationPlan{
		ID: "windows-counter-plan", Target: contract.ObservationWindows, StartCommandID: "start-counter", CaseIDs: []string{increment.ID},
	}
}

func (p *ScriptedProvider) editArguments() string {
	oldText, newText := `return "Access denied";`, `return "Welcome, student";`
	if p.descriptor.Kind == Windows {
		oldText, newText = "$script:count += 2", "$script:count++"
	}
	return mustJSON(map[string]string{"path": p.descriptor.ImplementationPath, "old_string": oldText, "new_string": newText})
}

func lastUserMessage(messages []provider.Message) string {
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role == provider.RoleUser {
			return messages[index].Content
		}
	}
	return ""
}

func hasToolResult(messages []provider.Message) bool {
	for _, message := range messages {
		if message.Role == provider.RoleTool &&
			(message.Name == "edit_file" || message.ToolCallID == "scripted-edit") {
			return true
		}
	}
	return false
}

func textChunk(text string) provider.Chunk {
	return provider.Chunk{Type: provider.ChunkText, Text: text}
}

func mustJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}
