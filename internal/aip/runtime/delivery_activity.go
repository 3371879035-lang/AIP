package runtime

import (
	"fmt"
	"path/filepath"

	"reasonix/internal/aip/contract"
)

type DeliveryActivityInput struct {
	Request            ExecutionRequest
	Result             ExecutionResult
	Attempt            AttemptResult
	Diff               []byte
	DiffSHA256         string
	TechnicalPass      bool
	MechanicalPass     bool
	MechanicalFeedback *FailureEvidence
	LastFingerprint    string
}

type DeliveryActivityState struct {
	Request         ExecutionRequest
	Result          ExecutionResult
	Verified        bool
	Feedback        *FailureEvidence
	NextFingerprint string
	Outcome         PhaseOutcome
	HardStop        bool
}

// DeliveryActivity prepares the verified candidate or repair evidence for the
// graph. It does not retry work or own the graph's ready transition.
func DeliveryActivity(input DeliveryActivityInput) (state DeliveryActivityState, err error) {
	request := input.Request
	result := input.Result
	attemptResult := input.Attempt
	attempt := attemptResult.Attempt
	state.Request = request
	result.Attempts = append(result.Attempts, attemptResult)
	if input.TechnicalPass {
		result.FinalDiff = append([]byte(nil), input.Diff...)
		result.FinalSHA256 = input.DiffSHA256
		state.Result = result
		state.Verified = true
		return state, nil
	}
	feedback := input.MechanicalFeedback
	if input.MechanicalPass || feedback == nil {
		feedback = attemptFailureEvidence(attemptResult, request.HiddenOverlay)
	}
	if request.ArtifactsDir != "" {
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, fmt.Sprintf("attempt-%d-feedback.json", attempt)), publicFailureEvidence(feedback)); err != nil {
			return state, err
		}
	}
	state.Feedback = feedback
	state.NextFingerprint = feedback.Fingerprint
	if repeated(input.LastFingerprint, feedback.Fingerprint) {
		result.State, result.StopReason = contract.StateNeedsHumanReview, "repeated-failure"
		state.Result, state.HardStop = result, true
		return state, nil
	}
	if budgetStopped(request.Budget) || request.Budget == nil && result.SpentUSD >= request.BudgetUSD {
		result.State, result.StopReason = contract.StateNeedsHumanReview, "budget-exhausted"
		if status := budgetStatus(request.Budget); status.StopReason != "" {
			result.StopReason = status.StopReason
		}
		state.Result, state.HardStop = result, true
		return state, nil
	}
	state.Result = result
	state.Outcome = PhaseOutcome{
		Phase: PhaseRepair, Attempt: attempt, Passed: true, NeedsRepair: true,
		Evidence: publishAttemptEvidence(attemptResult, feedback, input.Diff),
	}
	return state, nil
}
