package control

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"reasonix/internal/aip/contract"
)

const aipTaskAdmissionToolName = "aip_enter_task"

const aipInteractionPreferenceToolName = "aip_save_interaction_preference"

// aipTaskAdmissionTool is the single transition from a read-only parent turn
// into AIP Execute. Its arguments describe WHAT the user wants; they cannot
// grant tools, paths, commands, algorithms, or a completion state.
type aipTaskAdmissionTool struct {
	rawRequest string

	mu    sync.Mutex
	brief *contract.IdeaBrief
}

func (t *aipTaskAdmissionTool) Name() string { return aipTaskAdmissionToolName }

func (t *aipTaskAdmissionTool) Description() string {
	return "Request an AIP Run when the work needs cross-step execution, durable progress, risk governance, or verifiable delivery. Read-only work may require a Run. State separately whether the requested outcome changes project or external state. Describe WHAT only; do not choose programming languages, algorithms, files, commands, permissions, or claim success."
}

func (t *aipTaskAdmissionTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type":"object",
  "properties":{
    "intent_summary":{"type":"string","description":"Concise statement of what the user wants accomplished."},
	"state_change_required":{"type":"boolean","description":"Whether the requested outcome itself creates, modifies, deletes, publishes, or otherwise changes project or external state. Running read-only inspection tools does not by itself make this true."},
    "requirements":{"type":"array","items":{"type":"string"},"description":"Observable outcomes and user requirements."},
    "non_goals":{"type":"array","items":{"type":"string"},"description":"Explicit exclusions or boundaries stated by the user."},
    "unknowns":{"type":"array","items":{"type":"string"},"description":"Only unresolved value, scope, authority, prerequisite, or acceptance questions."},
    "evidence_refs":{"type":"array","items":{"type":"string"},"description":"References already supplied by the user or read during this turn."}
  },
  "required":["intent_summary","state_change_required","requirements"],
  "additionalProperties":false
}`)
}

func (t *aipTaskAdmissionTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		IntentSummary       string   `json:"intent_summary"`
		StateChangeRequired *bool    `json:"state_change_required"`
		Requirements        []string `json:"requirements"`
		NonGoals            []string `json:"non_goals"`
		Unknowns            []string `json:"unknowns"`
		EvidenceRefs        []string `json:"evidence_refs"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return "", err
	}
	if strings.TrimSpace(input.IntentSummary) == "" {
		return "", errors.New("AIP task admission requires a non-empty intent summary")
	}
	if len(contract.NormalizeStrings(input.Requirements)) == 0 {
		return "", errors.New("AIP task admission requires at least one observable requirement")
	}
	if input.StateChangeRequired == nil {
		return "", errors.New("AIP task admission requires an explicit state-change fact")
	}
	runRequired := true
	brief := contract.NormalizeBrief(contract.IdeaBrief{
		Version: contract.Version, RawRequest: t.rawRequest,
		IntentSummary: input.IntentSummary, RunRequired: &runRequired, StateChangeRequired: input.StateChangeRequired, Requirements: input.Requirements,
		NonGoals: input.NonGoals, Unknowns: input.Unknowns, EvidenceRefs: input.EvidenceRefs,
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.brief != nil {
		return "AIP task admission was already recorded for this turn.", nil
	}
	t.brief = &brief
	return "AIP recorded the requested outcome. The host will now validate continuity, authority, and acceptance before the Run proceeds.", nil
}

func (*aipTaskAdmissionTool) ReadOnly() bool            { return true }
func (*aipTaskAdmissionTool) PlanModeSafe() bool        { return true }
func (*aipTaskAdmissionTool) HandoffAfterSuccess() bool { return true }

func (t *aipTaskAdmissionTool) Brief() *contract.IdeaBrief {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.brief == nil {
		return nil
	}
	copy := *t.brief
	copy.Requirements = append([]string(nil), t.brief.Requirements...)
	copy.NonGoals = append([]string(nil), t.brief.NonGoals...)
	copy.Unknowns = append([]string(nil), t.brief.Unknowns...)
	copy.EvidenceRefs = append([]string(nil), t.brief.EvidenceRefs...)
	return &copy
}

// aipInteractionPreferenceTool is the parent conversation's only path for
// persisting a user-confirmed communication preference. It cannot affect task
// authority, execution, acceptance, or readiness.
type aipInteractionPreferenceTool struct {
	save func(string, string, string, string) error

	mu    sync.Mutex
	saved bool
}

func (*aipInteractionPreferenceTool) Name() string { return aipInteractionPreferenceToolName }

func (*aipInteractionPreferenceTool) Description() string {
	return "Save an explicit, stable project preference about how AIP should ask questions or present results in future turns. Preserve the user's statement and classify its delivery, explanation, and question-pacing effects. Use unchanged where the user expressed no preference. Do not use this for task requirements, implementation choices, permissions, acceptance criteria, or a style request that applies only to the current turn."
}

func (*aipInteractionPreferenceTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type":"object",
  "properties":{
    "preference":{"type":"string","description":"The user's stable communication preference, stated without task or implementation instructions."},
    "delivery":{"type":"string","enum":["unchanged","compact","normal","detailed"],"description":"How much result detail the user prefers."},
    "explanation":{"type":"string","enum":["unchanged","expert","standard","foundational"],"description":"The user's preferred explanation level."},
    "question_pacing":{"type":"string","enum":["unchanged","default","one-at-a-time"],"description":"Whether AIP should ask at most one question at a time."}
  },
  "required":["preference","delivery","explanation","question_pacing"],
  "additionalProperties":false
}`)
}

func (t *aipInteractionPreferenceTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Preference     string `json:"preference"`
		Delivery       string `json:"delivery"`
		Explanation    string `json:"explanation"`
		QuestionPacing string `json:"question_pacing"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return "", err
	}
	preference := strings.Join(strings.Fields(input.Preference), " ")
	if preference == "" {
		return "", errors.New("AIP interaction preference requires non-empty communication guidance")
	}
	if len([]rune(preference)) > 500 {
		return "", errors.New("AIP interaction preference exceeds 500 characters")
	}
	if t == nil || t.save == nil {
		return "", errors.New("AIP interaction preference store is unavailable")
	}
	input.Delivery = strings.TrimSpace(input.Delivery)
	input.Explanation = strings.TrimSpace(input.Explanation)
	input.QuestionPacing = strings.TrimSpace(input.QuestionPacing)
	if !validPreferenceValue(input.Delivery, "unchanged", "compact", "normal", "detailed") ||
		!validPreferenceValue(input.Explanation, "unchanged", "expert", "standard", "foundational") ||
		!validPreferenceValue(input.QuestionPacing, "unchanged", "default", "one-at-a-time") {
		return "", errors.New("AIP interaction preference contains an unsupported structured value")
	}
	if input.Delivery == "unchanged" && input.Explanation == "unchanged" && input.QuestionPacing == "unchanged" {
		return "", errors.New("AIP interaction preference has no presentation effect")
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.saved {
		return "AIP already saved an interaction preference in this turn.", nil
	}
	if err := t.save(preference, input.Delivery, input.Explanation, input.QuestionPacing); err != nil {
		return "", err
	}
	t.saved = true
	return "AIP saved the project interaction preference. Continue with a brief confirmation to the user.", nil
}

func (*aipInteractionPreferenceTool) ReadOnly() bool     { return true }
func (*aipInteractionPreferenceTool) PlanModeSafe() bool { return true }

func validPreferenceValue(value string, allowed ...string) bool {
	value = strings.TrimSpace(value)
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}
