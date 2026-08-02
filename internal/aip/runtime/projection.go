package runtime

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/semantic"
)

// ProjectionManifest binds the compatibility execution view to the canonical
// source that produced it. It is runtime evidence, never model output.
type ProjectionManifest struct {
	SemanticSHA256 string `json:"semantic_sha256"`
	AuditSHA256    string `json:"audit_sha256"`
	GraphSHA256    string `json:"graph_sha256"`
	ScopeSHA256    string `json:"scope_sha256"`
}

// ProjectExecution is the only supported path from Canonical Program v1 to
// the legacy runtime structure. The approved scope must exactly match the
// permissions frozen in the canonical implementation.
func ProjectExecution(compiled semantic.CompileResult, approved contract.ScopeProposal) (contract.Program, ProjectionManifest, error) {
	canonical := semantic.Normalize(compiled.Program)
	if err := semantic.Validate(canonical); err != nil {
		return contract.Program{}, ProjectionManifest{}, fmt.Errorf("canonical program invalid: %w", err)
	}
	if canonical.Implementation.Kind != "repository_change" || len(canonical.Implementation.Repository) != 1 {
		return contract.Program{}, ProjectionManifest{}, fmt.Errorf("execution projection requires exactly one repository_change")
	}
	change := canonical.Implementation.Repository[0]
	writePaths := change.WritePaths
	if len(writePaths) == 0 {
		writePaths = change.AllowedPaths
	}
	scope := contract.NormalizeScope(approved)
	if scope.Risk == contract.ScopeHigh || len(scope.BlockedReasons) > 0 {
		return contract.Program{}, ProjectionManifest{}, fmt.Errorf("cannot project blocked scope")
	}
	if !sameStrings(scope.ReadPaths, change.ReadPaths) || !sameStrings(scope.WritePaths, writePaths) || !sameStrings(scope.CreatePaths, change.CreatePaths) {
		return contract.Program{}, ProjectionManifest{}, fmt.Errorf("approved scope differs from canonical permissions")
	}
	scopeHash, err := contract.SHA256(scope)
	if err != nil {
		return contract.Program{}, ProjectionManifest{}, err
	}

	requirements := make([]contract.Requirement, 0, len(canonical.Requirement.Requirements))
	requirementIDs := make([]string, 0, len(canonical.Requirement.Requirements))
	for _, item := range canonical.Requirement.Requirements {
		requirements = append(requirements, contract.Requirement{ID: item.ID, Description: item.Description})
		requirementIDs = append(requirementIDs, item.ID)
	}
	capability := contract.Capability{
		ID: "cap-canonical", ReadPaths: scope.ReadPaths, WritePaths: scope.WritePaths,
		CreatePaths: scope.CreatePaths, CommandIDs: scope.CommandIDs,
	}
	tasks := make([]contract.TaskNode, 0, len(canonical.Execution))
	for _, node := range canonical.Execution {
		tasks = append(tasks, contract.TaskNode{
			ID: node.ID, Kind: node.Kind, DependsOn: node.DependsOn,
			RequirementIDs: requirementIDs, CapabilityID: capability.ID,
		})
	}
	assertions := make([]contract.Assertion, 0, len(canonical.Acceptance.Assertions))
	for _, item := range canonical.Acceptance.Assertions {
		kind := strings.TrimSpace(item.Mode)
		if kind == "" {
			kind = "manual"
		}
		assertions = append(assertions, contract.Assertion{
			ID: item.ID, RequirementIDs: item.RequirementIDs, Kind: kind,
			CommandID: item.CommandID, Description: item.Description,
		})
	}
	outcome := requirements[0].Description
	program := contract.NormalizeProgram(contract.Program{
		Version: contract.Version, ID: canonical.ID, State: contract.StateCompiled,
		Outcome: outcome, Requirements: requirements, NonGoals: canonical.Requirement.NonGoals,
		Capabilities: []contract.Capability{capability}, Tasks: tasks, Assertions: assertions,
		FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 2, StopOnRepeat: true, StopOnScope: true, StopOnBudget: true},
		ScopeHash:     scopeHash,
	})
	if err := ValidateProgram(program); err != nil {
		return contract.Program{}, ProjectionManifest{}, err
	}
	return program, ProjectionManifest{
		SemanticSHA256: compiled.SemanticSHA256, AuditSHA256: compiled.AuditSHA256,
		GraphSHA256: compiled.GraphSHA256, ScopeSHA256: scopeHash,
	}, nil
}

func sameStrings(left, right []string) bool {
	left = contract.NormalizeStrings(left)
	right = contract.NormalizeStrings(right)
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
