// Package reflection defines the model-authored, runtime-validated user
// advocate reports used before and after an AIP work loop.
package reflection

import (
	"fmt"
	"net/url"
	"strings"
)

const Version = "aip.reflection/v1"

type Phase string

const (
	PhasePre  Phase = "pre"
	PhasePost Phase = "post"
)

type FeasibilityCategory string

const (
	FeasibilityDirect   FeasibilityCategory = "direct"
	FeasibilityApprox   FeasibilityCategory = "approximate"
	FeasibilityBlocked  FeasibilityCategory = "blocked"
	FeasibilityUnknown  FeasibilityCategory = "unknown"
	FeasibilityDecision FeasibilityCategory = "needs_decision"
)

type ResearchSignals struct {
	UserRequested        bool `json:"user_requested"`
	ExternalFact         bool `json:"external_fact"`
	NewDependency        bool `json:"new_dependency"`
	UnfamiliarApproach   bool `json:"unfamiliar_approach"`
	PerformanceClaim     bool `json:"performance_claim"`
	SecurityOrLegal      bool `json:"security_or_legal"`
	ArchitectureDecision bool `json:"architecture_decision"`
}

type ResearchTrigger struct {
	Required bool     `json:"required"`
	Reasons  []string `json:"reasons"`
}

func AssessResearch(signals ResearchSignals) ResearchTrigger {
	reasons := []string{}
	for _, item := range []struct {
		enabled bool
		reason  string
	}{
		{signals.UserRequested, "user-requested"},
		{signals.ExternalFact, "external-fact"},
		{signals.NewDependency, "new-dependency"},
		{signals.SecurityOrLegal, "security-or-legal"},
	} {
		if item.enabled {
			reasons = append(reasons, item.reason)
		}
	}
	// An unfamiliar approach, an architecture choice, or a performance target
	// can justify optional research, but they are not themselves unstable
	// external facts. Their primary evidence belongs in the local Harness. A
	// mandatory web gate here would make a bounded, self-contained task depend
	// on an unrelated browser result.
	return ResearchTrigger{Required: len(reasons) > 0, Reasons: reasons}
}

type FeasibilityPart struct {
	Category FeasibilityCategory `json:"category"`
	Claim    string              `json:"claim"`
	Basis    string              `json:"basis"`
}

type DecisionExplanation struct {
	ID            string   `json:"id"`
	Choice        string   `json:"choice"`
	Why           string   `json:"why"`
	Basis         []string `json:"basis"`
	Benefits      []string `json:"benefits"`
	Drawbacks     []string `json:"drawbacks"`
	Risks         []string `json:"risks"`
	Mitigations   []string `json:"mitigations"`
	Reversibility string   `json:"reversibility"`
	CanDo         []string `json:"can_do"`
	CannotDo      []string `json:"cannot_do"`
	Unknowns      []string `json:"unknowns"`
}

type ResearchSource struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	License string `json:"license,omitempty"`
}

type ResearchRecord struct {
	Query       string           `json:"query"`
	RetrievedAt string           `json:"retrieved_at"`
	Sources     []ResearchSource `json:"sources"`
	Findings    []string         `json:"findings"`
	Relevance   string           `json:"relevance"`
	Rejected    []string         `json:"rejected,omitempty"`
}

type ModelForecast struct {
	CapabilityKey     string   `json:"capability_key"`
	Model             string   `json:"model"`
	Low               float64  `json:"low"`
	High              float64  `json:"high"`
	Basis             []string `json:"basis"`
	Assumptions       []string `json:"assumptions"`
	FailureFactors    []string `json:"failure_factors"`
	RecordedBeforeRun bool     `json:"recorded_before_run"`
}

type Report struct {
	Version            string                `json:"version"`
	Phase              Phase                 `json:"phase"`
	ProgramSHA256      string                `json:"program_sha256"`
	Feasibility        []FeasibilityPart     `json:"feasibility,omitempty"`
	Decisions          []DecisionExplanation `json:"decisions,omitempty"`
	Research           []ResearchRecord      `json:"research,omitempty"`
	ResearchSkipReason string                `json:"research_skip_reason,omitempty"`
	Forecast           ModelForecast         `json:"forecast,omitempty"`
	ForecastRef        string                `json:"forecast_ref,omitempty"`
	Implemented        []string              `json:"implemented,omitempty"`
	NotImplemented     []string              `json:"not_implemented,omitempty"`
	ResidualRisks      []string              `json:"residual_risks,omitempty"`
	ManualChecks       []string              `json:"manual_checks,omitempty"`
	EvidenceRefs       []string              `json:"evidence_refs,omitempty"`
}

func ValidateReport(report Report, trigger ResearchTrigger) error {
	if report.Version != Version || strings.TrimSpace(report.ProgramSHA256) == "" {
		return fmt.Errorf("reflection report requires version and program hash")
	}
	switch report.Phase {
	case PhasePre:
		if len(report.Feasibility) == 0 || len(report.Decisions) == 0 {
			return fmt.Errorf("pre-reflection requires feasibility and decisions")
		}
		for _, part := range report.Feasibility {
			if !validFeasibility(part.Category) || strings.TrimSpace(part.Claim) == "" || strings.TrimSpace(part.Basis) == "" {
				return fmt.Errorf("invalid feasibility claim")
			}
		}
		for _, decision := range report.Decisions {
			if err := validateDecision(decision); err != nil {
				return err
			}
		}
		if err := validateForecast(report.Forecast); err != nil {
			return err
		}
		if trigger.Required && len(report.Research) == 0 {
			return fmt.Errorf("risk-triggered research is required")
		}
		if !trigger.Required && len(report.Research) == 0 && strings.TrimSpace(report.ResearchSkipReason) == "" {
			return fmt.Errorf("research skip reason is required")
		}
		for _, record := range report.Research {
			if err := validateResearch(record); err != nil {
				return err
			}
		}
	case PhasePost:
		if strings.TrimSpace(report.ForecastRef) == "" || len(report.EvidenceRefs) == 0 {
			return fmt.Errorf("post-reflection requires forecast and harness evidence references")
		}
		if len(report.Implemented)+len(report.NotImplemented)+len(report.ResidualRisks)+len(report.ManualChecks) == 0 {
			return fmt.Errorf("post-reflection requires an evidence-based outcome assessment")
		}
	default:
		return fmt.Errorf("unsupported reflection phase %q", report.Phase)
	}
	return nil
}

func validateDecision(value DecisionExplanation) error {
	if strings.TrimSpace(value.ID) == "" || strings.TrimSpace(value.Choice) == "" || strings.TrimSpace(value.Why) == "" ||
		len(value.Basis) == 0 || len(value.Benefits) == 0 || len(value.Drawbacks) == 0 ||
		len(value.Mitigations) == 0 || strings.TrimSpace(value.Reversibility) == "" {
		return fmt.Errorf("decision %q is missing rationale, tradeoffs, boundaries, or mitigation", value.ID)
	}
	// A bounded decision may honestly have no additional prohibition, risk, or
	// unknown beyond the frozen task. Require at least one open risk signal,
	// but do not force the model to manufacture entries in every list.
	if len(value.Risks) == 0 && len(value.Unknowns) == 0 {
		return fmt.Errorf("decision %q must record a risk or an unknown", value.ID)
	}
	return nil
}

func validateForecast(value ModelForecast) error {
	if strings.TrimSpace(value.CapabilityKey) == "" || strings.TrimSpace(value.Model) == "" || !value.RecordedBeforeRun ||
		value.Low < 0 || value.High > 1 || value.Low > value.High || len(value.Basis) == 0 || len(value.Assumptions) == 0 || len(value.FailureFactors) == 0 {
		return fmt.Errorf("model forecast must be a bounded pre-run interval with assumptions and failure factors")
	}
	return nil
}

func validateResearch(value ResearchRecord) error {
	if strings.TrimSpace(value.Query) == "" || strings.TrimSpace(value.RetrievedAt) == "" || len(value.Sources) == 0 || len(value.Findings) == 0 || strings.TrimSpace(value.Relevance) == "" {
		return fmt.Errorf("research record is incomplete")
	}
	for _, source := range value.Sources {
		parsed, err := url.Parse(strings.TrimSpace(source.URL))
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || strings.TrimSpace(source.Title) == "" || strings.TrimSpace(source.Kind) == "" || strings.TrimSpace(source.License) == "" {
			return fmt.Errorf("research source is not an attributed HTTPS source")
		}
	}
	return nil
}

func validFeasibility(value FeasibilityCategory) bool {
	switch value {
	case FeasibilityDirect, FeasibilityApprox, FeasibilityBlocked, FeasibilityUnknown, FeasibilityDecision:
		return true
	default:
		return false
	}
}
