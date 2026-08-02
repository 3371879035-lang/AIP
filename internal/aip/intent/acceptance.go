package intent

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

// CommandEvidence is the small, runtime-neutral result needed to decide
// whether an acceptance plan has actually been exercised.
type CommandEvidence struct {
	ID       string
	ExitCode int
	Output   string
}

type AcceptanceEvidence struct {
	Baseline             []CommandEvidence
	After                []CommandEvidence
	BaselineObservations []observation.Receipt
	AfterObservations    []observation.Receipt
	FailureFingerprint   string
}

// ValidateAcceptanceEvidence prevents an old green test suite from being
// mistaken for proof that a new behavior exists.
func ValidateAcceptanceEvidence(plan contract.AcceptancePlan, evidence AcceptanceEvidence) error {
	if !plan.Frozen {
		return fmt.Errorf("acceptance evidence requires a frozen plan")
	}
	if plan.Mode == contract.VerificationManual {
		return fmt.Errorf("manual acceptance cannot become ready automatically")
	}
	if len(evidence.After) == 0 {
		return fmt.Errorf("acceptance evidence has no after results")
	}
	if len(plan.ObservationPlans) > 0 && (len(evidence.BaselineObservations) == 0 || len(evidence.AfterObservations) == 0) {
		return fmt.Errorf("acceptance evidence is missing frozen runtime observations")
	}
	baselineFailed := anyFailed(evidence.Baseline) || anyObservationFailed(evidence.BaselineObservations)
	afterFailed := anyFailed(evidence.After) || anyObservationFailed(evidence.AfterObservations)
	if plan.Mode == contract.VerificationGeneratedFailure {
		if !baselineFailed {
			return fmt.Errorf("generated failure acceptance test did not fail on baseline")
		}
		if afterFailed {
			return fmt.Errorf("generated failure acceptance test still fails after change")
		}
	}
	if plan.Mode == contract.VerificationExistingFailure {
		if !baselineFailed {
			return fmt.Errorf("existing failure is not present in frozen baseline evidence")
		}
		if strings.TrimSpace(plan.BaselineFingerprint) == "" || plan.BaselineFingerprint != strings.TrimSpace(evidence.FailureFingerprint) {
			return fmt.Errorf("existing failure fingerprint does not match frozen baseline")
		}
		if afterFailed {
			return fmt.Errorf("existing failure remains after change")
		}
	}
	if plan.Mode == contract.VerificationRegressionOnly {
		if afterFailed {
			return fmt.Errorf("regression-only verification failed after change")
		}
	}
	return nil
}

func anyObservationFailed(receipts []observation.Receipt) bool {
	for _, receipt := range receipts {
		if !receipt.Passed {
			return true
		}
	}
	return false
}

func anyFailed(results []CommandEvidence) bool {
	for _, result := range results {
		if result.ExitCode != 0 {
			return true
		}
	}
	return false
}

// ValidateAcceptanceDraft checks the Verifier's proposed semantics before the
// runtime starts an application, applies a test patch, or freezes evidence.
func ValidateAcceptanceDraft(requirements []contract.Requirement, input contract.AcceptancePlan) error {
	plan := contract.NormalizeAcceptancePlan(input)
	if plan.IntentID == "" {
		return fmt.Errorf("acceptance plan requires an intent id")
	}
	if len(requirements) == 0 {
		return fmt.Errorf("acceptance plan requires at least one requirement")
	}
	known := make(map[string]struct{}, len(requirements))
	for _, requirement := range requirements {
		if strings.TrimSpace(requirement.ID) == "" || strings.TrimSpace(requirement.Description) == "" {
			return fmt.Errorf("requirements must have ids and descriptions")
		}
		known[requirement.ID] = struct{}{}
	}
	if len(plan.Cases) == 0 {
		return fmt.Errorf("acceptance plan requires at least one behavior case")
	}
	seenCases := make(map[string]struct{}, len(plan.Cases))
	covered := make(map[string]bool, len(requirements))
	hasPositive := false
	hasAdverse := false
	for _, behavior := range plan.Cases {
		if behavior.ID == "" {
			return fmt.Errorf("behavior case requires an id")
		}
		if _, exists := seenCases[behavior.ID]; exists {
			return fmt.Errorf("duplicate behavior case %q", behavior.ID)
		}
		seenCases[behavior.ID] = struct{}{}
		if behavior.Kind != contract.BehaviorPositive && behavior.Kind != contract.BehaviorBoundary && behavior.Kind != contract.BehaviorNegative && behavior.Kind != contract.BehaviorRegression {
			return fmt.Errorf("behavior case %q has unsupported kind %q", behavior.ID, behavior.Kind)
		}
		if behavior.Given == "" || behavior.When == "" || behavior.Then == "" {
			return fmt.Errorf("behavior case %q requires given, when, and then", behavior.ID)
		}
		if len(behavior.RequirementIDs) == 0 {
			return fmt.Errorf("behavior case %q must reference a requirement", behavior.ID)
		}
		for _, requirementID := range behavior.RequirementIDs {
			if _, ok := known[requirementID]; !ok {
				return fmt.Errorf("behavior case %q references unknown requirement %q", behavior.ID, requirementID)
			}
			covered[requirementID] = true
			if behavior.Kind == contract.BehaviorPositive {
				hasPositive = true
			}
			if behavior.Kind == contract.BehaviorBoundary || behavior.Kind == contract.BehaviorNegative || behavior.Kind == contract.BehaviorRegression {
				hasAdverse = true
			}
		}
	}
	for requirementID := range known {
		if !covered[requirementID] {
			return fmt.Errorf("requirement %q has no behavior case", requirementID)
		}
	}
	if plan.Mode == contract.VerificationGeneratedFailure && (!hasPositive || !hasAdverse) {
		return fmt.Errorf("generated-failure acceptance needs at least one positive and one boundary, negative, or regression behavior case")
	}
	if plan.Mode != contract.VerificationManual && plan.CommandID == "" {
		return fmt.Errorf("verification mode %q requires a trusted command", plan.Mode)
	}
	if err := semantic.ValidateContractInteractions(requirements, plan.Cases, plan.InteractionCases, plan.ObservationPlans); err != nil {
		return fmt.Errorf("invalid interaction acceptance: %w", err)
	}
	return nil
}

// ValidateAcceptancePlan enforces the frozen evidence required before a
// worker may treat an acceptance plan as executable.
func ValidateAcceptancePlan(requirements []contract.Requirement, input contract.AcceptancePlan) error {
	plan := contract.NormalizeAcceptancePlan(input)
	if !plan.Frozen {
		return fmt.Errorf("acceptance plan must be frozen before execution")
	}
	if err := ValidateAcceptanceDraft(requirements, plan); err != nil {
		return err
	}
	if plan.Mode == contract.VerificationExistingFailure && plan.BaselineFingerprint == "" {
		return fmt.Errorf("existing failure verification requires a baseline fingerprint")
	}
	if len(plan.ObservationPlans) > 0 && (plan.Mode == contract.VerificationGeneratedFailure || plan.Mode == contract.VerificationExistingFailure) && strings.TrimSpace(plan.ObservationBaselineSHA256) == "" {
		return fmt.Errorf("runtime observation plan requires a frozen baseline receipt hash")
	}
	return nil
}

// FreezeAcceptancePlan normalizes and validates a plan before execution. The
// returned hash is the immutable identity of the frozen acceptance contract.
func FreezeAcceptancePlan(requirements []contract.Requirement, input contract.AcceptancePlan) (contract.AcceptancePlan, string, error) {
	input.Frozen = true
	plan := contract.NormalizeAcceptancePlan(input)
	if err := ValidateAcceptancePlan(requirements, plan); err != nil {
		return contract.AcceptancePlan{}, "", err
	}
	hash, err := contract.SHA256(plan)
	if err != nil {
		return contract.AcceptancePlan{}, "", err
	}
	return plan, hash, nil
}

// ValidateFrozenAcceptancePlan rejects any mutation after the plan has been
// frozen, including changes to behavior cases or verification metadata.
func ValidateFrozenAcceptancePlan(requirements []contract.Requirement, input contract.AcceptancePlan, expectedHash string) error {
	if strings.TrimSpace(expectedHash) == "" {
		return fmt.Errorf("frozen acceptance plan requires an expected hash")
	}
	if err := ValidateAcceptancePlan(requirements, input); err != nil {
		return err
	}
	actual, err := contract.SHA256(contract.NormalizeAcceptancePlan(input))
	if err != nil {
		return err
	}
	if actual != expectedHash {
		return fmt.Errorf("acceptance plan changed after freeze: expected %s, got %s", expectedHash, actual)
	}
	return nil
}
