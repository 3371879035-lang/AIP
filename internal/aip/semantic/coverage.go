package semantic

import (
	"fmt"
	"sort"
	"strings"
)

const CoverageVersion = "aip.requirement-coverage/v1"

type RequirementCoverage struct {
	RequirementID string   `json:"requirement_id"`
	SourceRefs    []string `json:"source_refs"`
	DecisionIDs   []string `json:"decision_ids,omitempty"`
	BehaviorIDs   []string `json:"behavior_ids"`
	AssertionIDs  []string `json:"assertion_ids"`
	Verification  []string `json:"verification"`
}

type RequirementCoverageMatrix struct {
	Version string                `json:"version"`
	Rows    []RequirementCoverage `json:"rows"`
}

func BuildRequirementCoverageMatrix(program Program) (RequirementCoverageMatrix, error) {
	program = Normalize(program)
	decisionIDs := make(map[string]bool, len(program.Requirement.Source.Decisions))
	for _, decision := range program.Requirement.Source.Decisions {
		decisionIDs[decision.ID] = true
	}
	rows := make([]RequirementCoverage, 0, len(program.Requirement.Requirements))
	for _, requirement := range program.Requirement.Requirements {
		row := RequirementCoverage{
			RequirementID: requirement.ID,
			SourceRefs:    append([]string(nil), requirement.SourceRefs...),
			DecisionIDs:   append([]string(nil), requirement.DecisionIDs...),
		}
		if len(row.SourceRefs) == 0 && strings.TrimSpace(program.Requirement.Source.RawRequest) != "" {
			row.SourceRefs = []string{"source:user-request"}
		}
		if len(row.SourceRefs) == 0 && len(row.DecisionIDs) == 0 {
			return RequirementCoverageMatrix{}, fmt.Errorf("requirement %q has no source or decision provenance", requirement.ID)
		}
		for _, id := range row.DecisionIDs {
			if !decisionIDs[id] {
				return RequirementCoverageMatrix{}, fmt.Errorf("requirement %q references unknown decision %q", requirement.ID, id)
			}
		}
		for _, behavior := range program.Acceptance.Cases {
			if containsID(behavior.RequirementIDs, requirement.ID) {
				row.BehaviorIDs = append(row.BehaviorIDs, behavior.ID)
			}
		}
		for _, assertion := range program.Acceptance.Assertions {
			if !containsID(assertion.RequirementIDs, requirement.ID) {
				continue
			}
			row.AssertionIDs = append(row.AssertionIDs, assertion.ID)
			verification := strings.TrimSpace(assertion.Mode)
			if assertion.CommandID != "" {
				verification += ":" + assertion.CommandID
			}
			if verification != "" {
				row.Verification = append(row.Verification, verification)
			}
		}
		if len(row.BehaviorIDs) == 0 || len(row.AssertionIDs) == 0 || len(row.Verification) == 0 {
			return RequirementCoverageMatrix{}, fmt.Errorf("requirement %q has incomplete behavior, assertion, or verification coverage", requirement.ID)
		}
		row.SourceRefs = normalizeStrings(row.SourceRefs)
		row.DecisionIDs = normalizeStrings(row.DecisionIDs)
		row.BehaviorIDs = normalizeStrings(row.BehaviorIDs)
		row.AssertionIDs = normalizeStrings(row.AssertionIDs)
		row.Verification = normalizeStrings(row.Verification)
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].RequirementID < rows[j].RequirementID })
	return RequirementCoverageMatrix{Version: CoverageVersion, Rows: rows}, nil
}

func containsID(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
