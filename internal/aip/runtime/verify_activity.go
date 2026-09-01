package runtime

import (
	"context"
	"fmt"
	"path/filepath"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/intent"
)

type VerifyActivityInput struct {
	Request                      ExecutionRequest
	Result                       ExecutionResult
	Attempt                      AttemptResult
	Diff                         []byte
	Baseline                     []CommandResult
	AuthorityScope               contract.ScopeProposal
	AcceptanceFailureFingerprint string
}

type VerifyActivityState struct {
	Request            ExecutionRequest
	Result             ExecutionResult
	Attempt            AttemptResult
	Outcome            PhaseOutcome
	MechanicalPass     bool
	MechanicalFeedback *FailureEvidence
	HardStop           bool
}

// VerifyActivity runs mechanical acceptance for one immutable candidate. It
// does not invoke Checker, reserve attempts, retry, or decide delivery.
func VerifyActivity(ctx context.Context, input VerifyActivityInput) (state VerifyActivityState, err error) {
	request := input.Request
	result := input.Result
	attemptResult := input.Attempt
	attempt := attemptResult.Attempt
	state.Request = request
	defer func() {
		state.Request = request
		state.Result = result
		state.Attempt = attemptResult
	}()

	setNode(&result, "run", "running", attempt)
	commands, err := RunCommands(ctx, request.Workspace.Root, request.Commands)
	if err != nil {
		return state, err
	}
	attemptResult.Commands = commands
	if request.ArtifactsDir != "" {
		name := fmt.Sprintf("attempt-%d-commands.json", attempt)
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, name), publicCommandResults(commands)); err != nil {
			return state, err
		}
		attemptResult.CommandArtifact = name
		setNodeArtifact(&result, "run", name)
	}
	if stop := commandInfrastructureStop(commands); stop != "" {
		setNode(&result, "run", "blocked", attempt)
		result.Attempts = append(result.Attempts, attemptResult)
		result.State, result.StopReason = contract.StateNeedsHumanReview, stop
		state.HardStop = true
		return state, nil
	}
	if request.AcceptancePlan != nil && request.AcceptancePlan.Mode == contract.VerificationManual && len(request.Commands) == 0 {
		// The absence of a pre-existing executable oracle is not an implementation
		// failure. Preserve the Worker candidate and stop automatic completion at
		// the verification boundary without routing it into another repair attempt.
		setNode(&result, "run", "skipped", attempt)
		setNode(&result, "assert", "blocked", attempt)
		attemptResult.TechnicalPass = false
		if attemptResult.CandidateCheckpoint != nil {
			checkpoint := attemptResult.CandidateCheckpoint.Normalize()
			checkpoint.VerificationStatus = "unverified"
			attemptResult.CandidateCheckpoint = &checkpoint
			if request.CandidateStore != nil {
				request.CandidateStore.Save(checkpoint)
			}
			for index := range result.CandidateCheckpoints {
				if result.CandidateCheckpoints[index].Attempt == checkpoint.Attempt {
					result.CandidateCheckpoints[index] = checkpoint
				}
			}
		}
		result.Attempts = append(result.Attempts, attemptResult)
		result.FinalDiff = append([]byte(nil), input.Diff...)
		result.FinalSHA256 = attemptResult.PatchSHA256
		result.State = contract.StateNeedsHumanReview
		result.StopReason = "verification-unavailable"
		result.CurrentNode = "verification"
		result.NodeStopReason = result.StopReason
		state.Outcome = PhaseOutcome{
			Phase: PhaseVerify, Attempt: attempt, StopReason: result.StopReason,
			Evidence: publishAttemptEvidence(attemptResult, nil, input.Diff),
		}
		state.HardStop = true
		return state, nil
	}
	setNode(&result, "run", "passed", attempt)
	technical := commandsPass(commands, input.Baseline)
	hiddenPatchRequired := len(request.HiddenOverlay.Patch) > 0
	hiddenInteractionRequired := len(request.HiddenOverlay.InteractionCases) > 0
	hiddenRequired := hiddenPatchRequired || hiddenInteractionRequired
	hiddenPatchRan := false
	hiddenInteractionRan := false
	hiddenPatchPassed := !hiddenPatchRequired
	hiddenInteractionPassed := !hiddenInteractionRequired
	attemptResult.HiddenVerification = HiddenVerificationNotApplicable
	if hiddenRequired {
		attemptResult.HiddenVerification = HiddenVerificationNotRun
	}
	if technical && hiddenPatchRequired {
		hiddenCommands, hiddenPass, hiddenErr := runHiddenOverlay(ctx, request, input.Diff, attempt)
		if hiddenErr != nil {
			setNode(&result, "assert", "blocked", attempt)
			attemptResult.ScopeFindings = append(attemptResult.ScopeFindings, "hidden-overlay-error:"+hiddenErr.Error())
			result.Attempts = append(result.Attempts, attemptResult)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "hidden-overlay-invalid"
			state.HardStop = true
			return state, nil
		}
		productionPaths := append(append([]string(nil), input.AuthorityScope.WritePaths...), input.AuthorityScope.CreatePaths...)
		if hiddenExecutionErr := hiddenOverlayExecutionError(hiddenCommands, request.HiddenOverlay.Paths, productionPaths); hiddenExecutionErr != "" {
			setNode(&result, "assert", "blocked", attempt)
			attemptResult.HiddenCommands = hiddenCommands
			attemptResult.ScopeFindings = append(attemptResult.ScopeFindings, "hidden-overlay-error:"+hiddenExecutionErr)
			result.Attempts = append(result.Attempts, attemptResult)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "hidden-overlay-invalid"
			state.HardStop = true
			return state, nil
		}
		attemptResult.HiddenCommands = hiddenCommands
		hiddenPatchRan = true
		hiddenPatchPassed = hiddenPass
		technical = hiddenPass
	}
	if len(request.TaskView.ObservationPlans) == 0 {
		setNode(&result, "observe", "skipped", attempt)
	} else if technical {
		setNode(&result, "observe", "running", attempt)
		receipts, observationPass, manualReview, observationStop, observationErr := runRuntimeObservations(ctx, request, attempt)
		if observationErr != nil {
			return state, observationErr
		}
		attemptResult.Observations = receipts
		if manualReview || observationStop != "" {
			setNode(&result, "observe", "blocked", attempt)
			result.Attempts = append(result.Attempts, attemptResult)
			result.State = contract.StateNeedsHumanReview
			result.StopReason = firstNonEmpty(observationStop, "manual-observation-required")
			state.HardStop = true
			return state, nil
		}
		technical = observationPass
		if technical {
			setNode(&result, "observe", "passed", attempt)
		} else {
			setNode(&result, "observe", "failed", attempt)
		}
	} else {
		setNode(&result, "observe", "skipped", attempt)
	}
	if technical && hiddenInteractionRequired {
		hiddenReceipts, hiddenPass, manualReview, observationStop, hiddenErr := runHiddenObservationOverlay(ctx, request, input.Diff, attempt)
		if hiddenErr != nil || manualReview || observationStop != "" {
			setNode(&result, "observe", "blocked", attempt)
			attemptResult.HiddenObservations = hiddenReceipts
			result.Attempts = append(result.Attempts, attemptResult)
			result.State, result.StopReason = contract.StateNeedsHumanReview, firstNonEmpty(observationStop, "hidden-observation-invalid")
			state.HardStop = true
			return state, nil
		}
		attemptResult.HiddenObservations = hiddenReceipts
		hiddenInteractionRan = true
		hiddenInteractionPassed = hiddenPass
		technical = hiddenPass
	}
	hiddenRan := (!hiddenPatchRequired || hiddenPatchRan) && (!hiddenInteractionRequired || hiddenInteractionRan)
	hiddenPassed := hiddenRequired && hiddenRan && hiddenPatchPassed && hiddenInteractionPassed
	attemptResult.HiddenPassed = hiddenPassed
	if hiddenRequired {
		switch {
		case hiddenPassed:
			attemptResult.HiddenVerification = HiddenVerificationPassed
		case !hiddenRan:
			attemptResult.HiddenVerification = HiddenVerificationNotRun
		default:
			attemptResult.HiddenVerification = HiddenVerificationFailed
		}
	}
	if technical && request.AcceptancePlan != nil {
		technical = intent.ValidateAcceptanceEvidence(*request.AcceptancePlan, intent.AcceptanceEvidence{
			Baseline: commandEvidence(input.Baseline), After: commandEvidence(commands),
			BaselineObservations: result.BaselineObservations, AfterObservations: attemptResult.Observations,
			FailureFingerprint: input.AcceptanceFailureFingerprint,
		}) == nil
	}
	setNode(&result, "assert", "running", attempt)
	if technical {
		setNode(&result, "assert", "passed", attempt)
	} else {
		setNode(&result, "assert", "failed", attempt)
	}
	attemptResult.TechnicalPass = technical
	var feedback *FailureEvidence
	if !technical {
		feedback = attemptFailureEvidence(attemptResult, request.HiddenOverlay)
	}
	state.MechanicalPass = technical
	state.MechanicalFeedback = feedback
	state.Outcome = PhaseOutcome{
		Phase: PhaseVerify, Attempt: attempt, Passed: technical, NeedsRepair: !technical,
		Evidence: publishAttemptEvidence(attemptResult, feedback, input.Diff),
	}
	return state, nil
}
