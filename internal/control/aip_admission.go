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
	return "Request AIP task execution only when the user wants observable state-changing work. Describe the goal, outcomes, non-goals, unknowns, and evidence only. Do not choose programming languages, algorithms, files, commands, permissions, or claim success."
}

func (t *aipTaskAdmissionTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type":"object",
  "properties":{
    "intent_summary":{"type":"string","description":"Concise statement of what the user wants accomplished."},
    "requirements":{"type":"array","items":{"type":"string"},"description":"Observable outcomes and user requirements."},
    "non_goals":{"type":"array","items":{"type":"string"},"description":"Explicit exclusions or boundaries stated by the user."},
    "unknowns":{"type":"array","items":{"type":"string"},"description":"Only unresolved value, scope, authority, prerequisite, or acceptance questions."},
    "evidence_refs":{"type":"array","items":{"type":"string"},"description":"References already supplied by the user or read during this turn."}
  },
  "required":["intent_summary","requirements"],
  "additionalProperties":false
}`)
}

func (t *aipTaskAdmissionTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		IntentSummary string   `json:"intent_summary"`
		Requirements  []string `json:"requirements"`
		NonGoals      []string `json:"non_goals"`
		Unknowns      []string `json:"unknowns"`
		EvidenceRefs  []string `json:"evidence_refs"`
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
	stateChangeRequired := true
	brief := contract.NormalizeBrief(contract.IdeaBrief{
		Version: contract.Version, RawRequest: t.rawRequest,
		IntentSummary: input.IntentSummary, StateChangeRequired: &stateChangeRequired, Requirements: input.Requirements,
		NonGoals: input.NonGoals, Unknowns: input.Unknowns, EvidenceRefs: input.EvidenceRefs,
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.brief != nil {
		return "AIP task admission was already recorded for this turn.", nil
	}
	t.brief = &brief
	return "AIP recorded the requested outcome. The host will now validate authority and acceptance before any write-capable execution.", nil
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
