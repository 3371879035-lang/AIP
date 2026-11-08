// Package work owns the user-meaning and persistent-work records used by AIP.
package work

import (
	"fmt"
	"strings"
)

// ContractDraft contains only user-meaningful outcomes and constraints.
// Implementation choices such as language, algorithm, command, or file layout
// do not belong here unless a later explicit contract field represents a real
// user or repository requirement.
type ContractDraft struct {
	Goal                string   `json:"goal"`
	ObservableResults   []string `json:"observable_results"`
	Constraints         []string `json:"constraints,omitempty"`
	NonGoals            []string `json:"non_goals,omitempty"`
	UnresolvedDecisions []string `json:"unresolved_decisions,omitempty"`
	CandidateOnly       bool     `json:"candidate_only,omitempty"`
}

// Clone preserves optional drafts and isolates their mutable lists.
func (draft *ContractDraft) Clone() *ContractDraft {
	if draft == nil {
		return nil
	}
	copy := *draft
	copy.ObservableResults = append([]string(nil), draft.ObservableResults...)
	copy.Constraints = append([]string(nil), draft.Constraints...)
	copy.NonGoals = append([]string(nil), draft.NonGoals...)
	copy.UnresolvedDecisions = append([]string(nil), draft.UnresolvedDecisions...)
	return &copy
}

// ValidateDraft checks mechanical completeness without classifying user text.
func ValidateDraft(draft ContractDraft) error {
	if err := ValidateProvisionalDraft(draft); err != nil {
		return err
	}
	if len(draft.ObservableResults) == 0 {
		return fmt.Errorf("task contract requires at least one observable result")
	}
	return nil
}

// ValidateProvisionalDraft checks a conversation-stage understanding. It may
// still lack observable results while AIP is asking one genuine question; a
// Run must pass the stricter ValidateDraft before work can begin.
func ValidateProvisionalDraft(draft ContractDraft) error {
	if strings.TrimSpace(draft.Goal) == "" {
		return fmt.Errorf("task contract goal is required")
	}
	for _, field := range []struct {
		name   string
		values []string
	}{
		{name: "observable_results", values: draft.ObservableResults},
		{name: "constraints", values: draft.Constraints},
		{name: "non_goals", values: draft.NonGoals},
		{name: "unresolved_decisions", values: draft.UnresolvedDecisions},
	} {
		for index, value := range field.values {
			if strings.TrimSpace(value) == "" {
				return fmt.Errorf("task contract %s[%d] must not be blank", field.name, index)
			}
		}
	}
	return nil
}
