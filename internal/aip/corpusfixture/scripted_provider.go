package corpusfixture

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

// ScriptedProvider fixes model proposals while retaining the real native AIP
// role, permission, workspace, verifier, hidden-overlay, and Harness boundaries.
type ScriptedProvider struct {
	descriptor RefactorCase
	mu         sync.Mutex
	prompts    []string
}

func NewScriptedFactory(descriptor RefactorCase) (*native.Factory, *ScriptedProvider) {
	backend := &ScriptedProvider{descriptor: descriptor}
	return &native.Factory{
		Provider: backend, SystemPrompt: "You are a deterministic AIP corpus experiment role.",
		ToolNames: []string{"read_file", "edit_file"}, MaxSteps: 4,
	}, backend
}

func (p *ScriptedProvider) Name() string { return "aip-refactor-corpus-scripted" }

func (p *ScriptedProvider) Prompts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.prompts...)
}

func (p *ScriptedProvider) Stream(_ context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	prompt := corpusLastUserMessage(request.Messages)
	p.mu.Lock()
	p.prompts = append(p.prompts, prompt)
	p.mu.Unlock()

	var chunks []provider.Chunk
	switch {
	case corpusHasToolResult(request.Messages):
		chunks = append(chunks, corpusTextChunk("Implementation candidate produced. Harness verification is still required."))
	case strings.Contains(prompt, "pre-work Reflector"):
		chunks = append(chunks, corpusTextChunk(reflectionfixture.PreJSON("refactor-corpus")))
	case strings.Contains(prompt, "post-work Reflector"):
		chunks = append(chunks, corpusTextChunk(reflectionfixture.PostJSON()))
	case strings.Contains(prompt, "AIP intent aligner"):
		chunks = append(chunks, corpusTextChunk(p.alignmentJSON()))
	case strings.Contains(prompt, "AIP Specification Checker"):
		chunks = append(chunks, corpusTextChunk(`{"verdict":"pass","findings":[],"evidence_refs":["source:user-request"]}`))
	case strings.Contains(prompt, "AIP L2 method planner"):
		chunks = append(chunks, corpusTextChunk(p.methodGraphJSON()))
	case strings.Contains(prompt, "independent AIP Verifier"):
		chunks = append(chunks, corpusTextChunk(p.verifierJSON()))
	case strings.Contains(prompt, "constrained AIP Verifier contract/format repair"):
		chunks = append(chunks, corpusTextChunk(p.verifierJSON()))
	case strings.Contains(prompt, "independent AIP Critic"):
		chunks = append(chunks, corpusTextChunk(p.criticJSON()))
	case strings.Contains(prompt, "AIP L2 Outcome Critic"):
		chunks = append(chunks, corpusTextChunk(`{"findings":[],"alternatives":[],"recommendation":"continue_checker","evidence_ids":["harness"]}`))
	case strings.Contains(prompt, "You are AIP L1. Decide the next bounded action"):
		chunks = append(chunks, corpusTextChunk(`{"decision":"continue_checker","reason":"Harness evidence is ready for the independent checker.","evidence_ids":["harness"],"l3_advisory_context":"Continue with the frozen checker; do not change authority."}`))
	case strings.Contains(prompt, "AIP L1 delivery reporter"):
		chunks = append(chunks, corpusTextChunk(`{"claims":[{"statement":"Harness and Checker produced passing evidence.","status":"verified","evidence_ids":["harness","checker"]}],"risks":[],"rollback":"Use the isolated delivery diff if a rollback is needed.","evidence_ids":["harness","checker"]}`))
	case strings.Contains(prompt, "independent AIP Checker"):
		chunks = append(chunks, corpusTextChunk(`{"verdict":"pass","findings":[],"evidence_refs":["harness-owned evidence"]}`))
	case strings.Contains(prompt, "Frozen Worker Task View") || strings.Contains(prompt, "Compatibility execution projection"):
		chunks = append(chunks, provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
			ID: "scripted-refactor-edit", Name: "edit_file", Arguments: corpusMustJSON(map[string]string{
				"path": p.descriptor.SourcePath, "old_string": p.descriptor.OriginalSource, "new_string": p.descriptor.CorrectedSource,
			}),
		}})
	default:
		return nil, fmt.Errorf("refactor corpus scripted provider received an unrecognized role prompt")
	}
	// Frozen support is free and deterministic, but it still emits a zero-token
	// usage record so the shared CNY budget remains measurable beside real roles.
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
	return corpusMustJSON(map[string]any{
		"intent_summary": p.descriptor.Request,
		"requirements": []string{
			"Move the complete " + p.descriptor.MethodName + " implementation from " + p.descriptor.ClassName + " to one top-level function with the same name.",
			"Remove the class method and remove the self parameter from the extracted function.",
			"Update every self." + p.descriptor.MethodName + " call to invoke the top-level function.",
			"Preserve the implementation and unrelated behavior without placeholders or new dependencies.",
		},
		"non_goals": []string{
			"Do not change unrelated source behavior or dependencies.",
			"Do not edit frozen public tests, hidden tests, or verification rules.",
		},
		"unknowns":      []string{},
		"evidence_refs": []string{p.descriptor.SourcePath, "test_refactor.py"},
	})
}

func (p *ScriptedProvider) verifierJSON() string {
	// Frozen corpus semantics intentionally compile the single user request into
	// one requirement. Keep every scripted case attached to that actual ID so a
	// paired support run exercises Worker behavior instead of a fixture repair.
	requirements := []string{"req-001"}
	return corpusMustJSON(map[string]any{
		"mode": contract.VerificationGeneratedFailure,
		"cases": []contract.BehaviorCase{
			{
				ID: "refactor-structure-positive", RequirementIDs: requirements, Kind: contract.BehaviorPositive,
				Given: "the pinned upstream source and its target class method", When: "the refactor is applied",
				Then: "one complete top-level function remains, the class method is removed, and self is not a parameter",
			},
			{
				ID: "refactor-preservation-boundary", RequirementIDs: requirements, Kind: contract.BehaviorBoundary,
				Given: "the full target method and surrounding class", When: "AST structure is compared before and after",
				Then: "method and class node counts show a move rather than omitted or unrelated implementation",
			},
		},
		"interaction_cases": []any{}, "observation_plans": []any{},
		"public_test_patch": p.descriptor.PublicTestPatch,
	})
}

func (p *ScriptedProvider) methodGraphJSON() string {
	// The corpus task is intentionally classified A4 by the host because the
	// refactor moves security-sensitive behavior. The paired mode freezes this
	// L2 proposal, while the real worker and checker remain independently run.
	return corpusMustJSON(map[string]any{
		"assurance":       "A4",
		"alternatives":    []string{},
		"nodes":           []string{},
		"capability_need": "",
		"reason":          "The host assurance floor is A4 for this security-sensitive refactor; no additional reflection node is required for the fixed corpus case.",
	})
}

func (p *ScriptedProvider) criticJSON() string {
	return corpusMustJSON(map[string]any{
		"cases": []contract.BehaviorCase{{
			ID: "hidden-refactor-call-sites", RequirementIDs: []string{"req-001"},
			Kind: contract.BehaviorBoundary, Given: "all calls and the extracted function body",
			When: "the hidden AST oracle checks the candidate", Then: "no stale self call or implementation elision remains",
		}},
		"interaction_cases": []any{}, "hidden_test_patch": p.descriptor.HiddenTestPatch, "no_gap_reason": "",
	})
}

func corpusLastUserMessage(messages []provider.Message) string {
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role == provider.RoleUser {
			return messages[index].Content
		}
	}
	return ""
}

func corpusHasToolResult(messages []provider.Message) bool {
	for _, message := range messages {
		if message.Role == provider.RoleTool {
			return true
		}
	}
	return false
}

func corpusTextChunk(text string) provider.Chunk {
	return provider.Chunk{Type: provider.ChunkText, Text: text}
}

func corpusMustJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}
