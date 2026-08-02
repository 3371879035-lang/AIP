package contract

import (
	"sort"
	"strings"
)

type ObservationTarget string

const (
	ObservationWeb     ObservationTarget = "web"
	ObservationWindows ObservationTarget = "windows"
)

type InteractionActionKind string

const (
	InteractionNavigate InteractionActionKind = "navigate"
	InteractionInvoke   InteractionActionKind = "invoke"
	InteractionClick    InteractionActionKind = "click"
	InteractionFill     InteractionActionKind = "fill"
	InteractionSetValue InteractionActionKind = "set_value"
	InteractionPress    InteractionActionKind = "press"
	InteractionWait     InteractionActionKind = "wait"
)

type InteractionAssertionKind string

const (
	InteractionExists    InteractionAssertionKind = "exists"
	InteractionNotExists InteractionAssertionKind = "not_exists"
	InteractionEquals    InteractionAssertionKind = "equals"
	InteractionContains  InteractionAssertionKind = "contains"
	InteractionProperty  InteractionAssertionKind = "property"
)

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
	Target         ObservationTarget `json:"target"`
	StartCommandID string            `json:"start_command_id"`
	CaseIDs        []string          `json:"case_ids"`
	ManualFallback bool              `json:"manual_fallback"`
}

func NormalizeInteractionCase(in InteractionCase) InteractionCase {
	in.ID = strings.TrimSpace(in.ID)
	in.RequirementIDs = NormalizeStrings(in.RequirementIDs)
	in.BehaviorIDs = NormalizeStrings(in.BehaviorIDs)
	in.PlanID = strings.TrimSpace(in.PlanID)
	for i := range in.Actions {
		action := &in.Actions[i]
		action.ID = strings.TrimSpace(action.ID)
		action.Kind = InteractionActionKind(strings.TrimSpace(string(action.Kind)))
		action.Selector = normalizeInteractionSelector(action.Selector)
		action.Path = strings.TrimSpace(action.Path)
		action.Value = strings.TrimSpace(action.Value)
		action.Key = strings.TrimSpace(action.Key)
	}
	for i := range in.Assertions {
		assertion := &in.Assertions[i]
		assertion.ID = strings.TrimSpace(assertion.ID)
		assertion.Kind = InteractionAssertionKind(strings.TrimSpace(string(assertion.Kind)))
		assertion.Selector = normalizeInteractionSelector(assertion.Selector)
		assertion.Property = strings.TrimSpace(assertion.Property)
		assertion.Expected = strings.TrimSpace(assertion.Expected)
	}
	sort.Slice(in.Assertions, func(i, j int) bool { return in.Assertions[i].ID < in.Assertions[j].ID })
	return in
}

func NormalizeObservationPlan(in ObservationPlan) ObservationPlan {
	in.ID = strings.TrimSpace(in.ID)
	in.Target = ObservationTarget(strings.TrimSpace(string(in.Target)))
	in.StartCommandID = strings.TrimSpace(in.StartCommandID)
	in.CaseIDs = NormalizeStrings(in.CaseIDs)
	return in
}

func normalizeInteractionSelector(in InteractionSelector) InteractionSelector {
	in.AutomationID = strings.TrimSpace(in.AutomationID)
	in.TestID = strings.TrimSpace(in.TestID)
	in.Role = strings.TrimSpace(in.Role)
	in.Name = strings.TrimSpace(in.Name)
	return in
}
