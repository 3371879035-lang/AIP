package runtime

import (
	"errors"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

const ActivityRunnerSnapshotVersion = "aip.activity-runner/v1"

// ActivityRunnerSnapshot contains only the mechanical handoffs needed by a
// later activity. Private model transcripts and hidden overlay source never
// enter the graph journal.
type ActivityRunnerSnapshot struct {
	Version                      string                   `json:"version"`
	Result                       ExecutionResult          `json:"result"`
	AuthorityScope               contract.ScopeProposal   `json:"authority_scope"`
	Assertions                   contract.AssertionBundle `json:"assertions"`
	Baseline                     []CommandResult          `json:"baseline,omitempty"`
	FrozenTestHashes             map[string]string        `json:"frozen_test_hashes,omitempty"`
	TargetLifecycle              []graph.TargetLifecycle  `json:"target_lifecycle,omitempty"`
	AcceptanceFailureFingerprint string                   `json:"acceptance_failure_fingerprint,omitempty"`
	BuilderAttempt               AttemptResult            `json:"builder_attempt,omitempty"`
	BuilderWorkerSession         string                   `json:"builder_worker_session,omitempty"`
	BuilderWorkerCall            string                   `json:"builder_worker_call,omitempty"`
	BuilderDiffSHA256            string                   `json:"builder_diff_sha256,omitempty"`
	MethodBuilderActive          bool                     `json:"method_builder_active,omitempty"`
	MethodBuilderFinalized       bool                     `json:"method_builder_finalized,omitempty"`
	MethodBuilderAttempt         AttemptResult            `json:"method_builder_attempt,omitempty"`
	MethodBuilderWorkerSession   string                   `json:"method_builder_worker_session,omitempty"`
	MethodBuilderWorkerCall      string                   `json:"method_builder_worker_call,omitempty"`
	MethodBuilderPackages        []string                 `json:"method_builder_packages,omitempty"`
	MethodBuilderDiffSHA256      string                   `json:"method_builder_diff_sha256,omitempty"`
	VerifyAttempt                AttemptResult            `json:"verify_attempt,omitempty"`
	MechanicalPass               bool                     `json:"mechanical_pass,omitempty"`
	MechanicalFeedback           *FailureEvidence         `json:"mechanical_feedback,omitempty"`
	CheckerAttempt               AttemptResult            `json:"checker_attempt,omitempty"`
	CheckerPassed                bool                     `json:"checker_passed,omitempty"`
	CheckerFeedback              *FailureEvidence         `json:"checker_feedback,omitempty"`
	Prechecked                   bool                     `json:"prechecked"`
	Built                        bool                     `json:"built"`
	Verified                     bool                     `json:"verified"`
	Postchecked                  bool                     `json:"postchecked"`
	ReadOnlyRuntime              bool                     `json:"read_only_runtime,omitempty"`
	Feedback                     *FailureEvidence         `json:"feedback,omitempty"`
	Fingerprint                  string                   `json:"fingerprint,omitempty"`
}

func (r *ActivityRunner) Snapshot() ActivityRunnerSnapshot {
	if r == nil {
		return ActivityRunnerSnapshot{Version: ActivityRunnerSnapshotVersion}
	}
	return ActivityRunnerSnapshot{
		Version:        ActivityRunnerSnapshotVersion,
		Result:         sanitizeExecutionResultForSnapshot(r.result),
		AuthorityScope: r.precheck.AuthorityScope, Assertions: r.precheck.Assertions,
		Baseline:                     append([]CommandResult(nil), r.precheck.Baseline...),
		FrozenTestHashes:             cloneStringMap(r.precheck.FrozenTestHashes),
		TargetLifecycle:              append([]graph.TargetLifecycle(nil), r.precheck.TargetLifecycle...),
		AcceptanceFailureFingerprint: r.precheck.AcceptanceFailureFingerprint,
		BuilderAttempt:               sanitizeAttemptForSnapshot(r.builder.Attempt),
		BuilderWorkerSession:         r.builder.Worker.SessionID, BuilderWorkerCall: r.builder.Worker.CallID,
		BuilderDiffSHA256:   r.builder.DiffSHA256,
		MethodBuilderActive: r.methodBuilder.Active, MethodBuilderFinalized: r.methodBuilder.Finalized,
		MethodBuilderAttempt:       sanitizeAttemptForSnapshot(r.methodBuilder.Attempt),
		MethodBuilderWorkerSession: r.methodBuilder.LastWorker.SessionID,
		MethodBuilderWorkerCall:    r.methodBuilder.LastWorker.CallID,
		MethodBuilderPackages:      append([]string(nil), r.methodBuilder.CompletedPackages...),
		MethodBuilderDiffSHA256:    r.methodBuilder.DiffSHA256,
		VerifyAttempt:              sanitizeAttemptForSnapshot(r.verify.Attempt), MechanicalPass: r.verify.MechanicalPass,
		MechanicalFeedback: cloneFailureEvidence(r.verify.MechanicalFeedback),
		CheckerAttempt:     sanitizeAttemptForSnapshot(r.checker.Attempt), CheckerPassed: r.checker.Passed,
		CheckerFeedback: cloneFailureEvidence(r.checker.Feedback),
		Prechecked:      r.prechecked, Built: r.built, Verified: r.verified, Postchecked: r.postchecked, ReadOnlyRuntime: r.readOnlyRuntime,
		Feedback: cloneFailureEvidence(r.feedback), Fingerprint: strings.TrimSpace(r.fingerprint),
	}
}

// RestoreActivityRunner rebuilds the in-memory handoff state from a committed
// snapshot. candidatePatch must already have been path-checked and hash-checked
// by the native Host.
func RestoreActivityRunner(request ExecutionRequest, snapshot ActivityRunnerSnapshot, candidatePatch []byte) (*ActivityRunner, error) {
	if snapshot.Version != ActivityRunnerSnapshotVersion {
		return nil, errors.New("unsupported activity runner snapshot version")
	}
	if snapshot.Built && !snapshot.Prechecked {
		return nil, errors.New("activity snapshot has Builder state without precheck state")
	}
	if snapshot.Verified && !snapshot.Built {
		return nil, errors.New("activity snapshot has verification state without Builder state")
	}
	if snapshot.Postchecked && !snapshot.Verified {
		return nil, errors.New("activity snapshot has Checker state without verification state")
	}
	if snapshot.Built && !snapshot.ReadOnlyRuntime && len(candidatePatch) == 0 && !isHostObservedNoSourceCandidate(snapshot.Result, snapshot.BuilderAttempt) {
		return nil, errors.New("activity snapshot is missing the committed candidate patch")
	}
	if snapshot.ReadOnlyRuntime && !snapshot.Built {
		return nil, errors.New("activity snapshot has read-only runtime state without Builder state")
	}
	if snapshot.MethodBuilderActive && !snapshot.Prechecked {
		return nil, errors.New("activity snapshot has method Builder state without precheck state")
	}
	if snapshot.MethodBuilderActive && len(snapshot.MethodBuilderPackages) == 0 {
		return nil, errors.New("activity snapshot has an empty method Builder batch")
	}
	if snapshot.MethodBuilderActive && len(candidatePatch) == 0 {
		return nil, errors.New("activity snapshot is missing the method Builder candidate patch")
	}
	if snapshot.MethodBuilderFinalized != snapshot.Built && snapshot.MethodBuilderActive {
		return nil, errors.New("activity snapshot method Builder finalization disagrees with Builder state")
	}
	ensureExecutionAttemptState(&request)
	result := sanitizeExecutionResultForSnapshot(snapshot.Result)
	result.onNode = request.OnNode
	runner := &ActivityRunner{
		request: request, result: result,
		precheck: PrecheckActivityState{
			Request: request, Result: result, AuthorityScope: snapshot.AuthorityScope,
			Assertions: snapshot.Assertions, Baseline: append([]CommandResult(nil), snapshot.Baseline...),
			FrozenTestHashes:             cloneStringMap(snapshot.FrozenTestHashes),
			TargetLifecycle:              append([]graph.TargetLifecycle(nil), snapshot.TargetLifecycle...),
			AcceptanceFailureFingerprint: snapshot.AcceptanceFailureFingerprint,
		},
		builder: BuilderActivityState{
			Request: request, Result: result, Attempt: sanitizeAttemptForSnapshot(snapshot.BuilderAttempt),
			Worker: WorkerResult{SessionID: snapshot.BuilderWorkerSession, CallID: snapshot.BuilderWorkerCall},
			Diff:   append([]byte(nil), candidatePatch...), DiffSHA256: snapshot.BuilderDiffSHA256,
		},
		methodBuilder: MethodBuilderActivityState{
			Active: snapshot.MethodBuilderActive, Finalized: snapshot.MethodBuilderFinalized,
			Attempt:           sanitizeAttemptForSnapshot(snapshot.MethodBuilderAttempt),
			LastWorker:        WorkerResult{SessionID: snapshot.MethodBuilderWorkerSession, CallID: snapshot.MethodBuilderWorkerCall},
			CompletedPackages: append([]string(nil), snapshot.MethodBuilderPackages...),
			Diff:              append([]byte(nil), candidatePatch...), DiffSHA256: snapshot.MethodBuilderDiffSHA256,
		},
		verify: VerifyActivityState{
			Request: request, Result: result, Attempt: sanitizeAttemptForSnapshot(snapshot.VerifyAttempt),
			MechanicalPass: snapshot.MechanicalPass, MechanicalFeedback: cloneFailureEvidence(snapshot.MechanicalFeedback),
		},
		checker: CheckerActivityState{
			Request: request, Result: result, Attempt: sanitizeAttemptForSnapshot(snapshot.CheckerAttempt),
			Passed: snapshot.CheckerPassed, Feedback: cloneFailureEvidence(snapshot.CheckerFeedback),
		},
		prechecked: snapshot.Prechecked, built: snapshot.Built, verified: snapshot.Verified, readOnlyRuntime: snapshot.ReadOnlyRuntime,
		postchecked: snapshot.Postchecked, feedback: cloneFailureEvidence(snapshot.Feedback),
		fingerprint: strings.TrimSpace(snapshot.Fingerprint),
	}
	return runner, nil
}

func sanitizeExecutionResultForSnapshot(value ExecutionResult) ExecutionResult {
	value.onNode = nil
	value.Attempts = append([]AttemptResult(nil), value.Attempts...)
	for i := range value.Attempts {
		value.Attempts[i] = sanitizeAttemptForSnapshot(value.Attempts[i])
	}
	return value
}

func sanitizeAttemptForSnapshot(value AttemptResult) AttemptResult {
	value.WorkerTranscript = ""
	value.CheckerReview = sanitizeCheckReview(value.CheckerReview)
	if value.CandidateCheckpoint != nil {
		checkpoint := value.CandidateCheckpoint.Normalize()
		checkpoint.CumulativePatch = nil
		value.CandidateCheckpoint = &checkpoint
	}
	return value
}

func sanitizeCheckReview(value contract.CheckReview) contract.CheckReview {
	value.RawResponse = ""
	value.Transcript = ""
	return value
}

func cloneFailureEvidence(value *FailureEvidence) *FailureEvidence {
	if value == nil {
		return nil
	}
	clone := *value
	clone.Commands = append([]CommandResult(nil), value.Commands...)
	clone.Findings = append([]string(nil), value.Findings...)
	clone.Observations = append(clone.Observations[:0:0], value.Observations...)
	return &clone
}

func cloneStringMap(value map[string]string) map[string]string {
	if value == nil {
		return nil
	}
	clone := make(map[string]string, len(value))
	for key, item := range value {
		clone[key] = item
	}
	return clone
}
