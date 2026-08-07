package selfhostfixture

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

type ScriptedProvider struct {
	descriptor Descriptor
	mu         sync.Mutex
	prompts    []string
}

func NewScriptedFactory(descriptor Descriptor) (*native.Factory, *ScriptedProvider) {
	backend := &ScriptedProvider{descriptor: descriptor}
	return &native.Factory{
		Provider: backend, SystemPrompt: "You are a deterministic AIP self-host experiment role.",
		ToolNames: []string{"read_file", "edit_file"}, MaxSteps: 4,
	}, backend
}

func (p *ScriptedProvider) Name() string { return "aip-selfhost-alpha-scripted" }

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
	var chunks []provider.Chunk
	switch {
	case hasToolResult(request.Messages):
		chunks = append(chunks, textChunk("Implementation candidate produced. Harness verification is still required."))
	case strings.Contains(prompt, "pre-work Reflector"):
		chunks = append(chunks, textChunk(reflectionfixture.PreJSON("semantic-selfhost")))
	case strings.Contains(prompt, "post-work Reflector"):
		chunks = append(chunks, textChunk(reflectionfixture.PostJSON()))
	case strings.Contains(prompt, "AIP intent aligner"):
		chunks = append(chunks, textChunk(p.alignmentJSON()))
	case strings.Contains(prompt, "AIP Specification Checker"):
		chunks = append(chunks, textChunk(`{"verdict":"pass","findings":[],"evidence_refs":["source:user-request"]}`))
	case strings.Contains(prompt, "AIP L2 method planner"):
		chunks = append(chunks, textChunk(p.methodGraphJSON()))
	case strings.Contains(prompt, "independent AIP Verifier"):
		chunks = append(chunks, textChunk(p.verifierJSON()))
	case strings.Contains(prompt, "constrained AIP Verifier contract/format repair"):
		chunks = append(chunks, textChunk(p.verifierJSON()))
	case strings.Contains(prompt, "independent AIP Critic"):
		chunks = append(chunks, textChunk(p.criticJSON()))
	case strings.Contains(prompt, "AIP L2 Outcome Critic"):
		chunks = append(chunks, textChunk(`{"findings":[],"alternatives":[],"recommendation":"continue_checker","evidence_ids":["harness"]}`))
	case strings.Contains(prompt, "You are AIP L1. Decide the next bounded action"):
		chunks = append(chunks, textChunk(`{"decision":"continue_checker","reason":"Harness evidence is ready for the independent checker.","evidence_ids":["harness"],"l3_advisory_context":"Continue with the frozen checker; do not change authority."}`))
	case strings.Contains(prompt, "AIP L1 delivery reporter"):
		chunks = append(chunks, textChunk(`{"claims":[{"statement":"Harness and Checker produced passing evidence.","status":"verified","evidence_ids":["harness","checker"]}],"risks":[],"rollback":"Use the isolated delivery diff if a rollback is needed.","evidence_ids":["harness","checker"]}`))
	case strings.Contains(prompt, "independent AIP Checker"):
		chunks = append(chunks, textChunk(`{"verdict":"pass","findings":[],"evidence_refs":["harness-owned evidence"]}`))
	case strings.Contains(prompt, "Frozen Worker Task View") || strings.Contains(prompt, "Compatibility execution projection"):
		chunks = append(chunks, provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
			ID: "scripted-selfhost-edit", Name: "edit_file", Arguments: mustJSON(map[string]string{
				"path": p.descriptor.ImplementationPath, "old_string": p.descriptor.OriginalSource, "new_string": p.descriptor.CorrectedSource,
			}),
		}})
	default:
		return nil, fmt.Errorf("self-host scripted provider received an unrecognized role prompt")
	}
	chunks = append(chunks, provider.Chunk{Type: provider.ChunkUsage, Usage: &provider.Usage{FinishReason: "stop"}})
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
			"SemanticHash must ignore consistent Requirement ID renames and remapped references.",
			"SemanticHash must ignore consistent BehaviorCase and Assertion ID renames and remapped references.",
			"SemanticHash must change when user-visible behavior changes.",
			"AuditHash must remain sensitive to authored identifiers and source representation.",
		},
		"non_goals": []string{"Do not change tests, permissions, dependencies, or the audit hash contract."},
		"unknowns":  []string{}, "evidence_refs": []string{p.descriptor.ImplementationPath, p.descriptor.TestPath},
	})
}

func (p *ScriptedProvider) verifierJSON() string {
	requirements := []string{"req-001"}
	return mustJSON(map[string]any{
		"mode": contract.VerificationGeneratedFailure,
		"cases": []contract.BehaviorCase{
			{ID: "alpha-requirement-positive", RequirementIDs: requirements, Kind: contract.BehaviorPositive, Given: "two programs differing only in Requirement IDs and references", When: "SemanticHash is computed", Then: "the hashes are equal while AuditHash remains different"},
			{ID: "alpha-meaning-boundary", RequirementIDs: requirements, Kind: contract.BehaviorBoundary, Given: "a renamed program and a behaviorally changed program", When: "semantic identity is compared", Then: "renames are ignored but behavior changes are retained"},
		},
		"interaction_cases": []any{}, "observation_plans": []any{}, "public_test_patch": p.descriptor.PublicTestPatch,
	})
}

func (p *ScriptedProvider) methodGraphJSON() string {
	return mustJSON(map[string]any{
		"assurance":       "A2",
		"alternatives":    []string{},
		"nodes":           []string{},
		"capability_need": "",
		"reason":          "The host-computed assurance floor is sufficient for the fixed self-host semantic regression.",
	})
}

func (p *ScriptedProvider) criticJSON() string {
	return mustJSON(map[string]any{
		"cases": []contract.BehaviorCase{{
			ID: "hidden-full-alpha-normalization", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorBoundary,
			Given: "BehaviorCase and Assertion IDs are renamed consistently", When: "the hidden alpha-equivalence check runs", Then: "SemanticHash remains stable and still rejects a changed outcome",
		}},
		"interaction_cases": []any{}, "hidden_test_patch": p.descriptor.HiddenTestPatch, "no_gap_reason": "",
	})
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
		if message.Role == provider.RoleTool {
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
