// Package semantic contains the canonical v1 meaning of an AIP program.
// Natural language is an authoring input; these values are the executable
// source of truth after a revision is frozen.
package semantic

import (
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
)

const Version = "aip.reasonix/v1"

const BehaviorProgramAuthority = "behavior_program"

type RevisionStatus string

const (
	Draft     RevisionStatus = "draft"
	Frozen    RevisionStatus = "frozen"
	Executing RevisionStatus = "executing"
	Revised   RevisionStatus = "revised"
)

type SourceRecord struct {
	ID               string           `json:"id,omitempty"`
	RawRequest       string           `json:"raw_request"`
	Facts            []string         `json:"facts"`
	Decisions        []DecisionRecord `json:"decisions"`
	Evidence         []string         `json:"evidence"`
	ExplanationLevel string           `json:"explanation_level,omitempty"`
}

type DecisionAlternative struct {
	Label    string `json:"label"`
	Outcome  string `json:"outcome"`
	Tradeoff string `json:"tradeoff"`
}

type DecisionRecord struct {
	ID            string                `json:"id"`
	Question      string                `json:"question"`
	Selected      string                `json:"selected"`
	Source        string                `json:"source"`
	Rationale     string                `json:"rationale"`
	Outcome       string                `json:"outcome"`
	Tradeoff      string                `json:"tradeoff"`
	Risk          string                `json:"risk"`
	Reversibility string                `json:"reversibility"`
	Evidence      []string              `json:"evidence"`
	Alternatives  []DecisionAlternative `json:"alternatives"`
}

type Requirement struct {
	ID          string                        `json:"id"`
	Description string                        `json:"description"`
	NonGoals    []string                      `json:"non_goals,omitempty"`
	SourceRefs  []string                      `json:"source_refs,omitempty"`
	DecisionIDs []string                      `json:"decision_ids,omitempty"`
	Semantics   contract.RequirementSemantics `json:"semantics,omitempty"`
}

type BehaviorCase struct {
	ID             string   `json:"id"`
	RequirementIDs []string `json:"requirement_ids"`
	Kind           string   `json:"kind"`
	Given          string   `json:"given"`
	When           string   `json:"when"`
	Then           string   `json:"then"`
}

type Acceptance struct {
	ID             string   `json:"id"`
	RequirementIDs []string `json:"requirement_ids"`
	Mode           string   `json:"mode"`
	Description    string   `json:"description"`
	CommandID      string   `json:"command_id,omitempty"`
	Expected       string   `json:"expected"`
	BehaviorIDs    []string `json:"behavior_ids"`
	EvidenceRefs   []string `json:"evidence_refs,omitempty"`
}

type InteractionTarget string

const (
	TargetWeb     InteractionTarget = "web"
	TargetWindows InteractionTarget = "windows"
)

type InteractionActionKind string

const (
	ActionNavigate InteractionActionKind = "navigate"
	ActionInvoke   InteractionActionKind = "invoke"
	ActionClick    InteractionActionKind = "click"
	ActionFill     InteractionActionKind = "fill"
	ActionSetValue InteractionActionKind = "set_value"
	ActionPress    InteractionActionKind = "press"
	ActionWait     InteractionActionKind = "wait"
)

type InteractionAssertionKind string

const (
	AssertionExists    InteractionAssertionKind = "exists"
	AssertionNotExists InteractionAssertionKind = "not_exists"
	AssertionEquals    InteractionAssertionKind = "equals"
	AssertionContains  InteractionAssertionKind = "contains"
	AssertionProperty  InteractionAssertionKind = "property"
)

// InteractionSelector is intentionally semantic rather than backend-native.
// It cannot carry CSS, XPath, JavaScript, screen coordinates, or tool refs.
// Runtime observers resolve it against a fresh accessibility/UIA snapshot.
type InteractionSelector struct {
	AutomationID string `json:"automation_id,omitempty"`
	TestID       string `json:"test_id,omitempty"`
	Role         string `json:"role,omitempty"`
	Name         string `json:"name,omitempty"`
}

type InteractionAction struct {
	ID         string                `json:"id"`
	Kind       InteractionActionKind `json:"kind"`
	Selector   InteractionSelector   `json:"selector,omitempty"`
	Path       string                `json:"path,omitempty"`
	Value      string                `json:"value,omitempty"`
	Key        string                `json:"key,omitempty"`
	WaitMillis int                   `json:"wait_millis,omitempty"`
}

type InteractionAssertion struct {
	ID       string                   `json:"id"`
	Kind     InteractionAssertionKind `json:"kind"`
	Selector InteractionSelector      `json:"selector"`
	Property string                   `json:"property,omitempty"`
	Expected string                   `json:"expected,omitempty"`
}

type InteractionCase struct {
	ID             string                 `json:"id"`
	RequirementIDs []string               `json:"requirement_ids"`
	BehaviorIDs    []string               `json:"behavior_ids"`
	PlanID         string                 `json:"plan_id"`
	Actions        []InteractionAction    `json:"actions"`
	Assertions     []InteractionAssertion `json:"assertions"`
}

type ObservationPlan struct {
	ID             string            `json:"id"`
	Target         InteractionTarget `json:"target"`
	StartCommandID string            `json:"start_command_id"`
	CaseIDs        []string          `json:"case_ids"`
	ManualFallback bool              `json:"manual_fallback"`
}

type RequirementRevision struct {
	ID           string         `json:"id"`
	ParentID     string         `json:"parent_id,omitempty"`
	Version      int            `json:"version"`
	Status       RevisionStatus `json:"status"`
	Source       SourceRecord   `json:"source"`
	Requirements []Requirement  `json:"requirements"`
	NonGoals     []string       `json:"non_goals"`
	Unknowns     []string       `json:"unknowns"`
	RevisionNote string         `json:"revision_note,omitempty"`
}

type AcceptanceRevision struct {
	ID                    string            `json:"id"`
	ParentID              string            `json:"parent_id,omitempty"`
	RequirementRevisionID string            `json:"requirement_revision_id"`
	Status                RevisionStatus    `json:"status"`
	Cases                 []BehaviorCase    `json:"cases"`
	Assertions            []Acceptance      `json:"assertions"`
	InteractionCases      []InteractionCase `json:"interaction_cases,omitempty"`
	ObservationPlans      []ObservationPlan `json:"observation_plans,omitempty"`
	PublicTestSHA256      string            `json:"public_test_sha256,omitempty"`
	HiddenOverlaySHA256   string            `json:"hidden_overlay_sha256,omitempty"`
	RevisionNote          string            `json:"revision_note,omitempty"`
}

type ValueType string

const (
	TypeAny    ValueType = "any"
	TypeBool   ValueType = "bool"
	TypeInt    ValueType = "int"
	TypeString ValueType = "string"
	TypeList   ValueType = "list"
	TypeRecord ValueType = "record"
	TypeOption ValueType = "option"
	TypeResult ValueType = "result"
)

type Expr struct {
	Kind   string          `json:"kind"`
	Type   ValueType       `json:"type"`
	Value  string          `json:"value,omitempty"`
	Name   string          `json:"name,omitempty"`
	Args   []Expr          `json:"args,omitempty"`
	Fields map[string]Expr `json:"fields,omitempty"`
	Then   *Expr           `json:"then,omitempty"`
	Else   *Expr           `json:"else,omitempty"`
}

type TaggedValue struct {
	Tag   string `json:"tag"`
	Value any    `json:"value,omitempty"`
}

type PureFunction struct {
	ID         string               `json:"id"`
	Parameters map[string]ValueType `json:"parameters"`
	Returns    ValueType            `json:"returns"`
	Body       Expr                 `json:"body"`
	Requires   []Expr               `json:"requires,omitempty"`
	Ensures    []Expr               `json:"ensures,omitempty"`
}

type RepositoryChange struct {
	ID             string   `json:"id"`
	TargetBehavior []string `json:"target_behavior"`
	// AllowedPaths is retained for read-only v0.x migration. New programs use
	// the explicit read/write/create sets below.
	AllowedPaths   []string `json:"allowed_paths,omitempty"`
	ReadPaths      []string `json:"read_paths,omitempty"`
	WritePaths     []string `json:"write_paths,omitempty"`
	CreatePaths    []string `json:"create_paths,omitempty"`
	ForbiddenPaths []string `json:"forbidden_paths"`
	Effects        []string `json:"effects"`
}

type Implementation struct {
	Kind          string             `json:"kind"`
	PureFunctions []PureFunction     `json:"pure_functions,omitempty"`
	Repository    []RepositoryChange `json:"repository_changes,omitempty"`
}

type TaskNode struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	DependsOn []string `json:"depends_on,omitempty"`
	Inputs    []string `json:"inputs,omitempty"`
	Outputs   []string `json:"outputs,omitempty"`
}

// BehaviorProgram is the authoritative AIP source after user-visible behavior,
// acceptance, and backend permissions are frozen. Natural-language authoring
// records remain auditable inputs but do not grant execution authority.
type BehaviorProgram struct {
	Version        string              `json:"version"`
	Authority      string              `json:"authority"`
	ID             string              `json:"id"`
	Requirement    RequirementRevision `json:"requirement_revision"`
	Acceptance     AcceptanceRevision  `json:"acceptance_revision"`
	Implementation Implementation      `json:"implementation"`
	Execution      []TaskNode          `json:"execution"`
}

// Program is retained as a source-compatible name while existing v0.x
// artifacts migrate to BehaviorProgram. New code should use BehaviorProgram.
type Program = BehaviorProgram

func Normalize(p Program) Program {
	p.Version = Version
	p.Authority = BehaviorProgramAuthority
	p.Requirement.Status = normalizeStatus(p.Requirement.Status)
	p.Acceptance.Status = normalizeStatus(p.Acceptance.Status)
	p.Requirement.Source.ID = strings.TrimSpace(p.Requirement.Source.ID)
	p.Requirement.Source.RawRequest = strings.TrimSpace(p.Requirement.Source.RawRequest)
	p.Requirement.Source.Facts = normalizeStrings(p.Requirement.Source.Facts)
	p.Requirement.Source.Evidence = normalizeStrings(p.Requirement.Source.Evidence)
	p.Requirement.Source.ExplanationLevel = strings.TrimSpace(p.Requirement.Source.ExplanationLevel)
	for i := range p.Requirement.Source.Decisions {
		decision := &p.Requirement.Source.Decisions[i]
		decision.ID = strings.TrimSpace(decision.ID)
		decision.Question = strings.TrimSpace(decision.Question)
		decision.Selected = strings.TrimSpace(decision.Selected)
		decision.Source = strings.TrimSpace(decision.Source)
		decision.Rationale = strings.TrimSpace(decision.Rationale)
		decision.Outcome = strings.TrimSpace(decision.Outcome)
		decision.Tradeoff = strings.TrimSpace(decision.Tradeoff)
		decision.Risk = strings.TrimSpace(decision.Risk)
		decision.Reversibility = strings.TrimSpace(decision.Reversibility)
		decision.Evidence = normalizeStrings(decision.Evidence)
		for j := range decision.Alternatives {
			decision.Alternatives[j].Label = strings.TrimSpace(decision.Alternatives[j].Label)
			decision.Alternatives[j].Outcome = strings.TrimSpace(decision.Alternatives[j].Outcome)
			decision.Alternatives[j].Tradeoff = strings.TrimSpace(decision.Alternatives[j].Tradeoff)
		}
		sort.Slice(decision.Alternatives, func(a, b int) bool { return decision.Alternatives[a].Label < decision.Alternatives[b].Label })
	}
	sort.Slice(p.Requirement.Source.Decisions, func(i, j int) bool {
		return p.Requirement.Source.Decisions[i].ID < p.Requirement.Source.Decisions[j].ID
	})
	p.Requirement.ID = strings.TrimSpace(p.Requirement.ID)
	p.Requirement.ParentID = strings.TrimSpace(p.Requirement.ParentID)
	p.Requirement.RevisionNote = strings.TrimSpace(p.Requirement.RevisionNote)
	p.Acceptance.ID = strings.TrimSpace(p.Acceptance.ID)
	p.Acceptance.ParentID = strings.TrimSpace(p.Acceptance.ParentID)
	p.Acceptance.RevisionNote = strings.TrimSpace(p.Acceptance.RevisionNote)
	p.Requirement.NonGoals = normalizeStrings(p.Requirement.NonGoals)
	p.Requirement.Unknowns = normalizeStrings(p.Requirement.Unknowns)
	for i := range p.Requirement.Requirements {
		p.Requirement.Requirements[i].ID = strings.TrimSpace(p.Requirement.Requirements[i].ID)
		p.Requirement.Requirements[i].Description = strings.TrimSpace(p.Requirement.Requirements[i].Description)
		p.Requirement.Requirements[i].NonGoals = normalizeStrings(p.Requirement.Requirements[i].NonGoals)
		p.Requirement.Requirements[i].SourceRefs = normalizeStrings(p.Requirement.Requirements[i].SourceRefs)
		p.Requirement.Requirements[i].DecisionIDs = normalizeStrings(p.Requirement.Requirements[i].DecisionIDs)
		p.Requirement.Requirements[i].Semantics = contract.NormalizeRequirementSemantics(p.Requirement.Requirements[i].Semantics)
	}
	sort.Slice(p.Requirement.Requirements, func(i, j int) bool { return p.Requirement.Requirements[i].ID < p.Requirement.Requirements[j].ID })
	for i := range p.Acceptance.Cases {
		p.Acceptance.Cases[i].ID = strings.TrimSpace(p.Acceptance.Cases[i].ID)
		p.Acceptance.Cases[i].RequirementIDs = normalizeStrings(p.Acceptance.Cases[i].RequirementIDs)
		p.Acceptance.Cases[i].Kind = strings.TrimSpace(p.Acceptance.Cases[i].Kind)
		p.Acceptance.Cases[i].Given = strings.TrimSpace(p.Acceptance.Cases[i].Given)
		p.Acceptance.Cases[i].When = strings.TrimSpace(p.Acceptance.Cases[i].When)
		p.Acceptance.Cases[i].Then = strings.TrimSpace(p.Acceptance.Cases[i].Then)
	}
	sort.Slice(p.Acceptance.Cases, func(i, j int) bool { return p.Acceptance.Cases[i].ID < p.Acceptance.Cases[j].ID })
	for i := range p.Acceptance.Assertions {
		p.Acceptance.Assertions[i].ID = strings.TrimSpace(p.Acceptance.Assertions[i].ID)
		p.Acceptance.Assertions[i].RequirementIDs = normalizeStrings(p.Acceptance.Assertions[i].RequirementIDs)
		p.Acceptance.Assertions[i].BehaviorIDs = normalizeStrings(p.Acceptance.Assertions[i].BehaviorIDs)
		p.Acceptance.Assertions[i].Mode = strings.TrimSpace(p.Acceptance.Assertions[i].Mode)
		p.Acceptance.Assertions[i].Description = strings.TrimSpace(p.Acceptance.Assertions[i].Description)
		p.Acceptance.Assertions[i].CommandID = strings.TrimSpace(p.Acceptance.Assertions[i].CommandID)
		p.Acceptance.Assertions[i].Expected = strings.TrimSpace(p.Acceptance.Assertions[i].Expected)
		p.Acceptance.Assertions[i].EvidenceRefs = normalizeStrings(p.Acceptance.Assertions[i].EvidenceRefs)
	}
	sort.Slice(p.Acceptance.Assertions, func(i, j int) bool { return p.Acceptance.Assertions[i].ID < p.Acceptance.Assertions[j].ID })
	for i := range p.Acceptance.InteractionCases {
		interaction := &p.Acceptance.InteractionCases[i]
		interaction.ID = strings.TrimSpace(interaction.ID)
		interaction.RequirementIDs = normalizeStrings(interaction.RequirementIDs)
		interaction.BehaviorIDs = normalizeStrings(interaction.BehaviorIDs)
		interaction.PlanID = strings.TrimSpace(interaction.PlanID)
		for j := range interaction.Actions {
			action := &interaction.Actions[j]
			action.ID = strings.TrimSpace(action.ID)
			action.Kind = InteractionActionKind(strings.TrimSpace(string(action.Kind)))
			action.Selector = normalizeInteractionSelector(action.Selector)
			action.Path = strings.TrimSpace(action.Path)
			action.Value = strings.TrimSpace(action.Value)
			action.Key = strings.TrimSpace(action.Key)
		}
		for j := range interaction.Assertions {
			assertion := &interaction.Assertions[j]
			assertion.ID = strings.TrimSpace(assertion.ID)
			assertion.Kind = InteractionAssertionKind(strings.TrimSpace(string(assertion.Kind)))
			assertion.Selector = normalizeInteractionSelector(assertion.Selector)
			assertion.Property = strings.TrimSpace(assertion.Property)
			assertion.Expected = strings.TrimSpace(assertion.Expected)
		}
		sort.Slice(interaction.Assertions, func(a, b int) bool { return interaction.Assertions[a].ID < interaction.Assertions[b].ID })
	}
	sort.Slice(p.Acceptance.InteractionCases, func(i, j int) bool { return p.Acceptance.InteractionCases[i].ID < p.Acceptance.InteractionCases[j].ID })
	for i := range p.Acceptance.ObservationPlans {
		plan := &p.Acceptance.ObservationPlans[i]
		plan.ID = strings.TrimSpace(plan.ID)
		plan.Target = InteractionTarget(strings.TrimSpace(string(plan.Target)))
		plan.StartCommandID = strings.TrimSpace(plan.StartCommandID)
		plan.CaseIDs = normalizeStrings(plan.CaseIDs)
	}
	sort.Slice(p.Acceptance.ObservationPlans, func(i, j int) bool { return p.Acceptance.ObservationPlans[i].ID < p.Acceptance.ObservationPlans[j].ID })
	p.Implementation.Kind = strings.TrimSpace(p.Implementation.Kind)
	for i := range p.Implementation.Repository {
		change := &p.Implementation.Repository[i]
		change.ID = strings.TrimSpace(change.ID)
		change.TargetBehavior = normalizeStrings(change.TargetBehavior)
		change.AllowedPaths = normalizeStrings(change.AllowedPaths)
		change.ReadPaths = normalizeStrings(change.ReadPaths)
		change.WritePaths = normalizeStrings(change.WritePaths)
		change.CreatePaths = normalizeStrings(change.CreatePaths)
		change.ForbiddenPaths = normalizeStrings(change.ForbiddenPaths)
		change.Effects = normalizeStrings(change.Effects)
	}
	sort.Slice(p.Implementation.Repository, func(i, j int) bool { return p.Implementation.Repository[i].ID < p.Implementation.Repository[j].ID })
	sort.Slice(p.Implementation.PureFunctions, func(i, j int) bool {
		return p.Implementation.PureFunctions[i].ID < p.Implementation.PureFunctions[j].ID
	})
	for i := range p.Execution {
		p.Execution[i].DependsOn = normalizeStrings(p.Execution[i].DependsOn)
		p.Execution[i].Inputs = normalizeStrings(p.Execution[i].Inputs)
		p.Execution[i].Outputs = normalizeStrings(p.Execution[i].Outputs)
	}
	sort.Slice(p.Execution, func(i, j int) bool { return p.Execution[i].ID < p.Execution[j].ID })
	return p
}

func normalizeStatus(s RevisionStatus) RevisionStatus {
	if s == "" {
		return Draft
	}
	return s
}
func normalizeStrings(in []string) []string {
	out := append([]string{}, in...)
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}
	sort.Strings(out)
	return out
}

func normalizeInteractionSelector(in InteractionSelector) InteractionSelector {
	in.AutomationID = strings.TrimSpace(in.AutomationID)
	in.TestID = strings.TrimSpace(in.TestID)
	in.Role = strings.TrimSpace(in.Role)
	in.Name = strings.TrimSpace(in.Name)
	return in
}
