package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

// MethodBuilderActivityState is the Host-owned cumulative candidate produced
// by one or more serialized L3 work packages. Package calls have isolated
// model sessions; this state, not their transcripts, is the shared handoff.
type MethodBuilderActivityState struct {
	Active            bool
	Finalized         bool
	Attempt           AttemptResult
	LastWorker        WorkerResult
	CompletedPackages []string
	Diff              []byte
	DiffSHA256        string
}

func (r *ActivityRunner) RunBuilderWorkPackage(ctx context.Context, item graph.WorkPackage) (PhaseOutcome, error) {
	if !r.prechecked {
		return PhaseOutcome{Phase: PhaseBuilder}, errors.New("precheck required before Builder work package")
	}
	if item.Responsibility != graph.WorkL3 {
		return PhaseOutcome{Phase: PhaseBuilder}, fmt.Errorf("work package %q is not an L3 package", item.ID)
	}
	if r.built || r.methodBuilder.Finalized {
		return PhaseOutcome{Phase: PhaseBuilder}, errors.New("Builder candidate is already finalized")
	}
	for _, completed := range r.methodBuilder.CompletedPackages {
		if completed == item.ID {
			return PhaseOutcome{Phase: PhaseBuilder, Attempt: r.methodBuilder.Attempt.Attempt}, fmt.Errorf("work package %q already completed", item.ID)
		}
	}
	if !r.methodBuilder.Active {
		reservation, allowed := graph.BuilderAttemptReservation{}, false
		if r.request.AttemptReservationProvider != nil {
			reservation, allowed = r.request.AttemptReservationProvider("method-work-package:" + item.ID)
		} else {
			reservation, allowed = r.request.AttemptLedger.Reserve("legacy-method-work-package:" + item.ID)
		}
		if !allowed {
			r.result.State, r.result.StopReason = contract.StateNeedsHumanReview, "repair-limit"
			r.result.NodeStopReason = r.result.StopReason
			r.result.BuilderAttemptLedger = r.request.AttemptLedger.Snapshot()
			return completedActivityOutcome(PhaseBuilder, r.result), errors.New("Builder attempts exhausted")
		}
		r.methodBuilder = MethodBuilderActivityState{Active: true, Attempt: AttemptResult{Attempt: reservation.Attempt}}
		r.result.BuilderAttemptLedger = r.request.AttemptLedger.Snapshot()
	}
	if err := restoreWorkspaceForAttempt(r.request.Workspace, r.request.FrozenPublicPatch, r.request.CandidateStore); err != nil {
		return PhaseOutcome{Phase: PhaseBuilder, Attempt: r.methodBuilder.Attempt.Attempt}, err
	}
	decisionContext, err := methodPackageDecisionContext(r.request, item)
	if err != nil {
		return PhaseOutcome{Phase: PhaseBuilder, Attempt: r.methodBuilder.Attempt.Attempt}, err
	}
	workerFeedback := r.feedback
	if r.request.FeedbackProvider != nil {
		workerFeedback = r.request.FeedbackProvider(workerFeedback)
	}
	packageCopy := item
	workerResult, workerErr := r.request.Worker.Execute(ctx, WorkerRequest{
		Program: r.request.Program, TaskView: r.request.TaskView, WorkPackage: &packageCopy,
		DecisionContext: decisionContext, Research: r.request.Research,
		WorkspaceRoot: r.request.Workspace.Root, Attempt: r.methodBuilder.Attempt.Attempt,
		Feedback: workerFeedback, Commands: r.request.Commands, DynamicExecutables: r.request.DynamicExecutables,
		AuthorityEnvelope: r.request.AuthorityEnvelope, AuthorizeAction: r.request.AuthorizeAction,
	})
	state, err := completeBuilderCandidate(builderCandidateInput{
		Request: r.request, Result: r.result, FrozenTestHashes: r.precheck.FrozenTestHashes,
		TargetLifecycle: r.precheck.TargetLifecycle, LastFingerprint: r.fingerprint,
		Attempt: r.methodBuilder.Attempt.Attempt, Worker: workerResult, WorkerErr: workerErr,
		ArtifactStem: fmt.Sprintf("attempt-%d-work-%s", r.methodBuilder.Attempt.Attempt, item.ID),
	})
	r.request, r.result = state.Request, state.Result
	if err != nil {
		return state.Outcome, err
	}
	if state.NextFeedback != nil {
		r.feedback = state.NextFeedback
		r.fingerprint = state.NextFeedback.Fingerprint
	}
	if state.HardStop {
		return completedActivityOutcome(PhaseBuilder, r.result), errors.New(firstNonEmpty(r.result.StopReason, "builder-package-stopped"))
	}
	if state.Outcome.NeedsRepair {
		return state.Outcome, errors.New(firstNonEmpty(state.Outcome.StopReason, "builder-package-invalid"))
	}
	r.methodBuilder.Attempt = mergeMethodBuilderAttempt(r.methodBuilder.Attempt, state.Attempt)
	r.methodBuilder.LastWorker = state.Worker
	r.methodBuilder.Diff = append([]byte(nil), state.Diff...)
	r.methodBuilder.DiffSHA256 = state.DiffSHA256
	r.methodBuilder.CompletedPackages = append(r.methodBuilder.CompletedPackages, item.ID)
	return state.Outcome, nil
}

// FinalizeBuilderAttempt converts the cumulative package state into the same
// immutable Builder handoff used by VerifyActivity. It performs no model call
// and consumes no additional Builder attempt.
func (r *ActivityRunner) FinalizeBuilderAttempt(_ context.Context) (PhaseOutcome, error) {
	if !r.prechecked {
		return PhaseOutcome{Phase: PhaseBuilder}, errors.New("precheck required before Builder finalization")
	}
	if !r.methodBuilder.Active || len(r.methodBuilder.CompletedPackages) == 0 {
		return PhaseOutcome{Phase: PhaseBuilder}, errors.New("no L3 work packages completed")
	}
	if r.methodBuilder.Finalized {
		return PhaseOutcome{Phase: PhaseBuilder, Attempt: r.methodBuilder.Attempt.Attempt}, errors.New("Builder candidate already finalized")
	}
	r.builder = BuilderActivityState{
		Request: r.request, Result: r.result, Attempt: r.methodBuilder.Attempt,
		Worker: r.methodBuilder.LastWorker, Diff: append([]byte(nil), r.methodBuilder.Diff...),
		DiffSHA256: r.methodBuilder.DiffSHA256,
		Outcome: PhaseOutcome{Phase: PhaseBuilder, Attempt: r.methodBuilder.Attempt.Attempt, Passed: true,
			Evidence: publishAttemptEvidence(r.methodBuilder.Attempt, nil, r.methodBuilder.Diff)},
	}
	r.methodBuilder.Finalized = true
	r.built = true
	return r.builder.Outcome, nil
}

func (r *ActivityRunner) MethodBuilderActive() bool {
	return r != nil && r.methodBuilder.Active && !r.methodBuilder.Finalized
}

func methodPackageDecisionContext(request ExecutionRequest, item graph.WorkPackage) (string, error) {
	base := request.DecisionContext
	if request.DecisionContextProvider != nil {
		base = request.DecisionContextProvider()
	}
	payload, err := contract.CanonicalJSON(struct {
		WorkPackage   graph.WorkPackage `json:"work_package"`
		SharedContext string            `json:"shared_context,omitempty"`
	}{WorkPackage: item, SharedContext: strings.TrimSpace(base)})
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

func mergeMethodBuilderAttempt(total, current AttemptResult) AttemptResult {
	current.CostUSD += total.CostUSD
	current.Cost = mergeMethodBuilderMoney(total.Cost, current.Cost)
	return current
}

func mergeMethodBuilderMoney(total, current contract.Money) contract.Money {
	if strings.TrimSpace(total.Currency) == "" {
		return current
	}
	if strings.TrimSpace(current.Currency) == "" {
		return total
	}
	if !strings.EqualFold(total.Currency, current.Currency) {
		return contract.Money{}
	}
	current.Amount += total.Amount
	return current
}
