// Package intent validates user-visible outcomes before code execution begins.
package intent

import (
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
)

type Readiness struct {
	Ready           bool
	BlockingReasons []string
	Question        *contract.IntentUnknown
}

func CheckReadiness(draft contract.IntentDraft, bundle contract.AcceptanceBundle) Readiness {
	draft = contract.NormalizeIntentDraft(draft)
	bundle = contract.NormalizeAcceptanceBundle(bundle)
	for i := range draft.Unknowns {
		if draft.Unknowns[i].Impact == contract.ImpactHigh {
			question := draft.Unknowns[i]
			return Readiness{BlockingReasons: []string{"high-impact unknown " + question.ID + " is unresolved"}, Question: &question}
		}
	}
	var reasons []string
	if draft.ID == "" {
		reasons = append(reasons, "intent id is required")
	}
	if draft.Goal == "" {
		reasons = append(reasons, "user-visible goal is required")
	}
	if len(draft.ObservableOutcomes) == 0 {
		reasons = append(reasons, "at least one observable outcome is required")
	}
	if len(draft.Requirements) == 0 {
		reasons = append(reasons, "at least one requirement is required")
	}
	if bundle.IntentID != draft.ID {
		reasons = append(reasons, "acceptance bundle does not match intent")
	}
	if !bundle.Frozen {
		reasons = append(reasons, "acceptance bundle is not frozen")
	}
	requirements := make(map[string]bool, len(draft.Requirements))
	for _, requirement := range draft.Requirements {
		if requirement.ID == "" || requirement.Description == "" {
			reasons = append(reasons, "requirement id and description are required")
			continue
		}
		requirements[requirement.ID] = false
	}
	for _, criterion := range bundle.Criteria {
		if criterion.ID == "" || criterion.Description == "" {
			reasons = append(reasons, "acceptance criterion id and description are required")
		}
		if criterion.Kind != "command" && criterion.Kind != "manual" {
			reasons = append(reasons, fmt.Sprintf("acceptance criterion %s has unsupported kind", criterion.ID))
		}
		if criterion.Kind == "command" && criterion.CommandID == "" {
			reasons = append(reasons, fmt.Sprintf("acceptance criterion %s has no command id", criterion.ID))
		}
		for _, id := range criterion.RequirementIDs {
			if _, ok := requirements[id]; !ok {
				reasons = append(reasons, fmt.Sprintf("acceptance criterion %s references unknown requirement %s", criterion.ID, id))
				continue
			}
			requirements[id] = true
		}
	}
	for _, requirement := range draft.Requirements {
		if !requirements[requirement.ID] {
			reasons = append(reasons, fmt.Sprintf("requirement %s has no acceptance criterion", requirement.ID))
		}
	}
	reasons = contract.NormalizeStrings(reasons)
	return Readiness{Ready: len(reasons) == 0, BlockingReasons: reasons}
}

func ApplyGuidance(draft contract.IntentDraft, decision contract.GuidanceDecision) (contract.IntentDraft, error) {
	draft = contract.NormalizeIntentDraft(draft)
	decision.Version = contract.Version
	decision.IntentID = strings.TrimSpace(decision.IntentID)
	decision.QuestionID = strings.TrimSpace(decision.QuestionID)
	decision.Selected = strings.TrimSpace(decision.Selected)
	decision.Source = strings.TrimSpace(decision.Source)
	decision.Rationale = strings.TrimSpace(decision.Rationale)
	if decision.IntentID != draft.ID || decision.QuestionID == "" || decision.Selected == "" {
		return contract.IntentDraft{}, errors.New("guidance decision does not identify an intent question and selection")
	}
	found := false
	remaining := make([]contract.IntentUnknown, 0, len(draft.Unknowns))
	for _, unknown := range draft.Unknowns {
		if unknown.ID == decision.QuestionID {
			found = true
			continue
		}
		remaining = append(remaining, unknown)
	}
	if !found {
		return contract.IntentDraft{}, fmt.Errorf("guidance question %q is not pending", decision.QuestionID)
	}
	draft.Unknowns = remaining
	draft.Decisions = append(draft.Decisions, decision)
	return contract.NormalizeIntentDraft(draft), nil
}
