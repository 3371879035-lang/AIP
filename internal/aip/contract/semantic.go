package contract

import (
	"sort"
	"strings"
)

// SemanticVersion identifies the v0.9 behavior contract while Version remains
// the v0.8 wire contract for compatibility with the existing runtime.
const SemanticVersion = "aip.reasonix/v0.9"

type VerificationMode string

const (
	VerificationGeneratedFailure VerificationMode = "generated_failure"
	VerificationExistingFailure  VerificationMode = "existing_failure"
	VerificationRegressionOnly   VerificationMode = "regression_only"
	VerificationManual           VerificationMode = "manual"
)

type BehaviorCaseKind string

const (
	BehaviorPositive   BehaviorCaseKind = "positive"
	BehaviorBoundary   BehaviorCaseKind = "boundary"
	BehaviorNegative   BehaviorCaseKind = "negative"
	BehaviorRegression BehaviorCaseKind = "regression"
)

type BehaviorCase struct {
	ID             string           `json:"id"`
	RequirementIDs []string         `json:"requirement_ids"`
	Kind           BehaviorCaseKind `json:"kind"`
	Given          string           `json:"given"`
	When           string           `json:"when"`
	Then           string           `json:"then"`
	OracleHint     string           `json:"oracle_hint"`
	EvidenceRefs   []string         `json:"evidence_refs"`
}

type AcceptancePlan struct {
	Version                   string            `json:"version"`
	IntentID                  string            `json:"intent_id"`
	IntentSHA256              string            `json:"intent_sha256"`
	Mode                      VerificationMode  `json:"mode"`
	CommandID                 string            `json:"command_id"`
	Cases                     []BehaviorCase    `json:"cases"`
	InteractionCases          []InteractionCase `json:"interaction_cases,omitempty"`
	ObservationPlans          []ObservationPlan `json:"observation_plans,omitempty"`
	PublicTestPatchSHA256     string            `json:"public_test_patch_sha256"`
	ObservationBaselineSHA256 string            `json:"observation_baseline_sha256,omitempty"`
	HiddenOverlaySHA256       string            `json:"hidden_overlay_sha256"`
	BaselineFingerprint       string            `json:"baseline_fingerprint"`
	Frozen                    bool              `json:"frozen"`
}

type ComplexityLevel string

const (
	ComplexitySimple   ComplexityLevel = "simple"
	ComplexityStandard ComplexityLevel = "standard"
	ComplexityComplex  ComplexityLevel = "complex"
)

type ComplexityAssessment struct {
	Version string          `json:"version"`
	Level   ComplexityLevel `json:"level"`
	Reasons []string        `json:"reasons"`
	Signals []string        `json:"signals"`
	Locked  bool            `json:"locked"`
}

func NormalizeBehaviorCase(in BehaviorCase) BehaviorCase {
	in.ID = strings.TrimSpace(in.ID)
	in.RequirementIDs = NormalizeStrings(in.RequirementIDs)
	in.Given = strings.TrimSpace(in.Given)
	in.When = strings.TrimSpace(in.When)
	in.Then = strings.TrimSpace(in.Then)
	in.OracleHint = strings.TrimSpace(in.OracleHint)
	in.EvidenceRefs = NormalizeStrings(in.EvidenceRefs)
	return in
}

func NormalizeAcceptancePlan(in AcceptancePlan) AcceptancePlan {
	in.Version = SemanticVersion
	in.IntentID = strings.TrimSpace(in.IntentID)
	in.IntentSHA256 = strings.TrimSpace(in.IntentSHA256)
	in.CommandID = strings.TrimSpace(in.CommandID)
	in.PublicTestPatchSHA256 = strings.TrimSpace(in.PublicTestPatchSHA256)
	in.ObservationBaselineSHA256 = strings.TrimSpace(in.ObservationBaselineSHA256)
	in.HiddenOverlaySHA256 = strings.TrimSpace(in.HiddenOverlaySHA256)
	in.BaselineFingerprint = strings.TrimSpace(in.BaselineFingerprint)
	for i := range in.Cases {
		in.Cases[i] = NormalizeBehaviorCase(in.Cases[i])
	}
	sort.Slice(in.Cases, func(i, j int) bool { return in.Cases[i].ID < in.Cases[j].ID })
	for i := range in.InteractionCases {
		in.InteractionCases[i] = NormalizeInteractionCase(in.InteractionCases[i])
	}
	for i := range in.ObservationPlans {
		in.ObservationPlans[i] = NormalizeObservationPlan(in.ObservationPlans[i])
	}
	sort.Slice(in.InteractionCases, func(i, j int) bool { return in.InteractionCases[i].ID < in.InteractionCases[j].ID })
	sort.Slice(in.ObservationPlans, func(i, j int) bool { return in.ObservationPlans[i].ID < in.ObservationPlans[j].ID })
	return in
}

func NormalizeComplexityAssessment(in ComplexityAssessment) ComplexityAssessment {
	in.Version = SemanticVersion
	in.Reasons = NormalizeStrings(in.Reasons)
	in.Signals = NormalizeStrings(in.Signals)
	return in
}
