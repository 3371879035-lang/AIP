package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/intent"
)

// PrecheckActivityState is the immutable handoff from precheck to later
// mechanical activities. It contains no graph position or retry authority.
type PrecheckActivityState struct {
	Request                      ExecutionRequest
	Result                       ExecutionResult
	AuthorityScope               contract.ScopeProposal
	Assertions                   contract.AssertionBundle
	Baseline                     []CommandResult
	FrozenTestHashes             map[string]string
	TargetLifecycle              []graph.TargetLifecycle
	AcceptanceFailureFingerprint string
}

// PrecheckActivity validates and freezes all execution inputs before a Builder
// attempt. It performs no retry and cannot advance the execution graph.
func PrecheckActivity(ctx context.Context, request ExecutionRequest) (state PrecheckActivityState, err error) {
	var result ExecutionResult
	var authorityScope contract.ScopeProposal
	var assertions contract.AssertionBundle
	var baseline []CommandResult
	var frozenTestHashes map[string]string
	var targetLifecycle []graph.TargetLifecycle
	var acceptanceFailureFingerprint string
	defer func() {
		state = PrecheckActivityState{
			Request: request, Result: result, AuthorityScope: authorityScope,
			Assertions: assertions, Baseline: baseline, FrozenTestHashes: frozenTestHashes,
			TargetLifecycle: targetLifecycle, AcceptanceFailureFingerprint: acceptanceFailureFingerprint,
		}
	}()

	if request.Worker == nil {
		return state, errors.New("worker is required")
	}
	if err := ValidateProgram(request.Program); err != nil {
		return state, err
	}
	if err := validateTaskView(request.TaskView, request.Program); err != nil {
		return state, err
	}
	if err := validateFrozenHiddenOverlay(request.HiddenOverlay); err != nil {
		return state, err
	}
	if err := validateHiddenInteractionContract(request); err != nil {
		return state, err
	}
	if request.AcceptancePlan != nil {
		if err := intent.ValidateAcceptancePlan(request.Program.Requirements, *request.AcceptancePlan); err != nil {
			return state, fmt.Errorf("acceptance plan invalid: %w", err)
		}
	}
	authorityScope = request.AuthorityScope
	if strings.TrimSpace(authorityScope.ID) == "" {
		authorityScope = request.Scope
	}
	if err := ValidateExecutionCommands(request.Program, authorityScope, request.Commands, request.ObservationStarts); err != nil {
		return state, err
	}
	if err := validateObservationContract(request, authorityScope); err != nil {
		return state, err
	}
	if request.BudgetUSD <= 0 {
		request.BudgetUSD = 0.10
	}
	ensureExecutionAttemptState(&request)
	assertions, err = freezeCheckerAssertions(request, authorityScope)
	if err != nil {
		return state, err
	}
	result = ExecutionResult{State: contract.StatePrecheck, NodeResults: newNodeResults(), BuilderAttemptLedger: request.AttemptLedger.Snapshot()}
	result.onNode = func(node NodeResult) {
		if request.OnNode != nil {
			request.OnNode(node)
		}
	}
	setNode(&result, "inspect", "running", 0)
	if err := request.Workspace.Reset(); err != nil {
		return state, fmt.Errorf("restore frozen baseline: %w", err)
	}
	targetLifecycle, err = buildTargetLifecycle(request.Workspace.Root, request.Scope)
	if err != nil {
		return state, fmt.Errorf("build target lifecycle: %w", err)
	}
	if len(bytes.TrimSpace(request.FrozenPublicPatch)) > 0 {
		if err := request.Workspace.ApplyPatch(request.FrozenPublicPatch); err != nil {
			return state, fmt.Errorf("apply frozen acceptance: %w", err)
		}
	}
	frozenTestHashes, err = hashFrozenFiles(request.Workspace.Root, request.FrozenTestPaths)
	if err != nil {
		return state, fmt.Errorf("freeze acceptance files: %w", err)
	}
	result.TargetLifecycle = targetLifecycle
	if request.ArtifactsDir != "" {
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "target-lifecycle-baseline.json"), targetLifecycle); err != nil {
			return state, err
		}
	}
	baseline, err = RunCommands(ctx, request.Workspace.Root, request.Commands)
	if err != nil {
		return state, err
	}
	if request.ArtifactsDir != "" {
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "precheck-commands.json"), baseline); err != nil {
			return state, err
		}
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "assertion-bundle.json"), assertions); err != nil {
			return state, err
		}
		setNodeArtifact(&result, "inspect", "precheck-commands.json")
		setNodeArtifact(&result, "inspect", "assertion-bundle.json")
	}
	if stop := commandInfrastructureStop(baseline); stop != "" {
		setNode(&result, "inspect", "blocked", 0)
		result.State, result.StopReason = contract.StateNeedsHumanReview, stop
		if IsHumanPrerequisiteStop(stop) {
			result.State = contract.StateNeedsInput
		}
		return state, nil
	}
	if request.Verifier != nil {
		verified, verifyErr := request.Verifier.Prepare(ctx, VerifierInput{Intent: request.Intent, Program: request.Program, Scope: request.Scope, Baseline: baseline, Commands: request.Commands})
		if verifyErr != nil {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-error"
			return state, nil
		}
		if err := intent.ValidateAcceptancePlan(request.Program.Requirements, verified.Plan); err != nil {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "acceptance-not-frozen"
			return state, nil
		}
		request.AcceptancePlan = &verified.Plan
		if len(verified.PublicPatch) > 0 {
			paths, pathErr := patchPaths(verified.PublicPatch)
			if pathErr != nil || len(paths) == 0 || len(request.VerifierTestPaths) == 0 || !allPathsWithin(paths, request.VerifierTestPaths) {
				setNode(&result, "decide", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-test-scope-invalid"
				return state, nil
			}
			if err := request.Workspace.ApplyPatch(verified.PublicPatch); err != nil {
				setNode(&result, "decide", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-test-patch-invalid"
				return state, nil
			}
			request.Scope.WritePaths = contract.NormalizeStrings(append(request.Scope.WritePaths, request.VerifierTestPaths...))
			frozenBaseline, runErr := RunCommands(ctx, request.Workspace.Root, request.Commands)
			if runErr != nil || !anyCommandFailed(frozenBaseline) {
				setNode(&result, "decide", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-test-did-not-fail"
				return state, nil
			}
			request.FrozenPublicPatch = append([]byte(nil), verified.PublicPatch...)
			request.FrozenTestPaths = append([]string(nil), paths...)
			frozenTestHashes, err = hashFrozenFiles(request.Workspace.Root, request.FrozenTestPaths)
			if err != nil {
				return state, err
			}
			baseline = frozenBaseline
			if request.ArtifactsDir != "" {
				if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "frozen-test-baseline.json"), frozenBaseline); err != nil {
					return state, err
				}
			}
		}
		if request.ArtifactsDir != "" {
			if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "verifier-plan.json"), verified.Plan); err != nil {
				return state, err
			}
			setNodeArtifact(&result, "decide", "verifier-plan.json")
		}
	}
	if request.AcceptancePlan != nil {
		if request.AcceptancePlan.Mode == contract.VerificationExistingFailure && len(request.FrozenBaseline) == 0 && request.Verifier != nil {
			request.FrozenBaseline = append([]CommandResult(nil), baseline...)
		}
		acceptanceFailureFingerprint, err = validateFrozenAcceptanceBaseline(*request.AcceptancePlan, request.FrozenBaseline, baseline, len(bytes.TrimSpace(request.FrozenPublicPatch)) > 0)
		if err != nil {
			setNode(&result, "inspect", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "acceptance-baseline-drift"
			return state, nil
		}
	}
	if (request.Complexity == contract.ComplexityStandard || request.Complexity == contract.ComplexityComplex) && request.Verifier == nil && request.AcceptancePlan == nil {
		setNode(&result, "decide", "blocked", 0)
		result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-required"
		return state, nil
	}
	if request.Complexity == contract.ComplexityComplex {
		if request.Critic == nil && request.HiddenOverlay.SessionID == "" && (!request.AcceptanceCriticDeferred || !request.OutcomeReviewRequired) {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "critic-required"
			return state, nil
		}
		if request.Critic != nil {
			criticResult, criticErr := request.Critic.Review(ctx, CriticInput{Intent: request.Intent, Program: request.Program, Scope: authorityScope, Acceptance: request.Acceptance})
			if criticErr != nil || !criticResult.Reproducible {
				setNode(&result, "decide", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "critic-not-reproducible"
				return state, nil
			}
		}
	}
	if len(request.TaskView.ObservationPlans) > 0 {
		if preflightErr := preflightRuntimeObservers(ctx, request); preflightErr != nil {
			setNode(&result, "observe", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, preflightErr.Error()
			return state, nil
		}
		baselineObservations, baselinePass, manualReview, observationStop, observationErr := runRuntimeObservations(ctx, request, 0)
		if observationErr != nil {
			return state, observationErr
		}
		result.BaselineObservations = baselineObservations
		if request.ArtifactsDir != "" {
			if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "baseline-observations.json"), baselineObservations); writeErr != nil {
				return state, fmt.Errorf("persist baseline observations: %w", writeErr)
			}
			setNodeArtifact(&result, "observe", "baseline-observations.json")
		}
		if manualReview || observationStop != "" {
			setNode(&result, "observe", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, firstNonEmpty(observationStop, "manual-observation-required")
			return state, nil
		}
		baselineHash, hashErr := observationOutcomeSHA256(baselineObservations)
		if hashErr != nil || baselineHash != request.AcceptancePlan.ObservationBaselineSHA256 {
			setNode(&result, "observe", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "observation-baseline-drift"
			return state, nil
		}
		switch request.AcceptancePlan.Mode {
		case contract.VerificationGeneratedFailure, contract.VerificationExistingFailure:
			if baselinePass {
				setNode(&result, "observe", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-observation-did-not-fail"
				return state, nil
			}
		case contract.VerificationRegressionOnly:
			if !baselinePass {
				setNode(&result, "observe", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "regression-observation-baseline-failed"
				return state, nil
			}
		}
	}
	setNode(&result, "inspect", "passed", 0)
	setNode(&result, "decide", "running", 0)
	if request.Checker != nil && strings.TrimSpace(request.TaskView.Version) == "" {
		precheckInput := checker.Input{
			CheckerSessionID: request.CheckerSessionID, CallID: "precheck-1", Phase: "precheck",
			Brief: request.Brief, Intent: request.Intent, Acceptance: request.Acceptance,
			Program: request.Program, Scope: authorityScope, Assertions: assertions,
			BaselineOutput: formatCommandEvidence(baseline),
		}
		if err := checker.ValidateInput(precheckInput, ""); err != nil {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "checker-precheck-boundary-invalid"
			return state, nil
		}
		precheckReview, checkErr := request.Checker.Review(ctx, precheckInput)
		if checkErr != nil {
			result.PrecheckReview = precheckReview
			if request.ArtifactsDir != "" && hasCheckReviewEvidence(precheckReview) {
				if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "precheck-checker-error.json"), precheckReview); writeErr != nil {
					return state, fmt.Errorf("persist precheck checker evidence: %w", writeErr)
				}
			}
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, budgetOr("checker-precheck-error", request.Budget)
			return state, nil
		}
		if err := validateCheckReview(precheckInput, precheckReview, ""); err != nil {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "checker-response-boundary-invalid"
			return state, nil
		}
		result.PrecheckReview = precheckReview
		result.Precheck = precheckReview.Result
		if request.ArtifactsDir != "" {
			if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "precheck-checker.json"), precheckReview); err != nil {
				return state, err
			}
			setNodeArtifact(&result, "decide", "precheck-checker.json")
		}
		if precheckReview.Result.Verdict != "pass" {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "checker-precheck-"+precheckReview.Result.Verdict
			return state, nil
		}
	}
	setNode(&result, "decide", "passed", 0)
	result.State = contract.StateExecuting
	return state, nil
}
