package semantic

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
)

type CompileResult struct {
	Program             BehaviorProgram           `json:"program"`
	ProgramSHA256       string                    `json:"program_sha256"` // Compatibility alias for AuditSHA256.
	SemanticHashVersion string                    `json:"semantic_hash_version"`
	SemanticSHA256      string                    `json:"semantic_sha256"`
	AuditSHA256         string                    `json:"audit_sha256"`
	GraphSHA256         string                    `json:"graph_sha256"`
	Coverage            RequirementCoverageMatrix `json:"coverage"`
	CoverageSHA256      string                    `json:"coverage_sha256"`
}

func Compile(requirements RequirementRevision, acceptance AcceptanceRevision, implementation Implementation) (CompileResult, error) {
	p := Normalize(BehaviorProgram{Requirement: requirements, Acceptance: acceptance, Implementation: implementation})
	if err := Validate(p); err != nil {
		return CompileResult{}, err
	}
	p.Execution = executionGraph(p)
	p = Normalize(p)
	coverage, err := BuildRequirementCoverageMatrix(p)
	if err != nil {
		return CompileResult{}, err
	}
	coverageHash, err := contract.SHA256(coverage)
	if err != nil {
		return CompileResult{}, err
	}
	meaning, err := semanticProjection(p)
	if err != nil {
		return CompileResult{}, err
	}
	semanticHash, err := contract.SHA256(meaning)
	if err != nil {
		return CompileResult{}, err
	}
	p.ID = "program-" + semanticHash[:16]
	auditHash, err := contract.SHA256(p)
	if err != nil {
		return CompileResult{}, err
	}
	graphHash, err := contract.SHA256(p.Execution)
	if err != nil {
		return CompileResult{}, err
	}
	return CompileResult{
		Program: p, ProgramSHA256: auditHash, SemanticHashVersion: SemanticHashVersion, SemanticSHA256: semanticHash,
		AuditSHA256: auditHash, GraphSHA256: graphHash, Coverage: coverage, CoverageSHA256: coverageHash,
	}, nil
}

func Validate(p Program) error {
	p = Normalize(p)
	if p.Requirement.Status != Frozen || p.Acceptance.Status != Frozen {
		return fmt.Errorf("requirements and acceptance must be frozen")
	}
	if p.Requirement.ID == "" || p.Acceptance.ID == "" {
		return fmt.Errorf("revision ids are required")
	}
	if p.Acceptance.RequirementRevisionID != p.Requirement.ID {
		return fmt.Errorf("acceptance revision does not reference requirement revision")
	}
	if len(p.Requirement.Unknowns) > 0 {
		return fmt.Errorf("high-impact unknowns remain unresolved")
	}
	known := map[string]bool{}
	for _, r := range p.Requirement.Requirements {
		if r.ID == "" || r.Description == "" || known[r.ID] {
			return fmt.Errorf("invalid or duplicate requirement %q", r.ID)
		}
		known[r.ID] = true
	}
	if len(known) == 0 {
		return fmt.Errorf("at least one requirement is required")
	}
	caseIDs := map[string]bool{}
	covered := map[string]bool{}
	for _, c := range p.Acceptance.Cases {
		if c.ID == "" || caseIDs[c.ID] || c.Given == "" || c.When == "" || c.Then == "" {
			return fmt.Errorf("invalid behavior case %q", c.ID)
		}
		caseIDs[c.ID] = true
		for _, id := range c.RequirementIDs {
			if !known[id] {
				return fmt.Errorf("behavior case %q references unknown requirement %q", c.ID, id)
			}
			covered[id] = true
		}
	}
	for id := range known {
		if !covered[id] {
			return fmt.Errorf("requirement %q has no behavior case", id)
		}
	}
	asserted := map[string]bool{}
	for _, a := range p.Acceptance.Assertions {
		if a.ID == "" || a.Description == "" || a.Expected == "" || len(a.BehaviorIDs) == 0 {
			return fmt.Errorf("invalid acceptance assertion %q", a.ID)
		}
		for _, id := range a.RequirementIDs {
			if !known[id] {
				return fmt.Errorf("assertion %q references unknown requirement %q", a.ID, id)
			}
			asserted[id] = true
		}
		for _, id := range a.BehaviorIDs {
			if !caseIDs[id] {
				return fmt.Errorf("assertion %q references unknown behavior %q", a.ID, id)
			}
		}
	}
	for id := range known {
		if !asserted[id] {
			return fmt.Errorf("requirement %q has no assertion", id)
		}
	}
	if err := validateInteractions(p.Acceptance, known, caseIDs); err != nil {
		return err
	}
	if p.Implementation.Kind != "pure_function" && p.Implementation.Kind != "repository_change" {
		return fmt.Errorf("unsupported implementation kind %q", p.Implementation.Kind)
	}
	if _, err := BuildRequirementCoverageMatrix(p); err != nil {
		return err
	}
	return nil
}

func executionGraph(p Program) []TaskNode {
	nodes := []TaskNode{
		{ID: "inspect", Kind: "inspect"},
		{ID: "verify-acceptance", Kind: "verify", DependsOn: []string{"inspect"}},
		{ID: "implement", Kind: p.Implementation.Kind, DependsOn: []string{"verify-acceptance"}},
		{ID: "run", Kind: "run", DependsOn: []string{"implement"}},
	}
	assertDependency := "run"
	if len(p.Acceptance.ObservationPlans) > 0 {
		nodes = append(nodes, TaskNode{ID: "observe", Kind: "observe", DependsOn: []string{"run"}})
		assertDependency = "observe"
	}
	nodes = append(nodes,
		TaskNode{ID: "assert", Kind: "assert", DependsOn: []string{assertDependency}},
		TaskNode{ID: "review", Kind: "review", DependsOn: []string{"assert"}},
		TaskNode{ID: "deliver", Kind: "deliver", DependsOn: []string{"review"}},
	)
	return nodes
}

func IsPure(p Program) bool { return strings.TrimSpace(p.Implementation.Kind) == "pure_function" }

func validateInteractions(acceptance AcceptanceRevision, requirements, behaviorCases map[string]bool) error {
	if len(acceptance.InteractionCases) == 0 && len(acceptance.ObservationPlans) == 0 {
		return nil
	}
	plans := make(map[string]ObservationPlan, len(acceptance.ObservationPlans))
	for _, plan := range acceptance.ObservationPlans {
		if plan.ID == "" || plans[plan.ID].ID != "" {
			return fmt.Errorf("invalid or duplicate observation plan %q", plan.ID)
		}
		if plan.Target != TargetWeb && plan.Target != TargetWindows {
			return fmt.Errorf("observation plan %q has unsupported target %q", plan.ID, plan.Target)
		}
		if plan.StartCommandID == "" || len(plan.CaseIDs) == 0 {
			return fmt.Errorf("observation plan %q requires a trusted command id and cases", plan.ID)
		}
		plans[plan.ID] = plan
	}
	caseIDs := make(map[string]bool, len(acceptance.InteractionCases))
	for _, interaction := range acceptance.InteractionCases {
		if interaction.ID == "" || caseIDs[interaction.ID] {
			return fmt.Errorf("invalid or duplicate interaction case %q", interaction.ID)
		}
		caseIDs[interaction.ID] = true
		plan, ok := plans[interaction.PlanID]
		if !ok {
			return fmt.Errorf("interaction case %q references unknown observation plan %q", interaction.ID, interaction.PlanID)
		}
		if len(interaction.RequirementIDs) == 0 || len(interaction.BehaviorIDs) == 0 || len(interaction.Assertions) == 0 {
			return fmt.Errorf("interaction case %q is incomplete", interaction.ID)
		}
		for _, id := range interaction.RequirementIDs {
			if !requirements[id] {
				return fmt.Errorf("interaction case %q references unknown requirement %q", interaction.ID, id)
			}
		}
		for _, id := range interaction.BehaviorIDs {
			if !behaviorCases[id] {
				return fmt.Errorf("interaction case %q references unknown behavior %q", interaction.ID, id)
			}
		}
		if err := validateInteractionCase(interaction, plan.Target); err != nil {
			return fmt.Errorf("interaction case %q: %w", interaction.ID, err)
		}
	}
	for _, plan := range plans {
		for _, id := range plan.CaseIDs {
			if !caseIDs[id] {
				return fmt.Errorf("observation plan %q references unknown interaction case %q", plan.ID, id)
			}
		}
	}
	return nil
}

func validateInteractionCase(interaction InteractionCase, target InteractionTarget) error {
	if target == TargetWeb {
		if len(interaction.Actions) == 0 || interaction.Actions[0].Kind != ActionNavigate {
			return fmt.Errorf("web actions must begin with navigate")
		}
		navigations := 0
		for _, action := range interaction.Actions {
			if action.Kind == ActionNavigate {
				navigations++
			}
		}
		if navigations != 1 {
			return fmt.Errorf("web actions require exactly one initial navigate")
		}
	}
	actionIDs := map[string]bool{}
	for _, action := range interaction.Actions {
		if action.ID == "" || actionIDs[action.ID] {
			return fmt.Errorf("invalid or duplicate action %q", action.ID)
		}
		actionIDs[action.ID] = true
		switch action.Kind {
		case ActionNavigate:
			if target != TargetWeb || !safeLoopbackPath(action.Path) {
				return fmt.Errorf("navigate requires a relative web path")
			}
		case ActionInvoke, ActionClick, ActionFill, ActionSetValue:
			if !selectorAvailable(action.Selector, target) {
				return fmt.Errorf("action %q requires an accessible selector", action.ID)
			}
		case ActionPress:
			if !safeKey(action.Key) {
				return fmt.Errorf("action %q has unsupported key %q", action.ID, action.Key)
			}
		case ActionWait:
			if action.WaitMillis < 1 || action.WaitMillis > 30000 {
				return fmt.Errorf("action %q wait is outside the allowed range", action.ID)
			}
		default:
			return fmt.Errorf("unsupported action %q", action.Kind)
		}
	}
	assertionIDs := map[string]bool{}
	assertionsBySelector := map[string]InteractionAssertionKind{}
	for _, assertion := range interaction.Assertions {
		if assertion.ID == "" || assertionIDs[assertion.ID] {
			return fmt.Errorf("invalid or duplicate assertion %q", assertion.ID)
		}
		assertionIDs[assertion.ID] = true
		if !selectorAvailable(assertion.Selector, target) {
			return fmt.Errorf("assertion %q requires an accessible selector", assertion.ID)
		}
		selectorKey := selectorIdentity(assertion.Selector)
		if previous := assertionsBySelector[selectorKey]; previous != "" &&
			(previous == AssertionNotExists || assertion.Kind == AssertionNotExists) && previous != assertion.Kind {
			return fmt.Errorf("assertion %q is contradictory with another assertion for the same selector", assertion.ID)
		}
		assertionsBySelector[selectorKey] = assertion.Kind
		switch assertion.Kind {
		case AssertionExists, AssertionNotExists:
			if assertion.Property != "" || assertion.Expected != "" {
				return fmt.Errorf("assertion %q is presence-only and cannot compare a property or expected value", assertion.ID)
			}
		case AssertionEquals, AssertionContains:
			if assertion.Expected == "" {
				return fmt.Errorf("assertion %q requires an expected value", assertion.ID)
			}
		case AssertionProperty:
			if !safeProperty(assertion.Property) || assertion.Expected == "" {
				return fmt.Errorf("assertion %q requires an allowed property and expected value", assertion.ID)
			}
		default:
			return fmt.Errorf("unsupported assertion %q", assertion.Kind)
		}
		if assertion.Property != "" && !safeProperty(assertion.Property) {
			return fmt.Errorf("assertion %q has unsupported property %q", assertion.ID, assertion.Property)
		}
	}
	return nil
}

func safeLoopbackPath(path string) bool {
	path = strings.TrimSpace(path)
	return strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && !strings.Contains(path, "://") && !strings.ContainsAny(path, "\r\n")
}

func selectorAvailable(selector InteractionSelector, target InteractionTarget) bool {
	if target == TargetWindows {
		return selector.AutomationID != "" || selector.Role != "" || selector.Name != ""
	}
	return selector.AutomationID != "" || selector.TestID != "" || selector.Role != "" || selector.Name != ""
}

func selectorIdentity(selector InteractionSelector) string {
	if selector.AutomationID != "" {
		return "automation_id:" + selector.AutomationID
	}
	if selector.TestID != "" {
		return "test_id:" + selector.TestID
	}
	return "role:" + selector.Role + "|name:" + selector.Name
}

func safeKey(key string) bool {
	switch strings.TrimSpace(key) {
	case "Enter", "Escape", "Tab", "Space", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Backspace", "Delete":
		return true
	default:
		return false
	}
}

func safeProperty(property string) bool {
	switch strings.TrimSpace(property) {
	case "text", "value", "name", "role", "enabled", "checked", "selected", "visible", "url", "count":
		return true
	default:
		return false
	}
}
