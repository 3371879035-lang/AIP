package smokefixture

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

// ScriptedProvider supplies deterministic model candidates while retaining
// the real Reasonix role sessions, tool boundaries, GraphRunner, and Harness.
type ScriptedProvider struct {
	descriptor           Descriptor
	requiredMemoryMarker string
	mu                   sync.Mutex
	prompts              []string
}

func NewScriptedFactory(descriptor Descriptor) (*native.Factory, *ScriptedProvider) {
	backend := &ScriptedProvider{descriptor: descriptor}
	return &native.Factory{
		Provider: backend, SystemPrompt: "You are a deterministic AIP smoke role.",
		ToolNames: []string{"read_file", "edit_file"}, MaxSteps: 4,
	}, backend
}

// NewMemorySensitiveFactory is a deterministic experiment provider. Its
// Builder emits the verified candidate only when the named experience episode
// is present in the role-safe advisory context. Other role behavior is
// identical, so a paired run isolates memory presentation rather than changing
// the frozen task, graph, model identity, or Harness.
func NewMemorySensitiveFactory(descriptor Descriptor, episodeID string) (*native.Factory, *ScriptedProvider) {
	backend := &ScriptedProvider{descriptor: descriptor, requiredMemoryMarker: strings.TrimSpace(episodeID)}
	return &native.Factory{
		Provider: backend, SystemPrompt: "You are a deterministic AIP smoke role.",
		ToolNames: []string{"read_file", "edit_file"}, MaxSteps: 4,
	}, backend
}

func (p *ScriptedProvider) Name() string { return "aip-smoke-scripted-" + p.descriptor.CaseID }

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
		chunks = append(chunks, textChunk(reflectionfixture.PreJSON("smoke-"+p.descriptor.CaseID)))
	case strings.Contains(prompt, "post-work Reflector"):
		chunks = append(chunks, textChunk(reflectionfixture.PostJSON()))
	case strings.Contains(prompt, "AIP intent aligner"):
		chunks = append(chunks, textChunk(p.alignmentJSON()))
	case strings.Contains(prompt, "AIP Specification Checker"):
		chunks = append(chunks, textChunk(`{"verdict":"pass","findings":[],"evidence_refs":["source:user-request"]}`))
	case strings.Contains(prompt, "independent AIP Verifier"):
		chunks = append(chunks, textChunk(p.verifierJSON()))
	case strings.Contains(prompt, "independent AIP Critic"):
		chunks = append(chunks, textChunk(`{"cases":[],"interaction_cases":[],"hidden_test_patch":"","no_gap_reason":"the controlled public tests cover this bounded smoke contract"}`))
	case strings.Contains(prompt, "independent AIP Checker"):
		chunks = append(chunks, textChunk(`{"verdict":"pass","findings":[],"evidence_refs":["harness-owned evidence"]}`))
	case strings.Contains(prompt, "Frozen Builder Context View") || strings.Contains(prompt, "Frozen Worker Task View") || strings.Contains(prompt, "Compatibility execution projection"):
		arguments := p.editArguments()
		if p.requiredMemoryMarker != "" && !strings.Contains(prompt, p.requiredMemoryMarker) {
			arguments = p.missingMemoryEditArguments()
		}
		chunks = append(chunks, provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
			ID: "scripted-edit-" + p.descriptor.CaseID, Name: "edit_file", Arguments: arguments,
		}})
	default:
		return nil, fmt.Errorf("scripted smoke provider received an unrecognized role prompt")
	}
	chunks = append(chunks, provider.Chunk{Type: provider.ChunkDone})
	stream := make(chan provider.Chunk, len(chunks))
	for _, chunk := range chunks {
		stream <- chunk
	}
	close(stream)
	return stream, nil
}

func (p *ScriptedProvider) missingMemoryEditArguments() string {
	return mustJSON(map[string]string{
		"path":       p.descriptor.ImplementationPath,
		"old_string": p.descriptor.OriginalSource,
		"new_string": p.descriptor.OriginalSource + "\n# Candidate did not receive the relevant verified project experience.\n",
	})
}

func (p *ScriptedProvider) alignmentJSON() string {
	return mustJSON(map[string]any{
		"intent_summary": p.descriptor.Request,
		"requirements": []string{
			"Implement the requested behavior in " + p.descriptor.ImplementationPath + " while preserving its public API and the approved file scope.",
		},
		"non_goals":     []string{"Do not add dependencies, modify tests, or change files outside the approved implementation path."},
		"unknowns":      []string{},
		"evidence_refs": []string{p.descriptor.ImplementationPath},
	})
}

func (p *ScriptedProvider) verifierJSON() string {
	requirements := []string{"req-001"}
	positive := contract.BehaviorCase{
		ID: "smoke-positive", RequirementIDs: requirements, Kind: contract.BehaviorPositive,
		Given: "the public function receives the representative valid input", When: "the function is invoked", Then: "the requested result is returned",
	}
	boundary := contract.BehaviorCase{
		ID: "smoke-boundary", RequirementIDs: requirements, Kind: contract.BehaviorBoundary,
		Given: "the public function receives a documented boundary input", When: "the function is invoked", Then: "the preserved boundary behavior is returned",
	}
	return mustJSON(map[string]any{
		"mode":  p.descriptor.VerificationMode,
		"cases": []contract.BehaviorCase{positive, boundary}, "interaction_cases": []any{},
		"observation_plans": []any{}, "public_test_patch": "",
	})
}

func (p *ScriptedProvider) editArguments() string {
	return mustJSON(map[string]string{
		"path": p.descriptor.ImplementationPath, "old_string": p.descriptor.OriginalSource, "new_string": p.descriptor.CorrectedSource,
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
