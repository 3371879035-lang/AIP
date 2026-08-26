package graph

import (
	"errors"
	"fmt"
)

// AssuranceLevel selects the minimum independent checks required for a task.
// It is computed from observable task characteristics. A model may request
// additional A3 scrutiny, but only host-observed high-risk signals may place a
// task in the A4 human-confirmation class.
type AssuranceLevel string

const (
	AssuranceA0 AssuranceLevel = "A0"
	AssuranceA1 AssuranceLevel = "A1"
	AssuranceA2 AssuranceLevel = "A2"
	AssuranceA3 AssuranceLevel = "A3"
	AssuranceA4 AssuranceLevel = "A4"
)

// TaskVector is deliberately small and mechanical. Each dimension is an
// integer from zero to three, where higher values require more independent
// evidence before a task can be delivered.
type TaskVector struct {
	Ambiguity            int `json:"ambiguity"`
	Scope                int `json:"scope"`
	IrreversibilityRisk  int `json:"irreversibility_risk"`
	VerificationGap      int `json:"verification_gap"`
	Novelty              int `json:"novelty"`
	ExternalDependency   int `json:"external_dependency"`
	ExecutionInstability int `json:"execution_instability"`
}

func (v TaskVector) Validate() error {
	for name, value := range map[string]int{
		"ambiguity": v.Ambiguity, "scope": v.Scope, "irreversibility_risk": v.IrreversibilityRisk,
		"verification_gap": v.VerificationGap, "novelty": v.Novelty, "external_dependency": v.ExternalDependency,
		"execution_instability": v.ExecutionInstability,
	} {
		if value < 0 || value > 3 {
			return fmt.Errorf("task vector %s must be between 0 and 3", name)
		}
	}
	return nil
}

func (v TaskVector) MinimumAssurance() (AssuranceLevel, error) {
	if err := v.Validate(); err != nil {
		return "", err
	}
	if v.IrreversibilityRisk >= 2 || v.VerificationGap >= 3 {
		return AssuranceA4, nil
	}
	if v.Novelty >= 2 || v.ExternalDependency >= 2 || v.ExecutionInstability >= 2 {
		return AssuranceA3, nil
	}
	if v.Ambiguity >= 2 || v.Scope >= 2 || v.VerificationGap >= 2 {
		return AssuranceA2, nil
	}
	if v.Ambiguity >= 1 || v.Scope >= 1 || v.VerificationGap >= 1 || v.Novelty >= 1 || v.ExternalDependency >= 1 || v.ExecutionInstability >= 1 {
		return AssuranceA1, nil
	}
	return AssuranceA0, nil
}

func (v TaskVector) ResolveAssurance(requested AssuranceLevel) (AssuranceLevel, error) {
	floor, err := v.MinimumAssurance()
	if err != nil {
		return "", err
	}
	if requested == "" {
		return floor, nil
	}
	if assuranceRank(requested) < 0 {
		return "", fmt.Errorf("unknown assurance level %q", requested)
	}
	if assuranceRank(requested) < assuranceRank(floor) {
		return "", fmt.Errorf("requested assurance %s is below deterministic floor %s", requested, floor)
	}
	ceiling, err := v.MaximumModelAssurance()
	if err != nil {
		return "", err
	}
	if assuranceRank(requested) > assuranceRank(ceiling) {
		return ceiling, nil
	}
	return requested, nil
}

// MaximumModelAssurance prevents a planning model from turning novelty,
// instability, or a carefully contained policy boundary into an A4 task. A4
// represents a host-observed irreversible or fundamentally unverifiable risk
// and is therefore reserved for explicit human confirmation paths.
func (v TaskVector) MaximumModelAssurance() (AssuranceLevel, error) {
	if err := v.Validate(); err != nil {
		return "", err
	}
	if v.IrreversibilityRisk > 0 || v.VerificationGap >= 3 {
		return AssuranceA4, nil
	}
	return AssuranceA3, nil
}

func assuranceRank(level AssuranceLevel) int {
	switch level {
	case AssuranceA0:
		return 0
	case AssuranceA1:
		return 1
	case AssuranceA2:
		return 2
	case AssuranceA3:
		return 3
	case AssuranceA4:
		return 4
	default:
		return -1
	}
}

// AtLeast reports whether an assurance level meets a minimum without letting
// callers reinterpret the ordering themselves.
func AtLeast(level, minimum AssuranceLevel) bool {
	return assuranceRank(level) >= assuranceRank(minimum) && assuranceRank(minimum) >= 0
}

type Responsibility string

const (
	ResponsibilityL1 Responsibility = "L1"
	ResponsibilityL2 Responsibility = "L2"
	ResponsibilityL3 Responsibility = "L3"
)

// ResponsibilityContext gives the same model different task-scoped rights.
// It is an auditable capability boundary, not a claim that three models exist.
type ResponsibilityContext struct {
	Responsibility Responsibility `json:"responsibility"`
	Profile        UserProfile    `json:"profile"`
	TaskHash       string         `json:"task_hash"`
	EvidenceIDs    []string       `json:"evidence_ids"`
}

func (c ResponsibilityContext) Validate() error {
	if c.Responsibility != ResponsibilityL1 && c.Responsibility != ResponsibilityL2 && c.Responsibility != ResponsibilityL3 {
		return errors.New("responsibility context requires L1, L2 or L3")
	}
	if c.TaskHash == "" {
		return errors.New("responsibility context requires frozen task hash")
	}
	return nil
}

// MethodGraphProposal is the bounded part of a task graph a model may shape.
// The fixed governance shell remains host-owned and ApplyDelta enforces it.
type MethodGraphProposal struct {
	Vector       TaskVector     `json:"task_vector"`
	Assurance    AssuranceLevel `json:"assurance"`
	Alternatives int            `json:"alternatives"`
	Delta        GraphDelta     `json:"delta"`
}

func (p MethodGraphProposal) Apply(template GraphTemplate) (GraphTemplate, error) {
	return p.ApplyWithHostVector(template, p.Vector)
}

// ApplyWithHostVector keeps a model's task vector as an auditable explanation
// while deriving the assurance boundary from Host-observed task facts. A model
// may request more scrutiny, but its own characterization cannot turn a
// contained task into a different deterministic-risk class.
func (p MethodGraphProposal) ApplyWithHostVector(template GraphTemplate, hostVector TaskVector) (GraphTemplate, error) {
	if err := p.Vector.Validate(); err != nil {
		return GraphTemplate{}, err
	}
	if _, err := hostVector.ResolveAssurance(p.Assurance); err != nil {
		return GraphTemplate{}, err
	}
	if p.Alternatives < 0 || p.Alternatives > 5 {
		return GraphTemplate{}, errors.New("alternative count must be between 0 and 5")
	}
	return ApplyDelta(template, p.Delta)
}
