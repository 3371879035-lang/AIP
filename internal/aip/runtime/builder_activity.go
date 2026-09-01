package runtime

import (
	"context"
	"fmt"
	"path/filepath"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

type BuilderActivityInput struct {
	Request          ExecutionRequest
	Result           ExecutionResult
	FrozenTestHashes map[string]string
	TargetLifecycle  []graph.TargetLifecycle
	Feedback         *FailureEvidence
	LastFingerprint  string
}

type BuilderActivityState struct {
	Request      ExecutionRequest
	Result       ExecutionResult
	Attempt      AttemptResult
	Worker       WorkerResult
	Diff         []byte
	DiffSHA256   string
	Outcome      PhaseOutcome
	NextFeedback *FailureEvidence
	HardStop     bool
}

type builderCandidateInput struct {
	Request          ExecutionRequest
	Result           ExecutionResult
	FrozenTestHashes map[string]string
	TargetLifecycle  []graph.TargetLifecycle
	LastFingerprint  string
	Attempt          int
	Worker           WorkerResult
	WorkerErr        error
	ArtifactStem     string
}

// BuilderActivity creates exactly one complete candidate version. It never
// runs acceptance commands, invokes Checker, retries, or advances the graph.
func BuilderActivity(ctx context.Context, input BuilderActivityInput) (state BuilderActivityState, err error) {
	request := input.Request
	result := input.Result
	state.Request, state.Result = request, result
	reservation, allowed := graph.BuilderAttemptReservation{}, false
	if request.AttemptReservationProvider != nil {
		reservation, allowed = request.AttemptReservationProvider("builder")
	} else {
		reservation, allowed = request.AttemptLedger.Reserve("legacy-runtime-builder")
	}
	if !allowed {
		result.State, result.StopReason = contract.StateNeedsHumanReview, "repair-limit"
		result.NodeStopReason = result.StopReason
		result.BuilderAttemptLedger = request.AttemptLedger.Snapshot()
		state.HardStop = true
		return state, nil
	}
	attempt := reservation.Attempt
	result.BuilderAttemptLedger = request.AttemptLedger.Snapshot()
	if err := restoreWorkspaceForAttempt(request.Workspace, request.FrozenPublicPatch, request.CandidateStore); err != nil {
		return state, err
	}
	setNode(&result, "synthesize", "running", attempt)
	decisionContext := request.DecisionContext
	if request.DecisionContextProvider != nil {
		decisionContext = request.DecisionContextProvider()
	}
	workerFeedback := input.Feedback
	if request.FeedbackProvider != nil {
		workerFeedback = request.FeedbackProvider(workerFeedback)
	}
	workerResult, workerErr := request.Worker.Execute(ctx, WorkerRequest{
		Program: request.Program, TaskView: request.TaskView, DecisionContext: decisionContext,
		Research: request.Research, WorkspaceRoot: request.Workspace.Root, Attempt: attempt,
		Feedback: workerFeedback, Commands: request.Commands, DynamicExecutables: request.DynamicExecutables,
		AuthorityEnvelope: request.AuthorityEnvelope, AuthorizeAction: request.AuthorizeAction,
	})
	return completeBuilderCandidate(builderCandidateInput{
		Request: request, Result: result, FrozenTestHashes: input.FrozenTestHashes,
		TargetLifecycle: input.TargetLifecycle, LastFingerprint: input.LastFingerprint,
		Attempt: attempt, Worker: workerResult, WorkerErr: workerErr,
		ArtifactStem: fmt.Sprintf("attempt-%d", attempt),
	})
}

// completeBuilderCandidate applies one Worker result to the current isolated
// workspace and records a cumulative candidate checkpoint. It deliberately
// does not reserve an attempt or run verification, so both the ordinary
// Builder and a sequence of L2-compiled L3 packages share one mechanical path.
func completeBuilderCandidate(input builderCandidateInput) (state BuilderActivityState, err error) {
	request := input.Request
	result := input.Result
	attempt := input.Attempt
	workerResult := input.Worker
	attemptResult := AttemptResult{Attempt: attempt, WorkerSession: workerResult.SessionID, WorkerCall: workerResult.CallID, CostUSD: workerResult.CostUSD, Cost: workerResult.Cost}
	state.Request, state.Result, state.Worker = request, result, workerResult
	defer func() {
		state.Request = request
		state.Result = result
	}()
	result.SpentUSD += workerResult.CostUSD
	if request.ArtifactsDir != "" && workerResult.Transcript != "" {
		name := input.ArtifactStem + "-worker.jsonl"
		if err := WriteArtifact(filepath.Join(request.ArtifactsDir, name), []byte(workerResult.Transcript)); err != nil {
			return state, err
		}
		attemptResult.WorkerTranscript = name
		setNodeArtifact(&result, "synthesize", name)
	}
	if input.WorkerErr != nil {
		setNode(&result, "synthesize", "failed", attempt)
		attemptResult.ScopeFindings = []string{"worker_error:" + input.WorkerErr.Error()}
		result.Attempts = append(result.Attempts, attemptResult)
		result.State, result.StopReason = contract.StateNeedsHumanReview, budgetOr("worker-error", request.Budget)
		state.Attempt, state.HardStop = attemptResult, true
		return state, nil
	}
	removedArtifacts, err := request.Workspace.RemoveKnownRuntimeArtifacts()
	if err != nil {
		return state, fmt.Errorf("remove worker runtime artifacts: %w", err)
	}
	attemptResult.RuntimeArtifacts = removedArtifacts
	if err := validateFrozenFiles(request.Workspace.Root, input.FrozenTestHashes); err != nil {
		setNode(&result, "patch", "failed", attempt)
		attemptResult.ScopeFindings = []string{err.Error()}
		result.Attempts = append(result.Attempts, attemptResult)
		result.State, result.StopReason = contract.StateNeedsHumanReview, "frozen-test-modified"
		state.Attempt, state.HardStop = attemptResult, true
		return state, nil
	}
	setNode(&result, "synthesize", "passed", attempt)
	setNode(&result, "patch", "running", attempt)
	if len(workerResult.Patch) > 0 {
		if err := request.Workspace.ApplyPatch(workerResult.Patch); err != nil {
			setNode(&result, "patch", "failed", attempt)
			attemptResult.ScopeFindings = []string{"invalid_patch:" + err.Error()}
			result.Attempts = append(result.Attempts, attemptResult)
			feedback := failureEvidence("invalid-patch", nil, attemptResult.ScopeFindings)
			result.State = contract.StateNeedsHumanReview
			result.StopReason = "invalid-patch"
			if repeated(input.LastFingerprint, feedback.Fingerprint) {
				result.StopReason = "repeated-failure"
				state.HardStop = true
			}
			state.Attempt, state.NextFeedback = attemptResult, feedback
			state.Outcome = PhaseOutcome{Phase: PhaseBuilder, Attempt: attempt, NeedsRepair: true, StopReason: result.StopReason, Evidence: publishAttemptEvidence(attemptResult, feedback)}
			return state, nil
		}
	}
	changes, err := request.Workspace.Changes()
	if err != nil {
		return state, err
	}
	paths, findings := ValidateChangesWithAuthority(changes, request.Scope, request.AuthorityEnvelope)
	attemptResult.ChangedPaths, attemptResult.AcceptancePaths = partitionWorkerAndAcceptancePaths(paths, request.FrozenTestPaths)
	attemptResult.DeliveryPaths = paths
	attemptResult.ScopeFindings = findings
	attemptResult.ScopeValid = len(findings) == 0
	attemptResult.TargetLifecycle, err = updateTargetLifecycle(request.Workspace.Root, input.TargetLifecycle, request.CandidateStore)
	if err != nil {
		return state, fmt.Errorf("update target lifecycle: %w", err)
	}
	result.TargetLifecycle = append([]graph.TargetLifecycle(nil), attemptResult.TargetLifecycle...)
	if !attemptResult.ScopeValid {
		setNode(&result, "patch", "failed", attempt)
		result.Attempts = append(result.Attempts, attemptResult)
		result.State, result.StopReason = contract.StateNeedsHumanReview, "scope-violation"
		state.Attempt, state.HardStop = attemptResult, true
		return state, nil
	}
	noSourceChanges := len(changes) == 0
	diff, diffHash, checkpointHash := []byte(nil), "", noSourceChangesSHA256
	if !noSourceChanges {
		diff, diffHash, err = request.Workspace.CanonicalDiff()
		if err != nil {
			setNode(&result, "patch", "failed", attempt)
			attemptResult.ScopeFindings = []string{err.Error()}
			result.Attempts = append(result.Attempts, attemptResult)
			feedback := failureEvidence("no-valid-change", nil, attemptResult.ScopeFindings)
			result.State = contract.StateNeedsHumanReview
			result.StopReason = "no-valid-change"
			if repeated(input.LastFingerprint, feedback.Fingerprint) {
				result.StopReason = "repeated-failure"
				state.HardStop = true
			}
			state.Attempt, state.NextFeedback = attemptResult, feedback
			state.Outcome = PhaseOutcome{Phase: PhaseBuilder, Attempt: attempt, NeedsRepair: true, StopReason: result.StopReason, Evidence: publishAttemptEvidence(attemptResult, feedback)}
			return state, nil
		}
		checkpointHash = diffHash
	}
	result.NoSourceChanges = noSourceChanges
	attemptResult.PatchSHA256 = diffHash
	checkpoint := graph.CandidateCheckpoint{
		Version: graph.ExecutionStateVersion, Attempt: attempt, BaselineCommit: request.Workspace.BaselineCommit,
		BaselineSnapshotHash: request.Workspace.SourceSnapshot.SHA256, CumulativePatchSHA256: checkpointHash,
		ChangedPaths: append([]string(nil), paths...), TargetLifecycle: append([]graph.TargetLifecycle(nil), attemptResult.TargetLifecycle...),
		VerificationStatus: "pending", CumulativePatch: append([]byte(nil), diff...),
	}
	if request.ArtifactsDir != "" {
		name := input.ArtifactStem + ".patch"
		if err := WriteArtifact(filepath.Join(request.ArtifactsDir, name), diff); err != nil {
			return state, err
		}
		attemptResult.PatchArtifact = name
		checkpoint.PatchArtifact = name
		setNodeArtifact(&result, "patch", name)
	}
	if request.CandidateStore != nil {
		request.CandidateStore.Save(checkpoint)
	}
	checkpoint = checkpoint.Normalize()
	attemptResult.CandidateCheckpoint = &checkpoint
	if count := len(result.CandidateCheckpoints); count > 0 && result.CandidateCheckpoints[count-1].Attempt == checkpoint.Attempt {
		result.CandidateCheckpoints[count-1] = checkpoint
	} else {
		result.CandidateCheckpoints = append(result.CandidateCheckpoints, checkpoint)
	}
	if request.ArtifactsDir != "" {
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, input.ArtifactStem+"-candidate-checkpoint.json"), checkpoint); err != nil {
			return state, err
		}
	}
	setNode(&result, "patch", "passed", attempt)
	state.Attempt, state.Diff, state.DiffSHA256 = attemptResult, diff, diffHash
	state.Outcome = PhaseOutcome{Phase: PhaseBuilder, Attempt: attempt, Passed: true, Evidence: publishAttemptEvidence(attemptResult, nil, diff)}
	return state, nil
}
