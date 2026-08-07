package fileadvisorfixture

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

// ScriptedProvider fixes model decisions while retaining the real Reasonix
// role/session/tool boundaries. It is a runtime test double, not a verifier.
type ScriptedProvider struct {
	descriptor Descriptor
	mu         sync.Mutex
	prompts    []string
}

func NewScriptedFactory(descriptor Descriptor) (*native.Factory, *ScriptedProvider) {
	backend := &ScriptedProvider{descriptor: descriptor}
	return &native.Factory{
		Provider: backend, SystemPrompt: "You are a deterministic AIP semantic experiment role.",
		ToolNames: []string{"read_file", "edit_file"}, MaxSteps: 4,
	}, backend
}

func (p *ScriptedProvider) Name() string { return "aip-file-advisor-scripted" }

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
		chunks = append(chunks, textChunk(reflectionfixture.PreJSON("json-file-advisor")))
	case strings.Contains(prompt, "post-work Reflector"):
		chunks = append(chunks, textChunk(reflectionfixture.PostJSON()))
	case strings.Contains(prompt, "AIP intent aligner"):
		chunks = append(chunks, textChunk(p.alignmentJSON()))
	case strings.Contains(prompt, "AIP Specification Checker"):
		chunks = append(chunks, textChunk(`{"verdict":"pass","findings":[],"evidence_refs":["source:user-request"]}`))
	case strings.Contains(prompt, "AIP L2 method planner"):
		chunks = append(chunks, textChunk(`{"assurance":"A3","alternatives":[],"nodes":[],"capability_need":"","reason":"The controlled in-memory utility has a bounded cross-file implementation and deterministic acceptance."}`))
	case strings.Contains(prompt, "independent AIP Verifier"):
		chunks = append(chunks, textChunk(p.verifierJSON(prompt)))
	case strings.Contains(prompt, "independent AIP Critic"):
		chunks = append(chunks, textChunk(p.criticJSON(prompt)))
	case strings.Contains(prompt, "independent AIP Checker"):
		chunks = append(chunks, textChunk(`{"verdict":"pass","findings":[],"evidence_refs":["harness-owned evidence"]}`))
	case strings.Contains(prompt, "AIP L1 delivery reporter"):
		chunks = append(chunks, textChunk(`{"claims":[{"statement":"The frozen file-advisor behavior was verified by Harness and Checker.","status":"verified","evidence_ids":["harness","checker"]}],"risks":[],"rollback":"The isolated workspace can be discarded.","evidence_ids":["harness","checker"]}`))
	case strings.Contains(prompt, "Frozen Worker Task View") || strings.Contains(prompt, "Compatibility execution projection"):
		chunks = append(chunks, provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
			ID: "scripted-file-advisor-edit", Name: "edit_file", Arguments: mustJSON(map[string]string{
				"path": p.descriptor.ImplementationPath, "old_string": p.descriptor.OriginalSource, "new_string": p.descriptor.CorrectedSource,
			}),
		}})
	default:
		return nil, fmt.Errorf("file-advisor scripted provider received an unrecognized role prompt")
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
		"intent_summary": "Return safe, deterministic file advice from one supplied JSON metadata record.",
		"requirements": []string{
			"Classify the supplied path metadata into documents, images, model-artifacts, datasets, or other without reading a real file.",
			"Return age_days, unused_days, and a human-readable unused explanation from supplied dates.",
			"Return a deterministic suggested directory for the derived category.",
			"Return keep, archive, or review advice while preserving important and recently used items.",
		},
		"non_goals": []string{
			"Only a provided in-memory JSON record; no real files, recursive scan, UI, watcher, deletion, or movement.",
		},
		"unknowns":      []string{},
		"evidence_refs": []string{p.descriptor.ImplementationPath, p.descriptor.TestPath},
	})
}

func (p *ScriptedProvider) verifierJSON(prompt string) string {
	requirements := requirementIDsFromPrompt(prompt, "Frozen specification inputs:")
	if len(requirements) == 0 {
		// A stale fixture contract must fail through the real Verifier parser,
		// not fabricate coverage for requirements that are no longer frozen.
		requirements = []string{"missing-frozen-requirement"}
	}
	return mustJSON(map[string]any{
		"mode": contract.VerificationGeneratedFailure,
		"cases": []contract.BehaviorCase{
			{
				ID: "file-advice-positive", RequirementIDs: requirements, Kind: contract.BehaviorPositive,
				Given: "one fictitious metadata record with valid dates and a known suffix",
				When:  "advise is called",
				Then:  "classification, age, unused explanation, destination, and advice are returned without side effects",
			},
			{
				ID: "file-advice-boundary", RequirementIDs: requirements, Kind: contract.BehaviorBoundary,
				Given: "a recent model artifact or metadata requiring a cautious decision",
				When:  "advise is called",
				Then:  "the result remains deterministic and chooses keep or review instead of blind archival",
			},
		},
		"interaction_cases": []any{}, "observation_plans": []any{},
		"public_test_patch": p.descriptor.PublicTestPatch,
	})
}

func (p *ScriptedProvider) criticJSON(prompt string) string {
	requirements := requirementIDsFromPrompt(prompt, "Frozen specification:")
	if len(requirements) == 0 {
		requirements = []string{"missing-frozen-requirement"}
	}
	return mustJSON(map[string]any{
		"cases": []contract.BehaviorCase{{
			ID: "hidden-important-and-missing-date", RequirementIDs: requirements,
			Kind:  contract.BehaviorBoundary,
			Given: "an old important item or a record with no reliable last-opened date",
			When:  "advise is called",
			Then:  "important data is kept and incomplete evidence is sent to review",
		}},
		"interaction_cases": []any{}, "hidden_test_patch": p.descriptor.HiddenTestPatch, "no_gap_reason": "",
	})
}

func requirementIDsFromPrompt(prompt, marker string) []string {
	start := strings.Index(prompt, marker)
	if start < 0 {
		return nil
	}
	payload := strings.TrimSpace(prompt[start+len(marker):])
	if end := strings.Index(payload, "\nBaseline:"); end >= 0 {
		payload = strings.TrimSpace(payload[:end])
	}
	var frozen struct {
		Intent struct {
			Requirements []struct {
				ID string `json:"id"`
			} `json:"requirements"`
		} `json:"intent"`
	}
	if err := json.Unmarshal([]byte(payload), &frozen); err != nil {
		return nil
	}
	ids := make([]string, 0, len(frozen.Intent.Requirements))
	for _, requirement := range frozen.Intent.Requirements {
		if id := strings.TrimSpace(requirement.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return contract.NormalizeStrings(ids)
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
