package graph

import (
	"errors"
	"fmt"
	"sort"
)

type ContextView struct {
	Role     Role           `json:"role"`
	Profile  UserProfile    `json:"profile"`
	Task     FrozenTask     `json:"task"`
	Evidence []Evidence     `json:"evidence"`
	Contract PromptContract `json:"contract"`
}

func BuildContext(role Role, profile UserProfile, task FrozenTask, graph *EvidenceGraph, contract PromptContract) (ContextView, error) {
	if err := validateContract(role, contract); err != nil {
		return ContextView{}, err
	}
	if profile == "" {
		profile = Guided
	}
	if graph == nil {
		return ContextView{}, errors.New("evidence graph is required")
	}
	allowed := make(map[string]bool, len(contract.VisibleEvidence))
	for _, id := range contract.VisibleEvidence {
		allowed[id] = true
	}
	var visible []Evidence
	for _, item := range graph.List() {
		if allowed[item.ID] {
			visible = append(visible, item)
		}
	}
	sort.Slice(visible, func(i, j int) bool { return visible[i].ID < visible[j].ID })
	return ContextView{Role: role, Profile: profile, Task: task.Normalize(), Evidence: visible, Contract: contract}, nil
}

func validateContract(role Role, contract PromptContract) error {
	if role == "" || contract.Role != role {
		return errors.New("prompt role mismatch")
	}
	if contract.OutputSchema == "" {
		return fmt.Errorf("%s prompt must declare output schema", role)
	}
	if len(contract.ForbiddenPowers) == 0 {
		return fmt.Errorf("%s prompt must declare forbidden powers", role)
	}
	for _, id := range contract.HiddenEvidenceIDs {
		for _, visible := range contract.VisibleEvidence {
			if id == visible {
				return fmt.Errorf("evidence %q is both hidden and visible", id)
			}
		}
	}
	if role == RoleBuilder {
		for _, power := range contract.ForbiddenPowers {
			if power == "modify-acceptance" || power == "declare-success" {
				return nil
			}
		}
		return errors.New("builder must forbid acceptance changes and success claims")
	}
	if role == RoleChecker {
		for _, power := range contract.AllowedTools {
			if power == "write-file" || power == "edit-file" {
				return errors.New("checker cannot have write tools")
			}
		}
	}
	return nil
}
