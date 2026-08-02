// Package runtime compiles approved AIP semantics into a deterministic program.
package runtime

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/intent"
	"reasonix/internal/aip/scope"
)

type ChangeProposal struct {
	IntentSummary  string
	Requirements   []string
	NonGoals       []string
	CandidatePaths []string
	EvidenceRefs   []string
	Unknowns       []string
}

type CompileInput struct {
	Brief           contract.IdeaBrief
	Intent          contract.IntentDraft
	Acceptance      contract.AcceptanceBundle
	Proposal        ChangeProposal
	Scope           contract.ScopeProposal
	Approval        contract.ScopeApproval
	CurrentSnapshot string
}

type CompileManifest struct {
	Version          string   `json:"version"`
	ProgramSHA256    string   `json:"program_sha256"`
	IntentSHA256     string   `json:"intent_sha256"`
	AcceptanceSHA256 string   `json:"acceptance_sha256"`
	ScopeSHA256      string   `json:"scope_sha256"`
	UserConfirmed    []string `json:"user_confirmed"`
	ProjectEvidence  []string `json:"project_evidence"`
	ModelSuggestions []string `json:"model_suggestions"`
	RuntimeGenerated []string `json:"runtime_generated"`
}

func Compile(in CompileInput) (contract.Program, CompileManifest, error) {
	brief := contract.NormalizeBrief(in.Brief)
	scopeProposal := contract.NormalizeScope(in.Scope)
	if err := scope.ValidateApproval(scopeProposal, in.Approval, in.CurrentSnapshot); err != nil {
		return contract.Program{}, CompileManifest{}, err
	}
	if scopeProposal.Risk == contract.ScopeHigh || len(scopeProposal.BlockedReasons) > 0 {
		return contract.Program{}, CompileManifest{}, errors.New("cannot compile blocked scope")
	}
	scopeHash, err := contract.SHA256(scopeProposal)
	if err != nil {
		return contract.Program{}, CompileManifest{}, err
	}
	var requirements []contract.Requirement
	var assertions []contract.Assertion
	var intentHash, acceptanceHash string
	intentDraft := contract.NormalizeIntentDraft(in.Intent)
	acceptance := contract.NormalizeAcceptanceBundle(in.Acceptance)
	if intentDraft.ID != "" {
		intentHash, err = contract.SHA256(intentDraft)
		if err != nil {
			return contract.Program{}, CompileManifest{}, err
		}
		if acceptance.IntentSHA256 != "" && acceptance.IntentSHA256 != intentHash {
			return contract.Program{}, CompileManifest{}, errors.New("acceptance bundle intent hash does not match intent draft")
		}
		acceptance.IntentSHA256 = intentHash
		if acceptance.ScopeSHA256 != "" {
			if acceptance.ScopeSHA256 != scopeHash {
				return contract.Program{}, CompileManifest{}, errors.New("acceptance bundle scope hash does not match approved scope")
			}
		}
		acceptance.ScopeSHA256 = scopeHash
		if readiness := intent.CheckReadiness(intentDraft, acceptance); !readiness.Ready {
			return contract.Program{}, CompileManifest{}, fmt.Errorf("intent is not ready: %s", strings.Join(readiness.BlockingReasons, "; "))
		}
		for _, requirement := range intentDraft.Requirements {
			requirements = append(requirements, contract.Requirement{ID: requirement.ID, Description: requirement.Description})
		}
		for _, criterion := range acceptance.Criteria {
			assertions = append(assertions, contract.Assertion{
				ID: criterion.ID, RequirementIDs: criterion.RequirementIDs, Kind: criterion.Kind,
				CommandID: criterion.CommandID, Description: criterion.Description,
			})
		}
		acceptanceHash, err = contract.SHA256(acceptance)
		if err != nil {
			return contract.Program{}, CompileManifest{}, err
		}
	} else {
		requirementText := contract.NormalizeStrings(append(append([]string{}, brief.Requirements...), in.Proposal.Requirements...))
		if len(requirementText) == 0 {
			return contract.Program{}, CompileManifest{}, errors.New("program requires at least one confirmed requirement")
		}
		for i, text := range requirementText {
			requirements = append(requirements, contract.Requirement{ID: fmt.Sprintf("req-%03d", i+1), Description: text})
		}
	}
	requirementIDs := make([]string, len(requirements))
	for i := range requirements {
		requirementIDs[i] = requirements[i].ID
	}
	capability := contract.Capability{
		ID:          "cap-approved-scope",
		ReadPaths:   scopeProposal.ReadPaths,
		WritePaths:  scopeProposal.WritePaths,
		CreatePaths: scopeProposal.CreatePaths,
		CommandIDs:  scopeProposal.CommandIDs,
	}
	tasks := deterministicTasks(requirementIDs, capability.ID)
	if len(assertions) == 0 {
		assertions = deterministicAssertions(requirements, scopeProposal.CommandIDs)
	}
	program := contract.NormalizeProgram(contract.Program{
		Version:      contract.Version,
		State:        contract.StateCompiled,
		Outcome:      firstNonEmpty(intentDraft.Goal, in.Proposal.IntentSummary, brief.IntentSummary),
		Requirements: requirements,
		NonGoals:     contract.NormalizeStrings(append(append([]string{}, brief.NonGoals...), in.Proposal.NonGoals...)),
		Capabilities: []contract.Capability{capability},
		Tasks:        tasks,
		Assertions:   assertions,
		FailurePolicy: contract.FailurePolicy{
			MaxRepairRounds: 2,
			StopOnRepeat:    true,
			StopOnScope:     true,
			StopOnBudget:    true,
		},
		ScopeHash: scopeHash,
	})
	programIDSource := struct {
		BriefID   string `json:"brief_id"`
		ScopeHash string `json:"scope_hash"`
		Outcome   string `json:"outcome"`
	}{brief.ID, scopeHash, program.Outcome}
	idHash, err := contract.SHA256(programIDSource)
	if err != nil {
		return contract.Program{}, CompileManifest{}, err
	}
	program.ID = "program-" + idHash[:16]
	if err := ValidateProgram(program); err != nil {
		return contract.Program{}, CompileManifest{}, err
	}
	programHash, err := contract.SHA256(program)
	if err != nil {
		return contract.Program{}, CompileManifest{}, err
	}
	manifest := CompileManifest{
		Version:          contract.Version,
		ProgramSHA256:    programHash,
		IntentSHA256:     intentHash,
		AcceptanceSHA256: acceptanceHash,
		ScopeSHA256:      scopeHash,
		UserConfirmed:    requirementIDs,
		ProjectEvidence:  contract.NormalizeStrings(append(append([]string{}, brief.EvidenceRefs...), scopeProposal.EvidenceRefs...)),
		ModelSuggestions: contract.NormalizeStrings(append(append([]string{}, in.Proposal.CandidatePaths...), in.Proposal.EvidenceRefs...)),
		RuntimeGenerated: []string{"program.id", "capabilities", "tasks", "assertions", "failure_policy", "scope_hash"},
	}
	return program, manifest, nil
}

func ValidateProgram(program contract.Program) error {
	p := contract.NormalizeProgram(program)
	if p.State != contract.StateCompiled {
		return fmt.Errorf("program state %q is not compiled", p.State)
	}
	requirements := make(map[string]struct{}, len(p.Requirements))
	for _, req := range p.Requirements {
		if req.ID == "" || req.Description == "" {
			return errors.New("requirement id and description are required")
		}
		if _, exists := requirements[req.ID]; exists {
			return fmt.Errorf("duplicate requirement %q", req.ID)
		}
		requirements[req.ID] = struct{}{}
	}
	capabilities := make(map[string]struct{}, len(p.Capabilities))
	commands := make(map[string]struct{})
	for _, capability := range p.Capabilities {
		capabilities[capability.ID] = struct{}{}
		for _, commandID := range capability.CommandIDs {
			commands[commandID] = struct{}{}
		}
	}
	tasks := make(map[string]contract.TaskNode, len(p.Tasks))
	for _, task := range p.Tasks {
		if _, exists := tasks[task.ID]; exists {
			return fmt.Errorf("duplicate task %q", task.ID)
		}
		if _, ok := capabilities[task.CapabilityID]; !ok {
			return fmt.Errorf("task %q references unknown capability %q", task.ID, task.CapabilityID)
		}
		for _, req := range task.RequirementIDs {
			if _, ok := requirements[req]; !ok {
				return fmt.Errorf("task %q references unknown requirement %q", task.ID, req)
			}
		}
		tasks[task.ID] = task
	}
	for _, task := range p.Tasks {
		for _, dependency := range task.DependsOn {
			if _, ok := tasks[dependency]; !ok {
				return fmt.Errorf("task %q references unknown dependency %q", task.ID, dependency)
			}
		}
	}
	if err := detectCycle(tasks); err != nil {
		return err
	}
	covered := make(map[string]bool, len(requirements))
	for _, assertion := range p.Assertions {
		if assertion.Kind != "command" && assertion.Kind != "manual" {
			return fmt.Errorf("assertion %q has unsupported kind %q", assertion.ID, assertion.Kind)
		}
		if assertion.Kind == "command" {
			if _, ok := commands[assertion.CommandID]; !ok {
				return fmt.Errorf("assertion %q references unknown command %q", assertion.ID, assertion.CommandID)
			}
		}
		for _, req := range assertion.RequirementIDs {
			if _, ok := requirements[req]; !ok {
				return fmt.Errorf("assertion %q references unknown requirement %q", assertion.ID, req)
			}
			covered[req] = true
		}
	}
	for req := range requirements {
		if !covered[req] {
			return fmt.Errorf("requirement %q has no assertion", req)
		}
	}
	return nil
}

func deterministicTasks(requirementIDs []string, capabilityID string) []contract.TaskNode {
	kinds := []string{"inspect", "decide", "synthesize", "patch", "run", "assert", "review", "deliver"}
	tasks := make([]contract.TaskNode, 0, len(kinds))
	for i, kind := range kinds {
		node := contract.TaskNode{
			ID:             fmt.Sprintf("task-%02d-%s", i+1, kind),
			Kind:           kind,
			RequirementIDs: append([]string{}, requirementIDs...),
			CapabilityID:   capabilityID,
		}
		if i > 0 {
			node.DependsOn = []string{tasks[i-1].ID}
		}
		tasks = append(tasks, node)
	}
	return tasks
}

func deterministicAssertions(requirements []contract.Requirement, commandIDs []string) []contract.Assertion {
	assertions := make([]contract.Assertion, 0, len(requirements))
	for i, requirement := range requirements {
		assertion := contract.Assertion{
			ID:             fmt.Sprintf("assert-%03d", i+1),
			RequirementIDs: []string{requirement.ID},
			Kind:           "manual",
			Description:    requirement.Description,
		}
		if len(commandIDs) > 0 {
			assertion.Kind = "command"
			assertion.CommandID = commandIDs[0]
		}
		assertions = append(assertions, assertion)
	}
	return assertions
}

func detectCycle(tasks map[string]contract.TaskNode) error {
	visiting := make(map[string]bool, len(tasks))
	visited := make(map[string]bool, len(tasks))
	var visit func(string) error
	visit = func(id string) error {
		if visiting[id] {
			return fmt.Errorf("task graph contains cycle at %q", id)
		}
		if visited[id] {
			return nil
		}
		visiting[id] = true
		for _, dependency := range tasks[id].DependsOn {
			if err := visit(dependency); err != nil {
				return err
			}
		}
		delete(visiting, id)
		visited[id] = true
		return nil
	}
	ids := make([]string, 0, len(tasks))
	for id := range tasks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
