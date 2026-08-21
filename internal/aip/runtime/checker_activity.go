package runtime

import (
	"context"
	"fmt"
	"path/filepath"

	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/observation"
)

type CheckerActivityInput struct {
	Request        ExecutionRequest
	Result         ExecutionResult
	Attempt        AttemptResult
	Worker         WorkerResult
	Diff           []byte
	AuthorityScope contract.ScopeProposal
	Assertions     contract.AssertionBundle
}

type CheckerActivityState struct {
	Request  ExecutionRequest
	Result   ExecutionResult
	Attempt  AttemptResult
	Outcome  PhaseOutcome
	Passed   bool
	Feedback *FailureEvidence
	HardStop bool
}

// CheckerActivity independently reviews a mechanically verified candidate.
// It never reads the Builder transcript, retries work, or changes graph state.
func CheckerActivity(ctx context.Context, input CheckerActivityInput) (state CheckerActivityState, err error) {
	request := input.Request
	result := input.Result
	attemptResult := input.Attempt
	attempt := attemptResult.Attempt
	state.Request = request
	state.Passed = true
	defer func() {
		state.Request = request
		state.Result = result
		state.Attempt = attemptResult
	}()

	if request.Checker == nil {
		state.Outcome = PhaseOutcome{Phase: PhasePostcheck, Attempt: attempt, Passed: true, Evidence: publishAttemptEvidence(attemptResult, nil, input.Diff)}
		return state, nil
	}
	setNode(&result, "review", "running", attempt)
	checkInput := checker.Input{
		CheckerSessionID: request.CheckerSessionID,
		CallID:           fmt.Sprintf("postcheck-%d", attempt),
		Phase:            "postcheck",
		Brief:            request.Brief,
		Intent:           request.Intent,
		Acceptance:       request.Acceptance,
		Program:          request.Program,
		Scope:            input.AuthorityScope,
		Assertions:       input.Assertions,
		CanonicalDiff:    string(input.Diff),
		TestOutput:       formatCommandEvidence(attemptResult.Commands),
		Observations:     append(append([]observation.Receipt(nil), attemptResult.Observations...), attemptResult.HiddenObservations...),
	}
	if err := checker.ValidateInput(checkInput, input.Worker.SessionID); err != nil {
		setNode(&result, "review", "blocked", attempt)
		result.Attempts = append(result.Attempts, attemptResult)
		result.State, result.StopReason = contract.StateNeedsHumanReview, "checker-boundary-invalid"
		state.Passed, state.HardStop = false, true
		return state, nil
	}
	checkReview, checkErr := request.Checker.Review(ctx, checkInput)
	updateBudgetEvidence(&result, request.Budget)
	if checkErr != nil {
		attemptResult.CheckerReview = checkReview
		if request.ArtifactsDir != "" && hasCheckReviewEvidence(checkReview) {
			name := fmt.Sprintf("attempt-%d-checker-error.json", attempt)
			if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, name), checkReview); writeErr != nil {
				return state, fmt.Errorf("persist checker evidence for attempt %d: %w", attempt, writeErr)
			}
			attemptResult.CheckerArtifact = name
		}
		result.Attempts = append(result.Attempts, attemptResult)
		result.State, result.StopReason = contract.StateNeedsHumanReview, budgetOr("checker-error", request.Budget)
		state.Passed, state.HardStop = false, true
		return state, nil
	}
	if err := validateCheckReview(checkInput, checkReview, input.Worker.SessionID); err != nil {
		setNode(&result, "review", "blocked", attempt)
		result.Attempts = append(result.Attempts, attemptResult)
		result.State, result.StopReason = contract.StateNeedsHumanReview, "checker-response-boundary-invalid"
		state.Passed, state.HardStop = false, true
		return state, nil
	}
	checkResult := checkReview.Result
	attemptResult.Checker = checkResult
	attemptResult.CheckerReview = checkReview
	if request.ArtifactsDir != "" {
		name := fmt.Sprintf("attempt-%d-checker.json", attempt)
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, name), checkReview); err != nil {
			return state, err
		}
		attemptResult.CheckerArtifact = name
		setNodeArtifact(&result, "review", name)
	}
	switch checkResult.Verdict {
	case "repair", "needs_human_review", "blocked":
		state.Passed = false
		state.Feedback = attemptFailureEvidence(attemptResult, request.HiddenOverlay)
		setNode(&result, "review", "failed", attempt)
	default:
		setNode(&result, "review", "passed", attempt)
	}
	attemptResult.TechnicalPass = state.Passed
	state.Outcome = PhaseOutcome{
		Phase: PhasePostcheck, Attempt: attempt, Passed: state.Passed, NeedsRepair: !state.Passed,
		Evidence: publishAttemptEvidence(attemptResult, state.Feedback, input.Diff),
	}
	return state, nil
}
