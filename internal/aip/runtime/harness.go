package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/intent"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/reflection"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/sandbox"
	"reasonix/internal/secrets"
	"reasonix/internal/shellparse"
)

type CommandSpec struct {
	ID                 string        `json:"id"`
	Command            string        `json:"command"`
	ExecutableOverride string        `json:"executable_override,omitempty"`
	Timeout            time.Duration `json:"timeout"`
	EnforceSandbox     bool          `json:"enforce_sandbox"`
	// RuntimeEnvironment is an optional Host-owned container contract. When it
	// is present, Command must be empty and ContainerArgs is rendered to a
	// Docker argv by the Host; model-authored docker shell commands are refused.
	RuntimeEnvironment *graph.RuntimeEnvironmentContract `json:"runtime_environment,omitempty"`
	ContainerArgs      []string                          `json:"container_args,omitempty"`
}

type CommandResult struct {
	ID                 string                           `json:"id"`
	Command            string                           `json:"command"`
	Executable         string                           `json:"executable,omitempty"`
	ExitCode           int                              `json:"exit_code"`
	TimedOut           bool                             `json:"timed_out"`
	Stdout             string                           `json:"stdout"`
	Stderr             string                           `json:"stderr"`
	DurationMS         int64                            `json:"duration_ms"`
	RuntimeEnvironment *graph.RuntimeEnvironmentReceipt `json:"runtime_environment,omitempty"`
}

// PublicCommandResult is the command outcome that can leave the Harness
// boundary. Failed public commands retain independent bounded stdout and
// stderr projections because either stream can contain the actionable cause.
// Commands, executable paths, environment values, host paths, and hidden-test
// results remain Harness-private.
type PublicCommandResult struct {
	ID                 string                                  `json:"id"`
	ExitCode           int                                     `json:"exit_code"`
	TimedOut           bool                                    `json:"timed_out"`
	DurationMS         int64                                   `json:"duration_ms"`
	Stdout             string                                  `json:"stdout,omitempty"`
	Stderr             string                                  `json:"stderr,omitempty"`
	RuntimeEnvironment *graph.PublicRuntimeEnvironmentEvidence `json:"runtime_environment,omitempty"`
}

// PublicFailureEvidence is the redacted failure record allowed to leave the
// Harness boundary. The richer FailureEvidence remains Host-private because it
// can contain raw command output, executable paths, and runtime internals.
type PublicFailureEvidence struct {
	Fingerprint string                `json:"fingerprint"`
	StopReason  string                `json:"stop_reason"`
	Commands    []PublicCommandResult `json:"commands,omitempty"`
	Findings    []string              `json:"findings,omitempty"`
}

type WorkerRequest struct {
	Program  contract.Program
	TaskView WorkerTaskView
	// DecisionContext is an arbitration-produced, role-specific projection of
	// shared AIP memory. It is advisory and must never alter frozen authority.
	DecisionContext string
	Research        []reflection.ResearchRecord // attributed external research, advisory only
	WorkspaceRoot   string
	Attempt         int
	Feedback        *FailureEvidence
	Commands        []CommandSpec
}

type WorkerResult struct {
	Patch      []byte
	Text       string
	SessionID  string
	CallID     string
	CostUSD    float64
	Cost       contract.Money
	Transcript string
}

type Worker interface {
	Execute(context.Context, WorkerRequest) (WorkerResult, error)
}

type BudgetPort interface {
	Status() contract.BudgetStatus
}

type CheckPort interface {
	Review(context.Context, checker.Input) (contract.CheckReview, error)
}

type VerifierInput struct {
	Intent                  contract.IntentDraft
	Program                 contract.Program // Deprecated: pre-v1 compatibility only.
	Scope                   contract.ScopeProposal
	Baseline                []CommandResult
	Commands                []CommandSpec
	AllowedTestPaths        []string
	Greenfield              bool
	ObservationCapabilities []ObservationCapability
	ObservationReferences   []ObservationReference
}

// ObservationCapability is the only runtime observation authority exposed to
// the Verifier. Executables, arguments, URLs, and environment values remain
// Harness-owned and never enter model output.
type ObservationCapability struct {
	Target         contract.ObservationTarget `json:"target"`
	StartCommandID string                     `json:"start_command_id"`
	Required       bool                       `json:"required"`
}

// ObservationReference is Harness-captured, read-only UI evidence that lets
// the Verifier ground selectors in the current accessible surface.
type ObservationReference struct {
	Target         contract.ObservationTarget `json:"target"`
	StartCommandID string                     `json:"start_command_id"`
	Snapshot       string                     `json:"snapshot"`
	SnapshotSHA256 string                     `json:"snapshot_sha256"`
}

type VerifierResult struct {
	Plan            contract.AcceptancePlan `json:"plan"`
	SessionID       string                  `json:"session_id"`
	Transcript      string                  `json:"transcript,omitempty"`
	PublicPatch     []byte                  `json:"-"`
	PublicTestPaths []string                `json:"public_test_paths"`
}

type VerifierPort interface {
	Prepare(context.Context, VerifierInput) (VerifierResult, error)
}

type CriticInput struct {
	Intent            contract.IntentDraft
	Program           contract.Program // Deprecated: pre-v1 compatibility only.
	Scope             contract.ScopeProposal
	Acceptance        contract.AcceptanceBundle
	AcceptancePlan    contract.AcceptancePlan
	AllowedTestPaths  []string
	PublicTestPatch   []byte
	PublicTestSources []CriticTestSource
}

// CriticTestSource is the Host-captured state of an approved public test file
// after the frozen public acceptance patch has been applied. It lets the
// Critic design a complete hidden test while the Host owns diff syntax.
type CriticTestSource struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	SHA256    string `json:"sha256"`
	Truncated bool   `json:"truncated"`
}

type CriticResult struct {
	OverlayHash      string                     `json:"overlay_hash"`
	Cases            []contract.BehaviorCase    `json:"cases"`
	InteractionCases []contract.InteractionCase `json:"interaction_cases,omitempty"`
	HiddenPatch      []byte                     `json:"-"`
	HiddenPaths      []string                   `json:"hidden_paths"`
	SessionID        string                     `json:"session_id"`
	Transcript       string                     `json:"transcript,omitempty"`
	Findings         []string                   `json:"findings,omitempty"` // v0.9 compatibility
	Reproducible     bool                       `json:"reproducible"`       // Harness-owned after execution.
}

type CriticPort interface {
	Review(context.Context, CriticInput) (CriticResult, error)
}

type CriticPatchRepairPort interface {
	RepairPatch(context.Context, CriticInput, CriticResult, string) (CriticResult, error)
}

type FailureEvidence struct {
	Fingerprint  string                `json:"fingerprint"`
	StopReason   string                `json:"stop_reason"`
	Commands     []CommandResult       `json:"commands"`
	Findings     []string              `json:"findings"`
	Observations []observation.Receipt `json:"observations,omitempty"`
}

type FrozenHiddenOverlay struct {
	SHA256                    string                     `json:"sha256"`
	Cases                     []contract.BehaviorCase    `json:"cases"`
	InteractionCases          []contract.InteractionCase `json:"interaction_cases,omitempty"`
	ObservationBaselineSHA256 string                     `json:"observation_baseline_sha256,omitempty"`
	Patch                     []byte                     `json:"-"`
	Paths                     []string                   `json:"paths"`
	SessionID                 string                     `json:"session_id,omitempty"`
}

// HiddenVerificationStatus distinguishes an unavailable hidden check from one
// that genuinely ran. A missing overlay is not evidence that a hidden check
// passed.
type HiddenVerificationStatus string

const (
	HiddenVerificationNotApplicable HiddenVerificationStatus = "not_applicable"
	HiddenVerificationNotRun        HiddenVerificationStatus = "not_run"
	HiddenVerificationPassed        HiddenVerificationStatus = "passed"
	HiddenVerificationFailed        HiddenVerificationStatus = "failed"
)

func requiresHiddenVerification(overlay FrozenHiddenOverlay) bool {
	return len(overlay.Patch) > 0 || len(overlay.InteractionCases) > 0
}

type AttemptResult struct {
	Attempt             int                        `json:"attempt"`
	WorkerSession       string                     `json:"worker_session"`
	WorkerCall          string                     `json:"worker_call"`
	PatchSHA256         string                     `json:"patch_sha256"`
	ChangedPaths        []string                   `json:"changed_paths"`
	AcceptancePaths     []string                   `json:"acceptance_paths,omitempty"`
	DeliveryPaths       []string                   `json:"delivery_paths,omitempty"`
	ScopeValid          bool                       `json:"scope_valid"`
	ScopeFindings       []string                   `json:"scope_findings"`
	RuntimeArtifacts    []string                   `json:"runtime_artifacts_removed,omitempty"`
	Commands            []CommandResult            `json:"commands"`
	HiddenCommands      []CommandResult            `json:"hidden_commands,omitempty"`
	HiddenObservations  []observation.Receipt      `json:"hidden_observations,omitempty"`
	HiddenVerification  HiddenVerificationStatus   `json:"hidden_verification"`
	HiddenPassed        bool                       `json:"hidden_passed,omitempty"`
	Observations        []observation.Receipt      `json:"observations,omitempty"`
	Checker             contract.CheckResult       `json:"checker"`
	CheckerReview       contract.CheckReview       `json:"checker_review"`
	TechnicalPass       bool                       `json:"technical_pass"`
	CostUSD             float64                    `json:"cost_usd"`
	Cost                contract.Money             `json:"cost"`
	WorkerTranscript    string                     `json:"worker_transcript,omitempty"`
	PatchArtifact       string                     `json:"patch_artifact,omitempty"`
	CommandArtifact     string                     `json:"command_artifact,omitempty"`
	CheckerArtifact     string                     `json:"checker_artifact,omitempty"`
	CandidateCheckpoint *graph.CandidateCheckpoint `json:"candidate_checkpoint,omitempty"`
	TargetLifecycle     []graph.TargetLifecycle    `json:"target_lifecycle,omitempty"`
}

// AttemptEvidencePublication is the safe, structured evidence which L2/L1
// may inspect between attempts. It intentionally excludes hidden overlays,
// Builder transcripts, raw command invocations, and unbounded command output.
type AttemptEvidencePublication struct {
	Attempt             int                                      `json:"attempt"`
	WorkerSessionID     string                                   `json:"worker_session_id,omitempty"`
	PatchSHA256         string                                   `json:"patch_sha256,omitempty"`
	CanonicalDiff       string                                   `json:"canonical_diff,omitempty"`
	DiffTruncated       bool                                     `json:"diff_truncated,omitempty"`
	ChangedPaths        []string                                 `json:"changed_paths,omitempty"`
	WorkerChangedPaths  []string                                 `json:"worker_changed_paths,omitempty"`
	AcceptancePaths     []string                                 `json:"acceptance_paths,omitempty"`
	ScopeValid          bool                                     `json:"scope_valid"`
	ScopeFindings       []string                                 `json:"scope_findings,omitempty"`
	Commands            []PublicCommandResult                    `json:"commands,omitempty"`
	Observations        []PublicObservationResult                `json:"observations,omitempty"`
	CheckerVerdict      string                                   `json:"checker_verdict,omitempty"`
	TechnicalPass       bool                                     `json:"technical_pass"`
	FailureFingerprint  string                                   `json:"failure_fingerprint,omitempty"`
	StopReason          string                                   `json:"stop_reason,omitempty"`
	CandidateCheckpoint *graph.PublicCandidateCheckpointEvidence `json:"candidate_checkpoint,omitempty"`
	TargetLifecycle     []graph.TargetLifecycle                  `json:"target_lifecycle,omitempty"`
}

// PublicObservationResult proves that the Harness exercised an approved
// runtime surface without exposing case steps, selectors, assertion values,
// hidden counterexamples, or collected runtime output.
type PublicObservationResult struct {
	PlanID          string                     `json:"plan_id"`
	Target          semantic.InteractionTarget `json:"target"`
	Observer        string                     `json:"observer,omitempty"`
	ObserverVersion string                     `json:"observer_version,omitempty"`
	Status          observation.Status         `json:"status"`
	Passed          bool                       `json:"passed"`
	ManualReview    bool                       `json:"manual_review"`
	CaseCount       int                        `json:"case_count"`
	PassedCaseCount int                        `json:"passed_case_count"`
	StopReason      string                     `json:"stop_reason,omitempty"`
}

func publishAttemptEvidence(attempt AttemptResult, feedback *FailureEvidence, diffs ...[]byte) *AttemptEvidencePublication {
	deliveryPaths := contract.NormalizeStrings(attempt.DeliveryPaths)
	if len(deliveryPaths) == 0 {
		deliveryPaths = contract.NormalizeStrings(append(append([]string(nil), attempt.ChangedPaths...), attempt.AcceptancePaths...))
	}
	publication := &AttemptEvidencePublication{
		Attempt:            attempt.Attempt,
		WorkerSessionID:    attempt.WorkerSession,
		PatchSHA256:        attempt.PatchSHA256,
		ChangedPaths:       deliveryPaths,
		WorkerChangedPaths: contract.NormalizeStrings(attempt.ChangedPaths),
		AcceptancePaths:    contract.NormalizeStrings(attempt.AcceptancePaths),
		ScopeValid:         attempt.ScopeValid,
		ScopeFindings:      append([]string(nil), attempt.ScopeFindings...),
		TechnicalPass:      attempt.TechnicalPass,
		TargetLifecycle:    append([]graph.TargetLifecycle(nil), attempt.TargetLifecycle...),
	}
	if checkpoint := attempt.CandidateCheckpoint; checkpoint != nil {
		publication.CandidateCheckpoint = &graph.PublicCandidateCheckpointEvidence{
			Attempt: checkpoint.Attempt, BaselineSnapshotHash: checkpoint.BaselineSnapshotHash,
			CumulativePatchSHA256: checkpoint.CumulativePatchSHA256,
			ChangedPaths:          append([]string(nil), checkpoint.ChangedPaths...),
			TargetLifecycle:       append([]graph.TargetLifecycle(nil), checkpoint.TargetLifecycle...),
			VerificationStatus:    checkpoint.VerificationStatus,
		}
	}
	if len(diffs) > 0 {
		publication.CanonicalDiff, publication.DiffTruncated = publicCanonicalDiff(diffs[0])
	}
	publication.Commands = publicCommandResults(attempt.Commands)
	for _, receipt := range attempt.Observations {
		passedCases := 0
		for _, observedCase := range receipt.Cases {
			if observedCase.Passed {
				passedCases++
			}
		}
		publication.Observations = append(publication.Observations, PublicObservationResult{
			PlanID: receipt.PlanID, Target: receipt.Target, Observer: receipt.Observer, ObserverVersion: receipt.ObserverVersion,
			Status: receipt.Status, Passed: receipt.Passed, ManualReview: receipt.ManualReview,
			CaseCount: len(receipt.Cases), PassedCaseCount: passedCases, StopReason: receipt.StopReason,
		})
	}
	if attempt.CheckerReview.Result.Verdict != "" {
		publication.CheckerVerdict = attempt.CheckerReview.Result.Verdict
	} else {
		publication.CheckerVerdict = attempt.Checker.Verdict
	}
	if feedback != nil {
		publication.FailureFingerprint = feedback.Fingerprint
		publication.StopReason = feedback.StopReason
		publication.ScopeFindings = append(publication.ScopeFindings, feedback.Findings...)
	}
	publication.ScopeFindings = contract.NormalizeStrings(publication.ScopeFindings)
	return publication
}

const publicCanonicalDiffLimit = 64 * 1024

func publicCanonicalDiff(diff []byte) (string, bool) {
	if len(diff) <= publicCanonicalDiffLimit {
		return string(diff), false
	}
	return strings.ToValidUTF8(string(diff[:publicCanonicalDiffLimit]), ""), true
}

func publicCommandResults(commands []CommandResult) []PublicCommandResult {
	public := make([]PublicCommandResult, 0, len(commands))
	for _, command := range commands {
		public = append(public, PublicCommandResult{
			ID: command.ID, ExitCode: command.ExitCode, TimedOut: command.TimedOut, DurationMS: command.DurationMS,
			Stdout: publicCommandOutput(command, command.Stdout), Stderr: publicCommandOutput(command, command.Stderr),
			RuntimeEnvironment: graph.PublicRuntimeEnvironmentProjection(command.RuntimeEnvironment),
		})
	}
	return public
}

func publicFailureEvidence(feedback *FailureEvidence) *PublicFailureEvidence {
	if feedback == nil {
		return nil
	}
	findings := make([]string, 0, len(feedback.Findings))
	for _, finding := range feedback.Findings {
		if finding = strings.TrimSpace(redactPublicCommandOutput(finding)); finding != "" {
			findings = append(findings, finding)
		}
	}
	return &PublicFailureEvidence{
		Fingerprint: feedback.Fingerprint,
		StopReason:  feedback.StopReason,
		Commands:    publicCommandResults(feedback.Commands),
		Findings:    contract.NormalizeStrings(findings),
	}
}

const publicCommandOutputLimit = 2048

var (
	// Any absolute workstation path is Host-private. Public output can retain
	// container paths such as /workspace, but never a Windows drive path.
	publicWindowsHostPath = regexp.MustCompile(`(?i)\b[a-z]:[\\/][^\r\n\s]*`)
	publicUnixUserPath    = regexp.MustCompile(`/(?:home|users)/[^/\s]+(?:/[^/\s]+)*`)
)

func publicCommandOutput(command CommandResult, output string) string {
	if command.ExitCode == 0 && !command.TimedOut {
		return ""
	}
	raw := redactPublicCommandOutput(strings.TrimSpace(output))
	if len(raw) <= publicCommandOutputLimit {
		return raw
	}
	const marker = "\n...[output truncated]...\n"
	keep := (publicCommandOutputLimit - len(marker)) / 2
	return raw[:keep] + marker + raw[len(raw)-keep:]
}

func redactPublicCommandOutput(value string) string {
	value = secrets.RedactCredentials(value)
	value = publicWindowsHostPath.ReplaceAllString(value, "<redacted-host-path>")
	return publicUnixUserPath.ReplaceAllString(value, "<redacted-host-path>")
}

type NodeResult struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Status    string   `json:"status"`
	Attempt   int      `json:"attempt"`
	Artifacts []string `json:"artifacts"`
}

type ExecutionRequest struct {
	Brief             contract.IdeaBrief
	Intent            contract.IntentDraft
	Acceptance        contract.AcceptanceBundle
	AcceptancePlan    *contract.AcceptancePlan
	FrozenPublicPatch []byte
	FrozenBaseline    []CommandResult
	FrozenTestPaths   []string
	Program           contract.Program
	TaskView          WorkerTaskView
	DecisionContext   string // role-specific, arbitration-produced advisory context
	// DecisionContextProvider and FeedbackProvider are graph-owned gates used
	// between attempts. They let L1 publish an audited decision for the next
	// L3 attempt without giving the worker any L1/L2 private transcript.
	DecisionContextProvider func() string
	FeedbackProvider        func(*FailureEvidence) *FailureEvidence
	Research                []reflection.ResearchRecord // advisory, attributed external research only
	Scope                   contract.ScopeProposal      // Delivery scope, including runtime-owned public tests.
	AcceptanceScope         contract.ScopeProposal      // User-approved scope before Verifier-owned tests become read-only to L3.
	AuthorityScope          contract.ScopeProposal      // Canonical worker authority before verifier-owned tests.
	Workspace               Workspace
	Commands                []CommandSpec
	Worker                  Worker
	Checker                 CheckPort
	Verifier                VerifierPort
	VerifierTestPaths       []string
	Critic                  CriticPort
	HiddenOverlay           FrozenHiddenOverlay
	Complexity              contract.ComplexityLevel
	CheckerSessionID        string
	BudgetUSD               float64
	Budget                  BudgetPort
	ArtifactsDir            string
	OnNode                  func(NodeResult)
	ObservationStarts       map[string]observation.StartSpec
	Observers               map[semantic.InteractionTarget]observation.RuntimeObserver
	ObserveLive             bool
	RequireManualDelivery   bool
	OutcomeReviewRequired   bool // A3/A4 require one L2/L1 review after Harness.
	// AcceptanceCriticDeferred is a Host-issued proof that a reversible A3
	// task's pre-work Critic reached a bounded timeout. It is valid only when
	// the graph still requires the post-Harness L2/L1 outcome review.
	AcceptanceCriticDeferred bool
	// CandidateStore and AttemptLedger are Host-owned and survive a graph
	// session replacement. Models only receive their bounded feedback, never
	// direct authority to clear either record.
	CandidateStore *graph.CandidateCheckpointStore `json:"-"`
	AttemptLedger  *graph.BuilderAttemptLedger     `json:"-"`
	// AttemptReservationProvider is supplied by GraphRunner's Builder node.
	// Runtime activities may consume a reservation, but may not create one
	// when the graph-controlled path is active.
	AttemptReservationProvider func(string) (graph.BuilderAttemptReservation, bool) `json:"-"`
	phaseGate                  *executionPhaseGate
}

type ExecutionResult struct {
	State                contract.State                     `json:"state"`
	StopReason           string                             `json:"stop_reason"`
	Precheck             contract.CheckResult               `json:"precheck"`
	PrecheckReview       contract.CheckReview               `json:"precheck_review"`
	Attempts             []AttemptResult                    `json:"attempts"`
	FinalDiff            []byte                             `json:"-"`
	FinalSHA256          string                             `json:"final_patch_sha256"`
	SpentUSD             float64                            `json:"spent_usd"`
	Spent                contract.Money                     `json:"spent"`
	NodeResults          []NodeResult                       `json:"node_results"`
	CurrentNode          string                             `json:"current_node"`
	NodeStopReason       string                             `json:"node_stop_reason"`
	BaselineObservations []observation.Receipt              `json:"baseline_observations,omitempty"`
	Receipt              VerificationReceipt                `json:"verification_receipt"`
	CandidateCheckpoints []graph.CandidateCheckpoint        `json:"candidate_checkpoints,omitempty"`
	BuilderAttemptLedger graph.BuilderAttemptLedgerSnapshot `json:"builder_attempt_ledger"`
	TargetLifecycle      []graph.TargetLifecycle            `json:"target_lifecycle,omitempty"`
	onNode               func(NodeResult)
}

func Execute(ctx context.Context, request ExecutionRequest) (result ExecutionResult, err error) {
	defer func() {
		result.Receipt = BuildVerificationReceipt(request, result)
		if request.ArtifactsDir != "" {
			if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "verification-receipt.json"), result.Receipt); writeErr != nil && err == nil {
				err = fmt.Errorf("persist verification receipt: %w", writeErr)
			}
		}
	}()
	if request.Worker == nil {
		return ExecutionResult{}, errors.New("worker is required")
	}
	if err := ValidateProgram(request.Program); err != nil {
		return ExecutionResult{}, err
	}
	if err := validateTaskView(request.TaskView, request.Program); err != nil {
		return ExecutionResult{}, err
	}
	if err := validateFrozenHiddenOverlay(request.HiddenOverlay); err != nil {
		return ExecutionResult{}, err
	}
	if err := validateHiddenInteractionContract(request); err != nil {
		return ExecutionResult{}, err
	}
	if request.AcceptancePlan != nil {
		if err := intent.ValidateAcceptancePlan(request.Program.Requirements, *request.AcceptancePlan); err != nil {
			return ExecutionResult{}, fmt.Errorf("acceptance plan invalid: %w", err)
		}
	}
	authorityScope := request.AuthorityScope
	if strings.TrimSpace(authorityScope.ID) == "" {
		authorityScope = request.Scope
	}
	if err := ValidateExecutionCommands(request.Program, authorityScope, request.Commands, request.ObservationStarts); err != nil {
		return ExecutionResult{}, err
	}
	if err := validateObservationContract(request, authorityScope); err != nil {
		return ExecutionResult{}, err
	}
	if request.BudgetUSD <= 0 {
		request.BudgetUSD = 0.10
	}
	ensureExecutionAttemptState(&request)
	assertions, err := freezeCheckerAssertions(request, authorityScope)
	if err != nil {
		return ExecutionResult{}, err
	}
	result = ExecutionResult{State: contract.StatePrecheck, NodeResults: newNodeResults(), BuilderAttemptLedger: request.AttemptLedger.Snapshot()}
	result.onNode = func(node NodeResult) {
		if request.OnNode != nil {
			request.OnNode(node)
		}
	}
	setNode(&result, "inspect", "running", 0)
	if err := request.Workspace.Reset(); err != nil {
		return ExecutionResult{}, fmt.Errorf("restore frozen baseline: %w", err)
	}
	targetLifecycle, err := buildTargetLifecycle(request.Workspace.Root, request.Scope)
	if err != nil {
		return ExecutionResult{}, fmt.Errorf("build target lifecycle: %w", err)
	}
	if len(bytes.TrimSpace(request.FrozenPublicPatch)) > 0 {
		if err := request.Workspace.ApplyPatch(request.FrozenPublicPatch); err != nil {
			return ExecutionResult{}, fmt.Errorf("apply frozen acceptance: %w", err)
		}
	}
	frozenTestHashes, err := hashFrozenFiles(request.Workspace.Root, request.FrozenTestPaths)
	if err != nil {
		return ExecutionResult{}, fmt.Errorf("freeze acceptance files: %w", err)
	}
	result.TargetLifecycle = targetLifecycle
	if request.ArtifactsDir != "" {
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "target-lifecycle-baseline.json"), targetLifecycle); err != nil {
			return ExecutionResult{}, err
		}
	}
	baseline, err := RunCommands(ctx, request.Workspace.Root, request.Commands)
	if err != nil {
		return ExecutionResult{}, err
	}
	if request.ArtifactsDir != "" {
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "precheck-commands.json"), baseline); err != nil {
			return ExecutionResult{}, err
		}
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "assertion-bundle.json"), assertions); err != nil {
			return ExecutionResult{}, err
		}
		setNodeArtifact(&result, "inspect", "precheck-commands.json")
		setNodeArtifact(&result, "inspect", "assertion-bundle.json")
	}
	if stop := commandInfrastructureStop(baseline); stop != "" {
		setNode(&result, "inspect", "blocked", 0)
		result.State, result.StopReason = contract.StateNeedsHumanReview, stop
		return result, nil
	}
	if request.Verifier != nil {
		verified, verifyErr := request.Verifier.Prepare(ctx, VerifierInput{Intent: request.Intent, Program: request.Program, Scope: request.Scope, Baseline: baseline, Commands: request.Commands})
		if verifyErr != nil {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-error"
			return result, nil
		}
		if err := intent.ValidateAcceptancePlan(request.Program.Requirements, verified.Plan); err != nil {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "acceptance-not-frozen"
			return result, nil
		}
		request.AcceptancePlan = &verified.Plan
		if len(verified.PublicPatch) > 0 {
			paths, pathErr := patchPaths(verified.PublicPatch)
			if pathErr != nil || len(paths) == 0 || len(request.VerifierTestPaths) == 0 || !allPathsWithin(paths, request.VerifierTestPaths) {
				setNode(&result, "decide", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-test-scope-invalid"
				return result, nil
			}
			if err := request.Workspace.ApplyPatch(verified.PublicPatch); err != nil {
				setNode(&result, "decide", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-test-patch-invalid"
				return result, nil
			}
			request.Scope.WritePaths = contract.NormalizeStrings(append(request.Scope.WritePaths, request.VerifierTestPaths...))
			frozenBaseline, err := RunCommands(ctx, request.Workspace.Root, request.Commands)
			if err != nil || !anyCommandFailed(frozenBaseline) {
				setNode(&result, "decide", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-test-did-not-fail"
				return result, nil
			}
			request.FrozenPublicPatch = append([]byte(nil), verified.PublicPatch...)
			request.FrozenTestPaths = append([]string(nil), paths...)
			frozenTestHashes, err = hashFrozenFiles(request.Workspace.Root, request.FrozenTestPaths)
			if err != nil {
				return result, err
			}
			baseline = frozenBaseline
			if request.ArtifactsDir != "" {
				if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "frozen-test-baseline.json"), frozenBaseline); err != nil {
					return result, err
				}
			}
		}
		if request.ArtifactsDir != "" {
			if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "verifier-plan.json"), verified.Plan); err != nil {
				return result, err
			}
			setNodeArtifact(&result, "decide", "verifier-plan.json")
		}
	}
	acceptanceFailureFingerprint := ""
	if request.AcceptancePlan != nil {
		if request.AcceptancePlan.Mode == contract.VerificationExistingFailure && len(request.FrozenBaseline) == 0 && request.Verifier != nil {
			request.FrozenBaseline = append([]CommandResult(nil), baseline...)
		}
		acceptanceFailureFingerprint, err = validateFrozenAcceptanceBaseline(
			*request.AcceptancePlan,
			request.FrozenBaseline,
			baseline,
			len(bytes.TrimSpace(request.FrozenPublicPatch)) > 0,
		)
		if err != nil {
			setNode(&result, "inspect", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "acceptance-baseline-drift"
			return result, nil
		}
	}
	if (request.Complexity == contract.ComplexityStandard || request.Complexity == contract.ComplexityComplex) && request.Verifier == nil && request.AcceptancePlan == nil {
		setNode(&result, "decide", "blocked", 0)
		result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-required"
		return result, nil
	}
	if request.Complexity == contract.ComplexityComplex {
		if request.Critic == nil && request.HiddenOverlay.SessionID == "" {
			if !request.AcceptanceCriticDeferred || !request.OutcomeReviewRequired {
				setNode(&result, "decide", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "critic-required"
				return result, nil
			}
		}
		if request.Critic != nil {
			criticResult, criticErr := request.Critic.Review(ctx, CriticInput{Intent: request.Intent, Program: request.Program, Scope: authorityScope, Acceptance: request.Acceptance})
			if criticErr != nil || !criticResult.Reproducible {
				setNode(&result, "decide", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "critic-not-reproducible"
				return result, nil
			}
		}
	}
	if len(request.TaskView.ObservationPlans) > 0 {
		if preflightErr := preflightRuntimeObservers(ctx, request); preflightErr != nil {
			setNode(&result, "observe", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, preflightErr.Error()
			return result, nil
		}
		baselineObservations, baselinePass, manualReview, observationStop, observationErr := runRuntimeObservations(ctx, request, 0)
		if observationErr != nil {
			return result, observationErr
		}
		result.BaselineObservations = baselineObservations
		if request.ArtifactsDir != "" {
			if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "baseline-observations.json"), baselineObservations); writeErr != nil {
				return result, fmt.Errorf("persist baseline observations: %w", writeErr)
			}
			setNodeArtifact(&result, "observe", "baseline-observations.json")
		}
		if manualReview || observationStop != "" {
			setNode(&result, "observe", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, firstNonEmpty(observationStop, "manual-observation-required")
			return result, nil
		}
		baselineHash, hashErr := observationOutcomeSHA256(baselineObservations)
		if hashErr != nil || baselineHash != request.AcceptancePlan.ObservationBaselineSHA256 {
			setNode(&result, "observe", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "observation-baseline-drift"
			return result, nil
		}
		switch request.AcceptancePlan.Mode {
		case contract.VerificationGeneratedFailure, contract.VerificationExistingFailure:
			if baselinePass {
				setNode(&result, "observe", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "verifier-observation-did-not-fail"
				return result, nil
			}
		case contract.VerificationRegressionOnly:
			if !baselinePass {
				setNode(&result, "observe", "blocked", 0)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "regression-observation-baseline-failed"
				return result, nil
			}
		}
	}
	setNode(&result, "inspect", "passed", 0)
	setNode(&result, "decide", "running", 0)
	// Canonical v1 separates the checking system into a pre-implementation
	// Verifier and a post-implementation Checker. The legacy Program-only path
	// retains its historical Checker precheck for read-only compatibility.
	if request.Checker != nil && strings.TrimSpace(request.TaskView.Version) == "" {
		precheckInput := checker.Input{
			CheckerSessionID: request.CheckerSessionID,
			CallID:           "precheck-1",
			Phase:            "precheck",
			Brief:            request.Brief,
			Intent:           request.Intent,
			Acceptance:       request.Acceptance,
			Program:          request.Program,
			Scope:            authorityScope,
			Assertions:       assertions,
			BaselineOutput:   formatCommandEvidence(baseline),
		}
		if err := checker.ValidateInput(precheckInput, ""); err != nil {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "checker-precheck-boundary-invalid"
			return result, nil
		}
		precheckReview, checkErr := request.Checker.Review(ctx, precheckInput)
		if checkErr != nil {
			result.PrecheckReview = precheckReview
			if request.ArtifactsDir != "" && hasCheckReviewEvidence(precheckReview) {
				if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "precheck-checker-error.json"), precheckReview); writeErr != nil {
					return result, fmt.Errorf("persist precheck checker evidence: %w", writeErr)
				}
			}
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, budgetOr("checker-precheck-error", request.Budget)
			return result, nil
		}
		if err := validateCheckReview(precheckInput, precheckReview, ""); err != nil {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "checker-response-boundary-invalid"
			return result, nil
		}
		result.PrecheckReview = precheckReview
		result.Precheck = precheckReview.Result
		if request.ArtifactsDir != "" {
			if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "precheck-checker.json"), precheckReview); err != nil {
				return result, err
			}
			setNodeArtifact(&result, "decide", "precheck-checker.json")
		}
		if precheckReview.Result.Verdict != "pass" {
			setNode(&result, "decide", "blocked", 0)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "checker-precheck-"+precheckReview.Result.Verdict
			return result, nil
		}
	}
	setNode(&result, "decide", "passed", 0)
	result.State = contract.StateExecuting
	if err := pauseExecutionPhase(ctx, request.phaseGate, PhaseOutcome{Phase: PhasePrecheck, Passed: true}); err != nil {
		return result, err
	}
	var feedback *FailureEvidence
	lastFingerprint := ""
	for {
		reservation, allowed := graph.BuilderAttemptReservation{}, false
		if request.AttemptReservationProvider != nil {
			reservation, allowed = request.AttemptReservationProvider("builder")
		} else {
			// Compatibility for direct runtime callers during the migration. The
			// native AIP path always receives a GraphRunner-owned reservation.
			reservation, allowed = request.AttemptLedger.Reserve("legacy-runtime-builder")
		}
		if !allowed {
			result.State, result.StopReason = contract.StateNeedsHumanReview, "repair-limit"
			result.NodeStopReason = result.StopReason
			result.BuilderAttemptLedger = request.AttemptLedger.Snapshot()
			return result, nil
		}
		attempt := reservation.Attempt
		result.BuilderAttemptLedger = request.AttemptLedger.Snapshot()
		if err := restoreWorkspaceForAttempt(request.Workspace, request.FrozenPublicPatch, request.CandidateStore); err != nil {
			return result, err
		}
		setNode(&result, "synthesize", "running", attempt)
		decisionContext := request.DecisionContext
		if request.DecisionContextProvider != nil {
			decisionContext = request.DecisionContextProvider()
		}
		workerFeedback := feedback
		if request.FeedbackProvider != nil {
			workerFeedback = request.FeedbackProvider(feedback)
		}
		workerResult, workerErr := request.Worker.Execute(ctx, WorkerRequest{
			Program: request.Program, TaskView: request.TaskView, DecisionContext: decisionContext, Research: request.Research, WorkspaceRoot: request.Workspace.Root, Attempt: attempt, Feedback: workerFeedback, Commands: request.Commands,
		})
		result.SpentUSD += workerResult.CostUSD
		attemptResult := AttemptResult{Attempt: attempt, WorkerSession: workerResult.SessionID, WorkerCall: workerResult.CallID, CostUSD: workerResult.CostUSD, Cost: workerResult.Cost}
		updateBudgetEvidence(&result, request.Budget)
		if request.ArtifactsDir != "" && workerResult.Transcript != "" {
			name := fmt.Sprintf("attempt-%d-worker.jsonl", attempt)
			if err := WriteArtifact(filepath.Join(request.ArtifactsDir, name), []byte(workerResult.Transcript)); err != nil {
				return result, err
			}
			attemptResult.WorkerTranscript = name
			setNodeArtifact(&result, "synthesize", name)
		}
		if workerErr != nil {
			setNode(&result, "synthesize", "failed", attempt)
			attemptResult.ScopeFindings = []string{"worker_error:" + workerErr.Error()}
			result.Attempts = append(result.Attempts, attemptResult)
			result.State = contract.StateNeedsHumanReview
			result.StopReason = budgetOr("worker-error", request.Budget)
			return result, nil
		}
		removedArtifacts, err := request.Workspace.RemoveKnownRuntimeArtifacts()
		if err != nil {
			return result, fmt.Errorf("remove worker runtime artifacts: %w", err)
		}
		attemptResult.RuntimeArtifacts = removedArtifacts
		if err := pauseExecutionPhase(ctx, request.phaseGate, PhaseOutcome{Phase: PhaseBuilder, Attempt: attempt, Passed: true}); err != nil {
			return result, err
		}
		if err := validateFrozenFiles(request.Workspace.Root, frozenTestHashes); err != nil {
			setNode(&result, "patch", "failed", attempt)
			attemptResult.ScopeFindings = []string{err.Error()}
			result.Attempts = append(result.Attempts, attemptResult)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "frozen-test-modified"
			return result, nil
		}
		setNode(&result, "synthesize", "passed", attempt)
		setNode(&result, "patch", "running", attempt)
		if len(workerResult.Patch) > 0 {
			if err := request.Workspace.ApplyPatch(workerResult.Patch); err != nil {
				setNode(&result, "patch", "failed", attempt)
				attemptResult.ScopeFindings = []string{"invalid_patch:" + err.Error()}
				result.Attempts = append(result.Attempts, attemptResult)
				feedback = failureEvidence("invalid-patch", nil, attemptResult.ScopeFindings)
				if repeated(lastFingerprint, feedback.Fingerprint) {
					result.State, result.StopReason = contract.StateNeedsHumanReview, "repeated-failure"
					return result, nil
				}
				lastFingerprint = feedback.Fingerprint
				if err := pauseExecutionPhase(ctx, request.phaseGate, PhaseOutcome{Phase: PhaseVerify, Attempt: attempt, NeedsRepair: true, Evidence: publishAttemptEvidence(attemptResult, feedback)}); err != nil {
					return result, err
				}
				if err := pauseExecutionPhase(ctx, request.phaseGate, PhaseOutcome{Phase: PhaseRepair, Attempt: attempt, Passed: true, NeedsRepair: true, Evidence: publishAttemptEvidence(attemptResult, feedback)}); err != nil {
					return result, err
				}
				continue
			}
		}
		changes, err := request.Workspace.Changes()
		if err != nil {
			return result, err
		}
		paths, findings := ValidateChanges(changes, request.Scope)
		attemptResult.ChangedPaths, attemptResult.AcceptancePaths = partitionWorkerAndAcceptancePaths(paths, request.FrozenTestPaths)
		attemptResult.DeliveryPaths = paths
		attemptResult.ScopeFindings = findings
		attemptResult.ScopeValid = len(findings) == 0
		attemptResult.TargetLifecycle, err = updateTargetLifecycle(request.Workspace.Root, targetLifecycle, request.CandidateStore)
		if err != nil {
			return result, fmt.Errorf("update target lifecycle: %w", err)
		}
		result.TargetLifecycle = append([]graph.TargetLifecycle(nil), attemptResult.TargetLifecycle...)
		if !attemptResult.ScopeValid {
			setNode(&result, "patch", "failed", attempt)
			result.Attempts = append(result.Attempts, attemptResult)
			result.State, result.StopReason = contract.StateNeedsHumanReview, "scope-violation"
			return result, nil
		}
		diff, diffHash, err := request.Workspace.CanonicalDiff()
		if err != nil {
			setNode(&result, "patch", "failed", attempt)
			attemptResult.ScopeFindings = []string{err.Error()}
			result.Attempts = append(result.Attempts, attemptResult)
			feedback = failureEvidence("no-valid-change", nil, attemptResult.ScopeFindings)
			if repeated(lastFingerprint, feedback.Fingerprint) {
				result.State, result.StopReason = contract.StateNeedsHumanReview, "repeated-failure"
				return result, nil
			}
			lastFingerprint = feedback.Fingerprint
			if err := pauseExecutionPhase(ctx, request.phaseGate, PhaseOutcome{Phase: PhaseVerify, Attempt: attempt, NeedsRepair: true, Evidence: publishAttemptEvidence(attemptResult, feedback)}); err != nil {
				return result, err
			}
			if err := pauseExecutionPhase(ctx, request.phaseGate, PhaseOutcome{Phase: PhaseRepair, Attempt: attempt, Passed: true, NeedsRepair: true, Evidence: publishAttemptEvidence(attemptResult, feedback)}); err != nil {
				return result, err
			}
			continue
		}
		attemptResult.PatchSHA256 = diffHash
		checkpoint := graph.CandidateCheckpoint{
			Version: graph.ExecutionStateVersion, Attempt: attempt, BaselineCommit: request.Workspace.BaselineCommit,
			BaselineSnapshotHash: request.Workspace.SourceSnapshot.SHA256, CumulativePatchSHA256: diffHash,
			ChangedPaths: append([]string(nil), paths...), TargetLifecycle: append([]graph.TargetLifecycle(nil), attemptResult.TargetLifecycle...),
			VerificationStatus: "pending", CumulativePatch: append([]byte(nil), diff...),
		}
		if request.ArtifactsDir != "" {
			name := fmt.Sprintf("attempt-%d.diff", attempt)
			if err := WriteArtifact(filepath.Join(request.ArtifactsDir, name), diff); err != nil {
				return result, err
			}
			attemptResult.PatchArtifact = name
			checkpoint.PatchArtifact = name
			setNodeArtifact(&result, "patch", name)
		}
		request.CandidateStore.Save(checkpoint)
		checkpoint = checkpoint.Normalize()
		attemptResult.CandidateCheckpoint = &checkpoint
		result.CandidateCheckpoints = append(result.CandidateCheckpoints, checkpoint)
		if request.ArtifactsDir != "" {
			if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, fmt.Sprintf("candidate-checkpoint-%d.json", attempt)), checkpoint); err != nil {
				return result, err
			}
		}
		setNode(&result, "patch", "passed", attempt)
		setNode(&result, "run", "running", attempt)
		commands, err := RunCommands(ctx, request.Workspace.Root, request.Commands)
		if err != nil {
			return result, err
		}
		attemptResult.Commands = commands
		if request.ArtifactsDir != "" {
			name := fmt.Sprintf("attempt-%d-commands.json", attempt)
			if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, name), publicCommandResults(commands)); err != nil {
				return result, err
			}
			attemptResult.CommandArtifact = name
			setNodeArtifact(&result, "run", name)
		}
		if stop := commandInfrastructureStop(commands); stop != "" {
			setNode(&result, "run", "blocked", attempt)
			result.Attempts = append(result.Attempts, attemptResult)
			result.State, result.StopReason = contract.StateNeedsHumanReview, stop
			return result, nil
		}
		setNode(&result, "run", "passed", attempt)
		technical := commandsPass(commands, baseline)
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
		if technical && len(request.HiddenOverlay.Patch) > 0 {
			hiddenCommands, hiddenPass, hiddenErr := runHiddenOverlay(ctx, request, diff, attempt)
			if hiddenErr != nil {
				setNode(&result, "assert", "blocked", attempt)
				attemptResult.ScopeFindings = append(attemptResult.ScopeFindings, "hidden-overlay-error:"+hiddenErr.Error())
				result.Attempts = append(result.Attempts, attemptResult)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "hidden-overlay-invalid"
				return result, nil
			}
			productionPaths := append(append([]string(nil), authorityScope.WritePaths...), authorityScope.CreatePaths...)
			if hiddenExecutionErr := hiddenOverlayExecutionError(hiddenCommands, request.HiddenOverlay.Paths, productionPaths); hiddenExecutionErr != "" {
				setNode(&result, "assert", "blocked", attempt)
				attemptResult.HiddenCommands = hiddenCommands
				attemptResult.ScopeFindings = append(attemptResult.ScopeFindings, "hidden-overlay-error:"+hiddenExecutionErr)
				result.Attempts = append(result.Attempts, attemptResult)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "hidden-overlay-invalid"
				return result, nil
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
				return result, observationErr
			}
			attemptResult.Observations = receipts
			if manualReview {
				setNode(&result, "observe", "blocked", attempt)
				result.Attempts = append(result.Attempts, attemptResult)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "manual-observation-required"
				return result, nil
			}
			if observationStop != "" {
				setNode(&result, "observe", "blocked", attempt)
				result.Attempts = append(result.Attempts, attemptResult)
				result.State, result.StopReason = contract.StateNeedsHumanReview, observationStop
				return result, nil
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
		if technical && len(request.HiddenOverlay.InteractionCases) > 0 {
			hiddenReceipts, hiddenPass, manualReview, observationStop, hiddenErr := runHiddenObservationOverlay(ctx, request, diff, attempt)
			if hiddenErr != nil || manualReview || observationStop != "" {
				setNode(&result, "observe", "blocked", attempt)
				attemptResult.HiddenObservations = hiddenReceipts
				result.Attempts = append(result.Attempts, attemptResult)
				result.State, result.StopReason = contract.StateNeedsHumanReview, firstNonEmpty(observationStop, "hidden-observation-invalid")
				return result, nil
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
				Baseline: commandEvidence(baseline), After: commandEvidence(commands),
				BaselineObservations: result.BaselineObservations, AfterObservations: attemptResult.Observations,
				FailureFingerprint: acceptanceFailureFingerprint,
			}) == nil
		}
		setNode(&result, "assert", "running", attempt)
		if technical {
			setNode(&result, "assert", "passed", attempt)
		} else {
			setNode(&result, "assert", "failed", attempt)
		}
		mechanicalPass := technical
		attemptResult.TechnicalPass = technical
		var mechanicalFeedback *FailureEvidence
		var checkerFeedback *FailureEvidence
		if !technical {
			mechanicalFeedback = attemptFailureEvidence(attemptResult, request.HiddenOverlay)
		}
		if err := pauseExecutionPhase(ctx, request.phaseGate, PhaseOutcome{
			Phase: PhaseVerify, Attempt: attempt, Passed: technical, NeedsRepair: !technical, Evidence: publishAttemptEvidence(attemptResult, mechanicalFeedback, diff),
		}); err != nil {
			return result, err
		}
		if mechanicalPass && request.Checker != nil {
			setNode(&result, "review", "running", attempt)
			checkInput := checker.Input{
				CheckerSessionID: request.CheckerSessionID,
				CallID:           fmt.Sprintf("postcheck-%d", attempt),
				Phase:            "postcheck",
				Brief:            request.Brief,
				Intent:           request.Intent,
				Acceptance:       request.Acceptance,
				Program:          request.Program,
				Scope:            authorityScope,
				Assertions:       assertions,
				CanonicalDiff:    string(diff),
				TestOutput:       formatCommandEvidence(commands),
				Observations:     append(append([]observation.Receipt(nil), attemptResult.Observations...), attemptResult.HiddenObservations...),
			}
			if err := checker.ValidateInput(checkInput, workerResult.SessionID); err != nil {
				setNode(&result, "review", "blocked", attempt)
				result.Attempts = append(result.Attempts, attemptResult)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "checker-boundary-invalid"
				return result, nil
			}
			checkReview, checkErr := request.Checker.Review(ctx, checkInput)
			updateBudgetEvidence(&result, request.Budget)
			if checkErr != nil {
				attemptResult.CheckerReview = checkReview
				if request.ArtifactsDir != "" && hasCheckReviewEvidence(checkReview) {
					name := fmt.Sprintf("attempt-%d-checker-error.json", attempt)
					if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, name), checkReview); writeErr != nil {
						return result, fmt.Errorf("persist checker evidence for attempt %d: %w", attempt, writeErr)
					}
					attemptResult.CheckerArtifact = name
				}
				result.Attempts = append(result.Attempts, attemptResult)
				result.State, result.StopReason = contract.StateNeedsHumanReview, budgetOr("checker-error", request.Budget)
				return result, nil
			}
			if err := validateCheckReview(checkInput, checkReview, workerResult.SessionID); err != nil {
				setNode(&result, "review", "blocked", attempt)
				result.Attempts = append(result.Attempts, attemptResult)
				result.State, result.StopReason = contract.StateNeedsHumanReview, "checker-response-boundary-invalid"
				return result, nil
			}
			checkResult := checkReview.Result
			attemptResult.Checker = checkResult
			attemptResult.CheckerReview = checkReview
			if request.ArtifactsDir != "" {
				name := fmt.Sprintf("attempt-%d-checker.json", attempt)
				if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, name), checkReview); err != nil {
					return result, err
				}
				attemptResult.CheckerArtifact = name
				setNodeArtifact(&result, "review", name)
			}
			switch checkResult.Verdict {
			case "repair", "needs_human_review", "blocked":
				technical = false
				checkerFeedback = attemptFailureEvidence(attemptResult, request.HiddenOverlay)
				setNode(&result, "review", "failed", attempt)
			default:
				setNode(&result, "review", "passed", attempt)
			}
		}
		attemptResult.TechnicalPass = technical
		if mechanicalPass {
			if err := pauseExecutionPhase(ctx, request.phaseGate, PhaseOutcome{
				Phase: PhasePostcheck, Attempt: attempt, Passed: technical, NeedsRepair: !technical, Evidence: publishAttemptEvidence(attemptResult, checkerFeedback, diff),
			}); err != nil {
				return result, err
			}
		}
		result.Attempts = append(result.Attempts, attemptResult)
		if technical {
			setNode(&result, "deliver", "passed", attempt)
			result.State = contract.StateReady
			result.StopReason = "verified"
			result.FinalDiff = diff
			result.FinalSHA256 = diffHash
			return result, nil
		}
		if !mechanicalPass && mechanicalFeedback != nil {
			feedback = mechanicalFeedback
		} else {
			feedback = attemptFailureEvidence(attemptResult, request.HiddenOverlay)
		}
		if request.ArtifactsDir != "" {
			if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, fmt.Sprintf("attempt-%d-feedback.json", attempt)), publicFailureEvidence(feedback)); err != nil {
				return result, err
			}
		}
		if repeated(lastFingerprint, feedback.Fingerprint) {
			result.State, result.StopReason = contract.StateNeedsHumanReview, "repeated-failure"
			return result, nil
		}
		lastFingerprint = feedback.Fingerprint
		if budgetStopped(request.Budget) || request.Budget == nil && result.SpentUSD >= request.BudgetUSD {
			result.State, result.StopReason = contract.StateNeedsHumanReview, "budget-exhausted"
			if status := budgetStatus(request.Budget); status.StopReason != "" {
				result.StopReason = status.StopReason
			}
			return result, nil
		}
		if err := pauseExecutionPhase(ctx, request.phaseGate, PhaseOutcome{
			Phase: PhaseRepair, Attempt: attempt, Passed: true, NeedsRepair: true, Evidence: publishAttemptEvidence(attemptResult, feedback, diff),
		}); err != nil {
			return result, err
		}
	}
}

func partitionWorkerAndAcceptancePaths(paths, frozenTestPaths []string) ([]string, []string) {
	frozen := make(map[string]struct{}, len(frozenTestPaths))
	for _, path := range contract.NormalizeStrings(frozenTestPaths) {
		frozen[path] = struct{}{}
	}
	worker := []string{}
	acceptance := []string{}
	for _, path := range contract.NormalizeStrings(paths) {
		if _, ok := frozen[path]; ok {
			acceptance = append(acceptance, path)
		} else {
			worker = append(worker, path)
		}
	}
	return worker, acceptance
}

func freezeCheckerAssertions(request ExecutionRequest, authorityScope contract.ScopeProposal) (contract.AssertionBundle, error) {
	checkerScope := request.AcceptanceScope
	if strings.TrimSpace(checkerScope.ID) == "" {
		checkerScope = authorityScope
	}
	assertions, err := checker.Freeze(request.Program, checkerScope, "")
	if err != nil {
		return contract.AssertionBundle{}, err
	}
	if frozen := strings.TrimSpace(request.Acceptance.ScopeSHA256); frozen != "" && assertions.ScopeSHA256 != frozen {
		return contract.AssertionBundle{}, errors.New("checker acceptance scope does not match the user-approved frozen scope")
	}
	return assertions, nil
}

// ValidateExecutionCommands binds the runtime verifier list to the approved
// scope and compiled Program. Command text remains runtime-owned, while IDs are
// the stable references used by capabilities and assertions.
func ValidateExecutionCommands(program contract.Program, scope contract.ScopeProposal, commands []CommandSpec, observationStarts ...map[string]observation.StartSpec) error {
	expected := contract.NormalizeStrings(scope.CommandIDs)
	actual := make([]string, 0, len(commands))
	seen := make(map[string]struct{}, len(commands))
	for _, command := range commands {
		if err := validateCommandSpec(command); err != nil {
			return fmt.Errorf("command contract drift: %w", err)
		}
		id := strings.TrimSpace(command.ID)
		if _, duplicate := seen[id]; duplicate {
			return fmt.Errorf("command contract drift: duplicate runtime command %q", id)
		}
		seen[id] = struct{}{}
		actual = append(actual, id)
	}
	if len(observationStarts) > 0 {
		for id, start := range observationStarts[0] {
			id = strings.TrimSpace(id)
			if id == "" || strings.TrimSpace(start.CommandID) != id || strings.TrimSpace(start.Executable) == "" {
				return errors.New("command contract drift: observation start requires matching id and trusted executable")
			}
			if _, duplicate := seen[id]; duplicate {
				return fmt.Errorf("command contract drift: duplicate runtime command %q", id)
			}
			seen[id] = struct{}{}
			actual = append(actual, id)
		}
	}
	actual = contract.NormalizeStrings(actual)
	if strings.Join(actual, "\x00") != strings.Join(expected, "\x00") {
		return fmt.Errorf("command contract drift: runtime=%v scope=%v", actual, expected)
	}
	capabilityCommands := make([]string, 0)
	for _, capability := range program.Capabilities {
		capabilityCommands = append(capabilityCommands, capability.CommandIDs...)
	}
	capabilityCommands = contract.NormalizeStrings(capabilityCommands)
	if strings.Join(capabilityCommands, "\x00") != strings.Join(expected, "\x00") {
		return fmt.Errorf("command contract drift: program=%v scope=%v", capabilityCommands, expected)
	}
	for _, assertion := range program.Assertions {
		if assertion.Kind != "command" {
			continue
		}
		if _, ok := seen[assertion.CommandID]; !ok {
			return fmt.Errorf("command contract drift: assertion %q references unavailable command %q", assertion.ID, assertion.CommandID)
		}
	}
	return nil
}

func validateCheckReview(input checker.Input, review contract.CheckReview, workerSessionID string) error {
	if strings.TrimSpace(review.ActualSessionID) == "" {
		return errors.New("checker review is missing the actual session id")
	}
	if review.ActualSessionID == workerSessionID {
		return errors.New("checker review reused the worker session")
	}
	return checker.ValidateResult(input, review.Result, workerSessionID)
}

func hasCheckReviewEvidence(review contract.CheckReview) bool {
	return review.ActualSessionID != "" || review.RawResponse != "" || review.Transcript != "" || review.Result.SessionID != ""
}

func budgetStatus(budget BudgetPort) contract.BudgetStatus {
	if budget == nil {
		return contract.BudgetStatus{}
	}
	return budget.Status()
}

func budgetStopped(budget BudgetPort) bool {
	return budgetStatus(budget).StopReason != ""
}

func budgetOr(fallback string, budget BudgetPort) string {
	if reason := budgetStatus(budget).StopReason; reason != "" {
		return reason
	}
	return fallback
}

func updateBudgetEvidence(result *ExecutionResult, budget BudgetPort) {
	status := budgetStatus(budget)
	result.Spent = status.Spent
	if status.Spent.Currency == "USD" {
		result.SpentUSD = status.Spent.Amount
	} else {
		result.SpentUSD = 0
	}
}

func newNodeResults() []NodeResult {
	kinds := []string{"inspect", "decide", "synthesize", "patch", "run", "observe", "assert", "review", "deliver"}
	results := make([]NodeResult, 0, len(kinds))
	for i, kind := range kinds {
		results = append(results, NodeResult{ID: fmt.Sprintf("node-%02d-%s", i+1, kind), Kind: kind, Status: "pending"})
	}
	return results
}

func setNode(result *ExecutionResult, kind, status string, attempt int) {
	result.CurrentNode = kind
	for i := range result.NodeResults {
		if result.NodeResults[i].Kind == kind {
			result.NodeResults[i].Status = status
			result.NodeResults[i].Attempt = attempt
			if result.onNode != nil {
				result.onNode(result.NodeResults[i])
			}
			return
		}
	}
}

func setNodeArtifact(result *ExecutionResult, kind, artifact string) {
	for i := range result.NodeResults {
		if result.NodeResults[i].Kind == kind {
			result.NodeResults[i].Artifacts = append(result.NodeResults[i].Artifacts, artifact)
			return
		}
	}
}

func writeJSONArtifact(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return WriteArtifact(path, append(data, '\n'))
}

func restoreFrozenWorkspace(workspace Workspace, publicPatch []byte) error {
	if err := workspace.Reset(); err != nil {
		return err
	}
	if len(bytes.TrimSpace(publicPatch)) == 0 {
		return nil
	}
	return workspace.ApplyPatch(publicPatch)
}

// EnsureExecutionAttemptState binds every execution session created for one
// graph run to the same Host-owned checkpoint and monotonic attempt ledger.
// It is exported for the native graph adapter, not for model-facing code.
func EnsureExecutionAttemptState(request *ExecutionRequest) {
	ensureExecutionAttemptState(request)
}

func ensureExecutionAttemptState(request *ExecutionRequest) {
	if request == nil {
		return
	}
	if request.CandidateStore == nil {
		request.CandidateStore = graph.NewCandidateCheckpointStore()
	}
	if request.AttemptLedger == nil {
		limit := 1 + request.Program.FailurePolicy.MaxRepairRounds
		request.AttemptLedger = graph.NewBuilderAttemptLedger(limit)
	}
}

func restoreWorkspaceForAttempt(workspace Workspace, publicPatch []byte, store *graph.CandidateCheckpointStore) error {
	if checkpoint, ok := store.Current(); ok && len(bytes.TrimSpace(checkpoint.CumulativePatch)) > 0 {
		if err := workspace.Reset(); err != nil {
			return err
		}
		return workspace.ApplyPatch(checkpoint.CumulativePatch)
	}
	return restoreFrozenWorkspace(workspace, publicPatch)
}

func hashFrozenFiles(root string, paths []string) (map[string]string, error) {
	hashes := make(map[string]string, len(paths))
	for _, path := range contract.NormalizeStrings(paths) {
		full, err := resolveInside(root, path)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, fmt.Errorf("frozen acceptance file %q: %w", path, err)
		}
		sum := sha256.Sum256(data)
		hashes[filepath.ToSlash(filepath.Clean(path))] = hex.EncodeToString(sum[:])
	}
	return hashes, nil
}

func validateFrozenFiles(root string, expected map[string]string) error {
	paths := make([]string, 0, len(expected))
	for path := range expected {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		actual, err := hashFrozenFiles(root, []string{path})
		if err != nil {
			return fmt.Errorf("frozen acceptance changed: %w", err)
		}
		if actual[path] != expected[path] {
			return fmt.Errorf("frozen acceptance changed: %s", path)
		}
	}
	return nil
}

func commandEvidence(results []CommandResult) []intent.CommandEvidence {
	evidence := make([]intent.CommandEvidence, 0, len(results))
	for _, result := range results {
		evidence = append(evidence, intent.CommandEvidence{ID: result.ID, ExitCode: result.ExitCode, Output: result.Stdout + result.Stderr})
	}
	return evidence
}

func ValidateChanges(changes []WorkspaceChange, approved contract.ScopeProposal) ([]string, []string) {
	writes := make(map[string]struct{}, len(approved.WritePaths))
	creates := make(map[string]struct{}, len(approved.CreatePaths))
	for _, path := range approved.WritePaths {
		writes[filepath.ToSlash(filepath.Clean(path))] = struct{}{}
	}
	for _, path := range approved.CreatePaths {
		creates[filepath.ToSlash(filepath.Clean(path))] = struct{}{}
	}
	var paths []string
	var findings []string
	for _, change := range changes {
		path := filepath.ToSlash(filepath.Clean(change.Path))
		paths = append(paths, path)
		status := strings.TrimSpace(change.Status)
		if strings.Contains(status, "D") || strings.Contains(status, "R") || strings.Contains(status, "C") {
			findings = append(findings, "forbidden_operation:"+status+":"+path)
			continue
		}
		if status == "??" || strings.Contains(status, "A") {
			if _, ok := creates[path]; !ok {
				findings = append(findings, "unauthorized_create:"+path)
			}
			continue
		}
		if _, ok := writes[path]; !ok {
			findings = append(findings, "unauthorized_write:"+path)
		}
	}
	sort.Strings(paths)
	return paths, contract.NormalizeStrings(findings)
}

func RunCommands(ctx context.Context, workspaceRoot string, commands []CommandSpec) ([]CommandResult, error) {
	results := make([]CommandResult, 0, len(commands))
	for _, command := range commands {
		if err := validateCommandSpec(command); err != nil {
			return nil, fmt.Errorf("trusted command: %w", err)
		}
		result, err := runCommand(ctx, workspaceRoot, command)
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, nil
}

// PreflightCommands proves that trusted verification has a usable confinement
// boundary and that each declared verifier can start before any paid model
// call. A non-zero verifier exit is allowed because it may be the bug baseline;
// launch failures, timeouts, and sandbox failures are not.
func PreflightCommands(ctx context.Context, workspaceRoot string, commands []CommandSpec) error {
	if len(commands) == 0 {
		return errors.New("verification-unavailable")
	}
	requiresSandbox := false
	for _, command := range commands {
		if err := validateCommandSpec(command); err != nil {
			return fmt.Errorf("verification-unavailable: %w", err)
		}
		requiresSandbox = requiresSandbox || command.EnforceSandbox
	}
	if !requiresSandbox {
		return nil
	}
	probeCommand := "echo aip-sandbox-preflight"
	if runtime.GOOS == "windows" {
		// Do not rely on a PowerShell alias or cmdlet module inside the
		// AppContainer probe. The .NET console call is available before module
		// autoloading, so it tests the sandbox boundary rather than module access.
		probeCommand = "[Console]::Out.WriteLine('aip-sandbox-preflight')"
	}
	probe, err := runCommand(ctx, workspaceRoot, CommandSpec{
		ID: "aip-sandbox-preflight", Command: probeCommand,
		Timeout: 15 * time.Second, EnforceSandbox: true,
	})
	if err != nil {
		return fmt.Errorf("sandbox-unavailable: %w", err)
	}
	if probe.ExitCode != 0 || probe.TimedOut || !strings.Contains(probe.Stdout, "aip-sandbox-preflight") {
		detail := strings.TrimSpace(probe.Stderr)
		if len(detail) > 512 {
			detail = detail[:512]
		}
		return fmt.Errorf("sandbox-unavailable: exit=%d timed_out=%t stderr=%q", probe.ExitCode, probe.TimedOut, detail)
	}
	for _, command := range commands {
		result, err := runCommand(ctx, workspaceRoot, command)
		if err != nil {
			return fmt.Errorf("verification-unavailable: command %q: %w", command.ID, err)
		}
		if result.TimedOut {
			return fmt.Errorf("verification-unavailable: command %q timed out during preflight", command.ID)
		}
		if stop := commandInfrastructureStop([]CommandResult{result}); stop != "" {
			return formatCommandInfrastructureError(stop, command, result)
		}
	}
	return nil
}

// PreflightIsolatedWorkspaceCommands proves that trusted commands can start in
// a workspace copy when a host has explicitly selected the Windows isolated
// workspace fallback. The caller is responsible for creating the copy before
// invoking this function. A non-zero exit remains a valid bug baseline; only
// launch, timeout, and infrastructure failures stop the run.
func PreflightIsolatedWorkspaceCommands(ctx context.Context, workspaceRoot string, commands []CommandSpec) error {
	if len(commands) == 0 {
		return errors.New("verification-unavailable")
	}
	for _, command := range commands {
		if err := validateCommandSpec(command); err != nil {
			return fmt.Errorf("verification-unavailable: %w", err)
		}
		result, err := runCommand(ctx, workspaceRoot, command)
		if err != nil {
			return fmt.Errorf("verification-unavailable: command %q: %w", command.ID, err)
		}
		if result.TimedOut {
			return fmt.Errorf("verification-unavailable: command %q timed out during isolated preflight", command.ID)
		}
		if stop := commandInfrastructureStop([]CommandResult{result}); stop != "" {
			return formatCommandInfrastructureError(stop, command, result)
		}
	}
	return nil
}

func formatCommandInfrastructureError(stop string, command CommandSpec, result CommandResult) error {
	executable := strings.TrimSpace(result.Executable)
	if executable == "" {
		fields := strings.Fields(commandDisplay(command))
		if len(fields) > 0 {
			executable = fields[0]
		}
	}
	message := fmt.Sprintf("%s: command %q executable \"%s\" could not start in the sandbox", stop, command.ID, executable)
	base := strings.ToLower(filepath.Base(executable))
	if base == "python" || base == "python.exe" || base == "python3" || base == "python3.exe" {
		message += "; select an AppContainer-compatible interpreter with AIP_PYTHON"
	}
	detail := strings.TrimSpace(result.Stderr)
	if len(detail) > 512 {
		detail = detail[:512]
	}
	if detail != "" {
		message += "; stderr=" + fmt.Sprintf("%q", detail)
	}
	return errors.New(message)
}

func runCommand(ctx context.Context, root string, spec CommandSpec) (CommandResult, error) {
	if spec.RuntimeEnvironment != nil {
		return runContainerCommand(ctx, root, spec)
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	commandCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	preferShell := "auto"
	if runtime.GOOS == "windows" {
		preferShell = "powershell"
	}
	sh := sandbox.ResolveShell(preferShell, "", nil)
	var argv []string
	resolvedExecutable := ""
	if spec.EnforceSandbox {
		commandArgv, err := verificationCommandArgsForSpec(sh, spec)
		if err != nil {
			return CommandResult{}, err
		}
		resolvedExecutable = commandArgv[0]
		if target := trustedCommandTarget(spec); target != "" {
			resolvedExecutable = target
		}
		wrapped, ok := sandbox.CommandArgs(
			sandbox.Spec{Mode: "enforce", WriteRoots: []string{root}, Network: false, Shell: sh},
			commandArgv,
		)
		if !ok {
			return CommandResult{}, errors.New(sandbox.UnavailableMessage())
		}
		argv = wrapped
	} else {
		commandArgv, err := verificationCommandArgsForSpec(sh, spec)
		if err != nil {
			return CommandResult{}, err
		}
		argv = commandArgv
		resolvedExecutable = commandArgv[0]
		if target := trustedCommandTarget(spec); target != "" {
			resolvedExecutable = target
		}
	}
	if len(argv) == 0 {
		return CommandResult{}, errors.New("trusted command produced no argv")
	}
	cmd := exec.CommandContext(commandCtx, argv[0], argv[1:]...)
	cmd.Dir = root
	cmd.Env = secrets.ProcessEnv()
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8", "PYTHONDONTWRITEBYTECODE=1")
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	err := cmd.Run()
	duration := time.Since(start)
	result := CommandResult{ID: spec.ID, Command: spec.Command, Executable: resolvedExecutable, Stdout: stdout.String(), Stderr: stderr.String(), DurationMS: duration.Milliseconds()}
	if commandCtx.Err() == context.DeadlineExceeded {
		result.ExitCode = -1
		result.TimedOut = true
		return result, nil
	}
	if err == nil {
		return result, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.ExitCode = exitErr.ExitCode()
		return result, nil
	}
	return CommandResult{}, err
}

func directCommandArgs(sh sandbox.Shell, command string) []string {
	if sh.Kind == sandbox.ShellPowerShell {
		const utf8Prologue = "$OutputEncoding=[Console]::OutputEncoding=[System.Text.Encoding]::UTF8;"
		return []string{sh.Path, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", utf8Prologue + command}
	}
	return []string{sh.Path, "-c", command}
}

func verificationCommandArgs(sh sandbox.Shell, command string) ([]string, error) {
	return verificationCommandArgsForSpec(sh, CommandSpec{Command: command})
}

func verificationCommandArgsForSpec(sh sandbox.Shell, spec CommandSpec) ([]string, error) {
	command := spec.Command
	static, err := shellparse.ParseStaticCommand(command, shellparse.StaticCommandPolicy{})
	if err == nil && len(static.Argv) > 0 {
		executable, found, resolveErr := resolveTrustedExecutable(static.Argv[0], spec.ExecutableOverride)
		if resolveErr != nil {
			return nil, resolveErr
		}
		if found {
			ext := strings.ToLower(filepath.Ext(executable))
			static.Argv[0] = executable
			if runtime.GOOS != "windows" || ext == "" || ext == ".exe" || ext == ".com" {
				return static.Argv, nil
			}
			if sh.Kind == sandbox.ShellPowerShell && (ext == ".cmd" || ext == ".bat" || ext == ".ps1") {
				return powershellStaticCommandArgs(sh, static.Argv), nil
			}
		}
	}
	return directCommandArgs(sh, command), nil
}

func powershellStaticCommandArgs(sh sandbox.Shell, argv []string) []string {
	const utf8Prologue = "$OutputEncoding=[Console]::OutputEncoding=[System.Text.Encoding]::UTF8;"
	quoted := make([]string, 0, len(argv))
	for _, arg := range argv {
		quoted = append(quoted, "'"+strings.ReplaceAll(arg, "'", "''")+"'")
	}
	return []string{sh.Path, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", utf8Prologue + "& " + strings.Join(quoted, " ")}
}

func trustedCommandTarget(spec CommandSpec) string {
	static, err := shellparse.ParseStaticCommand(spec.Command, shellparse.StaticCommandPolicy{})
	if err != nil || len(static.Argv) == 0 {
		return ""
	}
	executable, found, err := resolveTrustedExecutable(static.Argv[0], spec.ExecutableOverride)
	if err != nil || !found {
		return ""
	}
	return executable
}

func resolveTrustedExecutable(name, override string) (string, bool, error) {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(name)))
	base = strings.TrimSuffix(strings.TrimSuffix(base, ".exe"), ".com")
	if base == "python" || base == "python3" {
		if override == "" {
			override = os.Getenv("AIP_PYTHON")
		}
		if strings.TrimSpace(override) != "" {
			override = strings.TrimSpace(override)
			if override == "" || !filepath.IsAbs(override) {
				return "", false, errors.New("AIP_PYTHON must be an absolute executable path")
			}
			info, err := os.Stat(override)
			if err != nil {
				return "", false, fmt.Errorf("AIP_PYTHON is unavailable: %w", err)
			}
			if info.IsDir() {
				return "", false, errors.New("AIP_PYTHON must point to a file")
			}
			return filepath.Clean(override), true, nil
		}
	}
	executable, err := exec.LookPath(name)
	if err != nil {
		return "", false, nil
	}
	return executable, true, nil
}

func commandsPass(after, baseline []CommandResult) bool {
	if len(after) == 0 {
		return false
	}
	baselineByID := make(map[string]CommandResult, len(baseline))
	for _, result := range baseline {
		baselineByID[result.ID] = result
	}
	for _, result := range after {
		if result.TimedOut || result.ExitCode != 0 {
			return false
		}
		if before, ok := baselineByID[result.ID]; ok && before.ExitCode == 0 && result.ExitCode != 0 {
			return false
		}
	}
	return true
}

func validateFrozenAcceptanceBaseline(plan contract.AcceptancePlan, frozen, live []CommandResult, hasPublicPatch bool) (string, error) {
	switch plan.Mode {
	case contract.VerificationExistingFailure:
		if len(frozen) == 0 {
			return "", errors.New("existing failure has no frozen command evidence")
		}
		fingerprint, err := contract.SHA256(commandEvidence(frozen))
		if err != nil {
			return "", err
		}
		if fingerprint != strings.TrimSpace(plan.BaselineFingerprint) {
			return "", errors.New("existing failure fingerprint changed after freeze")
		}
		if !commandFailed(live, plan.CommandID) {
			return "", errors.New("existing failure is no longer reproducible")
		}
		return fingerprint, nil
	case contract.VerificationGeneratedFailure:
		if hasPublicPatch && !commandFailed(live, plan.CommandID) {
			return "", errors.New("generated failure test is no longer red on the frozen baseline")
		}
	case contract.VerificationRegressionOnly:
		if commandFailed(live, plan.CommandID) {
			return "", errors.New("regression baseline is no longer green")
		}
	}
	return "", nil
}

func commandInfrastructureStop(results []CommandResult) string {
	for _, result := range results {
		if strings.Contains(strings.ToLower(result.Stderr), "runtime-environment-unavailable:") {
			return "environment-unavailable"
		}
		if sandbox.IsWindowsSandboxFailureOutput(result.Stderr) {
			return "sandbox-unavailable"
		}
		if strings.Contains(strings.ToLower(result.Stderr), "commandnotfoundexception") {
			return "verification-unavailable"
		}
		if runtime.GOOS == "windows" && isWindowsInfrastructureExitCode(result.ExitCode) {
			return "sandbox-unavailable"
		}
	}
	return ""
}

func isWindowsInfrastructureExitCode(code int) bool {
	switch uint32(code) {
	case 0xC0000022, // STATUS_ACCESS_DENIED
		0xC000007B, // STATUS_INVALID_IMAGE_FORMAT
		0xC0000135, // STATUS_DLL_NOT_FOUND
		0xC0000142: // STATUS_DLL_INIT_FAILED
		return true
	default:
		return false
	}
}

func anyCommandFailed(results []CommandResult) bool {
	for _, result := range results {
		if result.TimedOut || result.ExitCode != 0 {
			return true
		}
	}
	return false
}

func allPathsWithin(paths, allowed []string) bool {
	set := make(map[string]struct{}, len(allowed))
	for _, path := range allowed {
		set[filepath.ToSlash(filepath.Clean(path))] = struct{}{}
	}
	for _, path := range paths {
		if _, ok := set[filepath.ToSlash(filepath.Clean(path))]; !ok {
			return false
		}
	}
	return true
}

func failureEvidence(reason string, commands []CommandResult, findings []string) *FailureEvidence {
	type commandFingerprint struct {
		ID         string `json:"id"`
		ExitCode   int    `json:"exit_code"`
		TimedOut   bool   `json:"timed_out"`
		StdoutHash string `json:"stdout_hash"`
		StderrHash string `json:"stderr_hash"`
	}
	body := struct {
		Reason   string               `json:"reason"`
		Commands []commandFingerprint `json:"commands"`
		Findings []string             `json:"findings"`
	}{Reason: reason, Findings: contract.NormalizeStrings(findings)}
	for _, command := range commands {
		stdoutHash, _ := contract.SHA256(command.Stdout)
		stderrHash, _ := contract.SHA256(command.Stderr)
		body.Commands = append(body.Commands, commandFingerprint{
			ID: command.ID, ExitCode: command.ExitCode, TimedOut: command.TimedOut,
			StdoutHash: stdoutHash, StderrHash: stderrHash,
		})
	}
	fingerprint, _ := contract.SHA256(body)
	return &FailureEvidence{Fingerprint: fingerprint, StopReason: reason, Commands: commands, Findings: body.Findings}
}

func attemptFailureEvidence(attempt AttemptResult, overlay FrozenHiddenOverlay) *FailureEvidence {
	if attempt.HiddenVerification == HiddenVerificationFailed {
		return hiddenFailureEvidence("hidden-verification-failed", attempt.HiddenCommands, attempt.HiddenObservations, hiddenFailureFindings(overlay))
	}
	if len(attempt.Observations) > 0 && !observationsPass(attempt.Observations) {
		feedback := failureEvidence("runtime-observation-failed", attempt.Commands, observationFailureFindings(attempt.Observations))
		feedback.Observations = append([]observation.Receipt(nil), attempt.Observations...)
		return feedback
	}
	checkerResult := attempt.Checker
	if attempt.CheckerReview.Result.Verdict != "" {
		checkerResult = attempt.CheckerReview.Result
	}
	if checkerResult.Verdict != "" && checkerResult.Verdict != "pass" {
		return failureEvidence("checker-"+checkerResult.Verdict, attempt.Commands, findingsFromChecker(checkerResult))
	}
	return failureEvidence("verification-failed", attempt.Commands, findingsFromChecker(attempt.Checker))
}

func hiddenFailureEvidence(reason string, commands []CommandResult, observations []observation.Receipt, findings []string) *FailureEvidence {
	type hiddenCommandFingerprint struct {
		ID         string `json:"id"`
		ExitCode   int    `json:"exit_code"`
		TimedOut   bool   `json:"timed_out"`
		StdoutHash string `json:"stdout_hash"`
		StderrHash string `json:"stderr_hash"`
	}
	body := struct {
		Reason       string                     `json:"reason"`
		Commands     []hiddenCommandFingerprint `json:"commands,omitempty"`
		Observations string                     `json:"observations_hash,omitempty"`
		Findings     []string                   `json:"findings"`
	}{Reason: reason, Findings: contract.NormalizeStrings(findings)}
	for _, command := range commands {
		stdoutHash, _ := contract.SHA256(command.Stdout)
		stderrHash, _ := contract.SHA256(command.Stderr)
		body.Commands = append(body.Commands, hiddenCommandFingerprint{
			ID: command.ID, ExitCode: command.ExitCode, TimedOut: command.TimedOut,
			StdoutHash: stdoutHash, StderrHash: stderrHash,
		})
	}
	if len(observations) > 0 {
		body.Observations, _ = contract.SHA256(stableHiddenObservations(observations))
	}
	fingerprint, _ := contract.SHA256(body)
	return &FailureEvidence{Fingerprint: fingerprint, StopReason: reason, Findings: body.Findings}
}

func stableHiddenObservations(receipts []observation.Receipt) []observation.Receipt {
	stable := make([]observation.Receipt, len(receipts))
	for i, receipt := range receipts {
		receipt.ProcessID = 0
		receipt.WindowHandle = 0
		receipt.ReceiptSHA256 = ""
		receipt.Cases = append([]observation.CaseReceipt(nil), receipt.Cases...)
		for j := range receipt.Cases {
			receipt.Cases[j].ProcessID = 0
			receipt.Cases[j].WindowHandle = 0
		}
		stable[i] = receipt
	}
	return stable
}

func repeated(previous, current string) bool { return previous != "" && previous == current }

func findingsFromChecker(result contract.CheckResult) []string {
	findings := make([]string, 0, len(result.Findings))
	for _, finding := range result.Findings {
		if finding.Reproducible {
			findings = append(findings, finding.Summary)
		}
	}
	return findings
}

func formatCommandEvidence(results []CommandResult) string {
	var out strings.Builder
	for _, result := range results {
		fmt.Fprintf(&out, "[%s] exit=%d timed_out=%t\n%s\n%s\n", result.ID, result.ExitCode, result.TimedOut, result.Stdout, result.Stderr)
	}
	return out.String()
}

func WriteArtifact(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp := path + ".tmp"
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, path)
}
