package runtime

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"reasonix/internal/aip/graph"
)

type ExecutionPhase string

const (
	PhasePrecheck  ExecutionPhase = "precheck"
	PhaseBuilder   ExecutionPhase = "builder"
	PhaseVerify    ExecutionPhase = "verify"
	PhasePostcheck ExecutionPhase = "postcheck"
	PhaseRepair    ExecutionPhase = "repair"
)

// PhaseOutcome is a redacted activity result consumed by GraphRunner. It has
// no authority to schedule another activity or declare the run ready.
type PhaseOutcome struct {
	Phase       ExecutionPhase              `json:"phase"`
	Attempt     int                         `json:"attempt,omitempty"`
	Passed      bool                        `json:"passed"`
	NeedsRepair bool                        `json:"needs_repair,omitempty"`
	StopReason  string                      `json:"stop_reason,omitempty"`
	Evidence    *AttemptEvidencePublication `json:"evidence,omitempty"`
}

// ActivityRunner holds immutable outputs between GraphRunner node calls. It
// performs no background work, has no phase gate, and cannot advance itself.
type ActivityRunner struct {
	request         ExecutionRequest
	result          ExecutionResult
	precheck        PrecheckActivityState
	builder         BuilderActivityState
	methodBuilder   MethodBuilderActivityState
	verify          VerifyActivityState
	checker         CheckerActivityState
	prechecked      bool
	built           bool
	verified        bool
	postchecked     bool
	readOnlyRuntime bool
	feedback        *FailureEvidence
	fingerprint     string
}

func NewActivityRunner(request ExecutionRequest) *ActivityRunner {
	ensureExecutionAttemptState(&request)
	return &ActivityRunner{request: request}
}

func (r *ActivityRunner) RunPrecheck(ctx context.Context) (PhaseOutcome, error) {
	state, err := PrecheckActivity(ctx, r.request)
	r.precheck = state
	r.request, r.result = state.Request, state.Result
	if err != nil {
		return completedActivityOutcome(PhasePrecheck, r.result), err
	}
	if r.result.State != "executing" {
		return completedActivityOutcome(PhasePrecheck, r.result), errors.New(firstNonEmpty(r.result.StopReason, "precheck-stopped"))
	}
	r.prechecked = true
	return PhaseOutcome{Phase: PhasePrecheck, Passed: true}, nil
}

func (r *ActivityRunner) RunBuilderAttempt(ctx context.Context) (PhaseOutcome, error) {
	if !r.prechecked {
		return PhaseOutcome{Phase: PhaseBuilder}, errors.New("precheck required before builder")
	}
	if r.methodBuilder.Active {
		return PhaseOutcome{Phase: PhaseBuilder, Attempt: r.methodBuilder.Attempt.Attempt}, errors.New("L3 work packages require Builder finalization")
	}
	r.result.NoSourceChanges = false
	state, err := BuilderActivity(ctx, BuilderActivityInput{
		Request: r.request, Result: r.result, FrozenTestHashes: r.precheck.FrozenTestHashes,
		TargetLifecycle: r.precheck.TargetLifecycle, Feedback: r.feedback, LastFingerprint: r.fingerprint,
	})
	r.builder = state
	r.request, r.result = state.Request, state.Result
	if err != nil {
		return state.Outcome, err
	}
	if state.NextFeedback != nil {
		r.feedback = state.NextFeedback
		r.fingerprint = state.NextFeedback.Fingerprint
	}
	if state.HardStop {
		return completedActivityOutcome(PhaseBuilder, r.result), errors.New(firstNonEmpty(r.result.StopReason, "builder-stopped"))
	}
	if state.Outcome.NeedsRepair {
		return state.Outcome, errors.New(firstNonEmpty(state.Outcome.StopReason, "builder-candidate-invalid"))
	}
	r.built = true
	return state.Outcome, nil
}

// RunReadOnlyRuntime marks a Host-approved existing runtime command ready for
// mechanical verification. It never invokes the worker, modifies the
// workspace, or reserves a Builder attempt.
func (r *ActivityRunner) RunReadOnlyRuntime(_ context.Context) (PhaseOutcome, error) {
	if !r.prechecked {
		return PhaseOutcome{Phase: PhaseBuilder}, errors.New("precheck required before read-only runtime verification")
	}
	if len(r.precheck.AuthorityScope.WritePaths)+len(r.precheck.AuthorityScope.CreatePaths) != 0 {
		return PhaseOutcome{Phase: PhaseBuilder}, errors.New("read-only runtime plan has write authority")
	}
	const sessionID = "host-read-only-runtime"
	r.result.NoSourceChanges = true
	attempt := AttemptResult{
		Attempt: 0, WorkerSession: sessionID, WorkerCall: "read-only-runtime",
		ScopeValid: true, TargetLifecycle: append([]graph.TargetLifecycle(nil), r.precheck.TargetLifecycle...),
	}
	r.builder = BuilderActivityState{
		Request: r.request, Result: r.result, Attempt: attempt,
		Worker: WorkerResult{SessionID: sessionID, CallID: "read-only-runtime"},
	}
	setNode(&r.result, "synthesize", "skipped", 0)
	setNode(&r.result, "patch", "skipped", 0)
	r.readOnlyRuntime, r.built = true, true
	return PhaseOutcome{Phase: PhaseBuilder, Attempt: 0, Passed: true, StopReason: "read-only-runtime-ready"}, nil
}

func (r *ActivityRunner) VerifyAttempt(ctx context.Context) (PhaseOutcome, error) {
	if !r.built {
		return PhaseOutcome{Phase: PhaseVerify}, errors.New("builder required before verification")
	}
	state, err := VerifyActivity(ctx, VerifyActivityInput{
		Request: r.request, Result: r.result, Attempt: r.builder.Attempt, Diff: r.builder.Diff,
		Baseline: r.precheck.Baseline, AuthorityScope: r.precheck.AuthorityScope,
		AcceptanceFailureFingerprint: r.precheck.AcceptanceFailureFingerprint,
	})
	r.verify = state
	r.request, r.result = state.Request, state.Result
	if err != nil {
		return state.Outcome, err
	}
	if state.HardStop {
		return completedActivityOutcome(PhaseVerify, r.result), errors.New(firstNonEmpty(r.result.StopReason, "verification-stopped"))
	}
	if state.MechanicalPass {
		r.verified = true
		return state.Outcome, nil
	}
	delivery, err := DeliveryActivity(DeliveryActivityInput{
		Request: r.request, Result: r.result, Attempt: state.Attempt, Diff: r.builder.Diff, DiffSHA256: r.builder.DiffSHA256,
		MechanicalFeedback: state.MechanicalFeedback, LastFingerprint: r.fingerprint,
	})
	r.request, r.result = delivery.Request, delivery.Result
	r.feedback, r.fingerprint = delivery.Feedback, delivery.NextFingerprint
	if err != nil {
		return state.Outcome, err
	}
	if delivery.HardStop {
		return state.Outcome, errors.New(firstNonEmpty(r.result.StopReason, "verification-repair-stopped"))
	}
	return state.Outcome, nil
}

func (r *ActivityRunner) RunPostcheck(ctx context.Context) (PhaseOutcome, error) {
	if !r.verified {
		return PhaseOutcome{Phase: PhasePostcheck}, errors.New("successful verification required before postcheck")
	}
	state, err := CheckerActivity(ctx, CheckerActivityInput{
		Request: r.request, Result: r.result, Attempt: r.verify.Attempt, Worker: r.builder.Worker,
		Diff: r.builder.Diff, AuthorityScope: r.precheck.AuthorityScope, Assertions: r.precheck.Assertions,
	})
	r.checker = state
	r.request, r.result = state.Request, state.Result
	if err != nil {
		return state.Outcome, err
	}
	if state.HardStop {
		return completedActivityOutcome(PhasePostcheck, r.result), errors.New(firstNonEmpty(r.result.StopReason, "checker-stopped"))
	}
	if state.Passed {
		r.postchecked = true
		return state.Outcome, nil
	}
	delivery, err := DeliveryActivity(DeliveryActivityInput{
		Request: r.request, Result: r.result, Attempt: state.Attempt, Diff: r.builder.Diff, DiffSHA256: r.builder.DiffSHA256,
		MechanicalPass: true, LastFingerprint: r.fingerprint,
	})
	r.request, r.result = delivery.Request, delivery.Result
	r.feedback, r.fingerprint = delivery.Feedback, delivery.NextFingerprint
	if err != nil {
		return state.Outcome, err
	}
	if delivery.HardStop {
		return state.Outcome, errors.New(firstNonEmpty(r.result.StopReason, "checker-repair-stopped"))
	}
	return state.Outcome, nil
}

func (r *ActivityRunner) PrepareDelivery(_ context.Context) (ExecutionResult, error) {
	if !r.postchecked {
		return r.result, errors.New("successful postcheck required before delivery")
	}
	delivery, err := DeliveryActivity(DeliveryActivityInput{
		Request: r.request, Result: r.result, Attempt: r.checker.Attempt, Diff: r.builder.Diff,
		DiffSHA256: r.builder.DiffSHA256, TechnicalPass: true, MechanicalPass: true,
	})
	r.request, r.result = delivery.Request, delivery.Result
	if err != nil {
		return r.result, err
	}
	if !delivery.Verified {
		return r.result, errors.New("delivery activity did not produce a verified candidate")
	}
	// The execution substrate seals a candidate and reports verification
	// facts. Only the AIP graph/finalizer may turn those facts into Run or
	// Delivery meaning.
	setNode(&r.result, "deliver", "passed", r.checker.Attempt.Attempt)
	r.result.State = "postcheck"
	r.result.StopReason = "verification-passed"
	r.result.Receipt = BuildVerificationReceipt(r.request, r.result)
	if r.request.ArtifactsDir != "" {
		if err := writeJSONArtifact(filepath.Join(r.request.ArtifactsDir, "verification-receipt.json"), r.result.Receipt); err != nil {
			return r.result, fmt.Errorf("persist verification receipt: %w", err)
		}
	}
	return r.result, nil
}

func (r *ActivityRunner) Result() ExecutionResult { return r.result }

func (r *ActivityRunner) SetDecisionContext(value string) { r.request.DecisionContext = value }

// PrepareRepairAttempt clears only attempt-local activity handoffs. The
// frozen precheck, failure evidence, attempt ledger, and cumulative candidate
// remain intact for the next GraphRunner-authorized Builder entry.
func (r *ActivityRunner) PrepareRepairAttempt() {
	r.result.NoSourceChanges = false
	r.builder = BuilderActivityState{}
	r.methodBuilder = MethodBuilderActivityState{}
	r.verify = VerifyActivityState{}
	r.checker = CheckerActivityState{}
	r.built, r.verified, r.postchecked, r.readOnlyRuntime = false, false, false, false
}

func (r *ActivityRunner) Close() {}

func (r *ActivityRunner) Stop(_ context.Context) ExecutionResult {
	r.result.Receipt = BuildVerificationReceipt(r.request, r.result)
	return r.result
}

func completedActivityOutcome(phase ExecutionPhase, result ExecutionResult) PhaseOutcome {
	outcome := PhaseOutcome{Phase: phase, StopReason: result.StopReason}
	if len(result.Attempts) == 0 {
		return outcome
	}
	last := result.Attempts[len(result.Attempts)-1]
	feedback := failureEvidence(result.StopReason, last.Commands, last.ScopeFindings)
	outcome.Attempt = last.Attempt
	outcome.Evidence = publishAttemptEvidence(last, feedback)
	return outcome
}
