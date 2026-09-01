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
	ID         string `json:"id"`
	Command    string `json:"command"`
	Executable string `json:"executable,omitempty"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	DurationMS int64  `json:"duration_ms"`
	// LoopbackProxyBypass records only non-sensitive local endpoint names that
	// the Host exempted from inherited HTTP proxy settings for this process.
	LoopbackProxyBypass []string                         `json:"loopback_proxy_bypass,omitempty"`
	RuntimeEnvironment  *graph.RuntimeEnvironmentReceipt `json:"runtime_environment,omitempty"`
}

// PublicCommandResult is the command outcome that can leave the Harness
// boundary. Failed public commands retain independent bounded stdout and
// stderr projections because either stream can contain the actionable cause.
// Commands, executable paths, environment values, host paths, and hidden-test
// results remain Harness-private.
type PublicCommandResult struct {
	ID                  string                                  `json:"id"`
	ExitCode            int                                     `json:"exit_code"`
	TimedOut            bool                                    `json:"timed_out"`
	DurationMS          int64                                   `json:"duration_ms"`
	Stdout              string                                  `json:"stdout,omitempty"`
	Stderr              string                                  `json:"stderr,omitempty"`
	LoopbackProxyBypass []string                                `json:"loopback_proxy_bypass,omitempty"`
	RuntimeEnvironment  *graph.PublicRuntimeEnvironmentEvidence `json:"runtime_environment,omitempty"`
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
	// AuthorityEnvelope is the user-approved directory boundary. It supplements
	// the exact compatibility projection so the continuous parent Agent can
	// choose files inside an isolated, Host-filtered workspace.
	AuthorityEnvelope contract.AuthorityEnvelope
	// AuthorizeAction is the AIP Host decision port for an execution action
	// whose concrete external effects are known only when the Worker proposes
	// the tool call. The Worker may request through it but cannot replace it.
	AuthorizeAction func(context.Context, contract.ScopeRiskFacts) (bool, error)
	// WorkPackage is present only when L2 compiled this call into a concrete
	// L3 node. Each package gets a fresh Worker session while the Host keeps the
	// cumulative candidate and Builder attempt outside model context.
	WorkPackage *graph.WorkPackage
	// DecisionContext is an arbitration-produced, role-specific projection of
	// shared AIP memory. It is advisory and must never alter frozen authority.
	DecisionContext    string
	Research           []reflection.ResearchRecord // attributed external research, advisory only
	WorkspaceRoot      string
	Attempt            int
	Feedback           *FailureEvidence
	Commands           []CommandSpec
	DynamicExecutables []string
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
	CommandOracleIDs        []string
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
			LoopbackProxyBypass: append([]string(nil), command.LoopbackProxyBypass...),
			RuntimeEnvironment:  graph.PublicRuntimeEnvironmentProjection(command.RuntimeEnvironment),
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

// CheckerMode records which Host-owned verification gate applies after the
// Harness has established mechanical evidence. A mechanical skip is a real,
// persisted decision; it must never be represented as a fresh model review.
type CheckerMode string

const (
	CheckerModeFreshContext   CheckerMode = "fresh-context"
	CheckerModeMechanicalSkip CheckerMode = "mechanical-skip"
)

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
	Research                []reflection.ResearchRecord                                  // advisory, attributed external research only
	Scope                   contract.ScopeProposal                                       // Delivery scope, including runtime-owned public tests.
	AcceptanceScope         contract.ScopeProposal                                       // User-approved scope before Verifier-owned tests become read-only to L3.
	AuthorityScope          contract.ScopeProposal                                       // Canonical worker authority before verifier-owned tests.
	AuthorityEnvelope       contract.AuthorityEnvelope                                   // User-approved root boundary for the parent Agent loop.
	AuthorizeAction         func(context.Context, contract.ScopeRiskFacts) (bool, error) `json:"-"`
	Workspace               Workspace
	Commands                []CommandSpec
	DynamicExecutables      []string
	Worker                  Worker
	Checker                 CheckPort
	CheckerMode             CheckerMode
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
}

type ExecutionResult struct {
	State          contract.State       `json:"state"`
	StopReason     string               `json:"stop_reason"`
	Precheck       contract.CheckResult `json:"precheck"`
	PrecheckReview contract.CheckReview `json:"precheck_review"`
	Attempts       []AttemptResult      `json:"attempts"`
	FinalDiff      []byte               `json:"-"`
	FinalSHA256    string               `json:"final_patch_sha256"`
	// NoSourceChanges is set only from Host-observed workspace state. It
	// distinguishes a verified unchanged candidate from a missing candidate.
	NoSourceChanges      bool                               `json:"no_source_changes,omitempty"`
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
	return ValidateChangesWithAuthority(changes, approved, contract.AuthorityEnvelope{})
}

// ValidateChangesWithAuthority keeps the exact ScopeProposal as the
// compatibility/audit projection while accepting a path only when it is also
// within the user-approved AuthorityEnvelope. The runtime owns this check;
// model output never widens either boundary.
func ValidateChangesWithAuthority(changes []WorkspaceChange, approved contract.ScopeProposal, envelope contract.AuthorityEnvelope) ([]string, []string) {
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
				if !runtimeAuthorityAllows(path, envelope.CreateRoots, envelope.DeniedRoots) {
					findings = append(findings, "unauthorized_create:"+path)
				}
			}
			continue
		}
		if _, ok := writes[path]; !ok {
			if !runtimeAuthorityAllows(path, envelope.WriteRoots, envelope.DeniedRoots) {
				findings = append(findings, "unauthorized_write:"+path)
			}
		}
	}
	sort.Strings(paths)
	return paths, contract.NormalizeStrings(findings)
}

func runtimeAuthorityAllows(path string, roots, denied []string) bool {
	if len(roots) == 0 {
		return false
	}
	path = filepath.ToSlash(filepath.Clean(strings.TrimSpace(path)))
	if path == "" || path == "." || path == ".." || strings.HasPrefix(path, "../") {
		return false
	}
	for _, root := range denied {
		if runtimePathInside(path, root) {
			return false
		}
	}
	for _, root := range roots {
		if runtimePathInside(path, root) {
			return true
		}
	}
	return false
}

func runtimePathInside(path, root string) bool {
	root = filepath.ToSlash(filepath.Clean(strings.TrimSpace(root)))
	return root == "." || path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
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
	message := ""
	if IsHumanPrerequisiteStop(stop) {
		// The command did run and reported a host-local condition. Do not turn a
		// missing service into a misleading interpreter or sandbox diagnosis.
		message = fmt.Sprintf("%s: command %q requires a local service or runtime condition that is not ready", stop, command.ID)
	} else {
		message = fmt.Sprintf("%s: command %q executable \"%s\" could not start in the sandbox", stop, command.ID, executable)
		base := strings.ToLower(filepath.Base(executable))
		if base == "python" || base == "python.exe" || base == "python3" || base == "python3.exe" {
			message += "; select an AppContainer-compatible interpreter with AIP_PYTHON"
		}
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
	var loopbackProxyBypass []string
	cmd.Env, loopbackProxyBypass = runtimeCommandEnvironment(secrets.ProcessEnv(), spec)
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8", "PYTHONDONTWRITEBYTECODE=1")
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	err := cmd.Run()
	duration := time.Since(start)
	result := CommandResult{ID: spec.ID, Command: spec.Command, Executable: resolvedExecutable, Stdout: stdout.String(), Stderr: stderr.String(), DurationMS: duration.Milliseconds(), LoopbackProxyBypass: loopbackProxyBypass}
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

// runtimeCommandEnvironment applies a narrow, per-process proxy exception only
// when a trusted command explicitly addresses a loopback endpoint. It avoids
// mutating global proxy settings and retains inherited proxies for every
// non-loopback request.
func runtimeCommandEnvironment(base []string, spec CommandSpec) ([]string, []string) {
	bypass := loopbackEndpointsForCommand(spec)
	if len(bypass) == 0 {
		return append([]string(nil), base...), nil
	}
	value := mergeNoProxyValue(base, bypass)
	env := replaceEnvironmentValue(base, "NO_PROXY", value)
	if runtime.GOOS != "windows" {
		env = replaceEnvironmentValue(env, "no_proxy", value)
	}
	if commandUsesWSL(spec) {
		env = forwardEnvironmentToWSL(env, "NO_PROXY")
	}
	return env, bypass
}

func loopbackEndpointsForCommand(spec CommandSpec) []string {
	raw := strings.ToLower(strings.Join(append([]string{spec.Command}, spec.ContainerArgs...), "\n"))
	endpoints := make([]string, 0, 3)
	if strings.Contains(raw, "127.0.0.1") {
		endpoints = append(endpoints, "127.0.0.1")
	}
	if containsEndpointToken(raw, "localhost") {
		endpoints = append(endpoints, "localhost")
	}
	if strings.Contains(raw, "[::1]") {
		endpoints = append(endpoints, "::1")
	}
	return contract.NormalizeStrings(endpoints)
}

func containsEndpointToken(value, token string) bool {
	start := 0
	for {
		index := strings.Index(value[start:], token)
		if index < 0 {
			return false
		}
		index += start
		beforeOK := index == 0 || !isEndpointNameCharacter(value[index-1])
		after := index + len(token)
		afterOK := after == len(value) || !isEndpointNameCharacter(value[after])
		if beforeOK && afterOK {
			return true
		}
		start = after
	}
}

func isEndpointNameCharacter(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= '0' && value <= '9' || value == '-' || value == '_'
}

func mergeNoProxyValue(env []string, endpoints []string) string {
	values := make([]string, 0, len(endpoints)+2)
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "NO_PROXY") {
			continue
		}
		values = append(values, strings.Split(value, ",")...)
	}
	values = append(values, endpoints...)
	return strings.Join(contract.NormalizeStrings(values), ",")
}

func replaceEnvironmentValue(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(strings.TrimSpace(name), key) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, key+"="+value)
}

func commandUsesWSL(spec CommandSpec) bool {
	parsed, err := shellparse.ParseStaticCommand(spec.Command, shellparse.StaticCommandPolicy{})
	if err != nil || len(parsed.Argv) == 0 {
		return false
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(parsed.Argv[0])), ".exe")
	return base == "wsl"
}

func forwardEnvironmentToWSL(env []string, key string) []string {
	entries := make([]string, 0, 4)
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), "WSLENV") {
			continue
		}
		entries = append(entries, strings.Split(value, ":")...)
	}
	forwarded := strings.ToLower(key)
	filtered := make([]string, 0, len(entries)+1)
	for _, entry := range entries {
		name := strings.ToLower(strings.Split(strings.TrimSpace(entry), "/")[0])
		if name != forwarded && strings.TrimSpace(entry) != "" {
			filtered = append(filtered, strings.TrimSpace(entry))
		}
	}
	filtered = append(filtered, key+"/u")
	return replaceEnvironmentValue(env, "WSLENV", strings.Join(filtered, ":"))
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

const humanPrerequisitePrefix = "human-prerequisite:"

// IsHumanPrerequisiteStop identifies a host-local condition that the user must
// satisfy outside the project sandbox before a frozen task can continue. It is
// deliberately narrower than an ordinary dependency or verification failure.
func IsHumanPrerequisiteStop(reason string) bool {
	return strings.HasPrefix(strings.TrimSpace(reason), humanPrerequisitePrefix)
}

func commandInfrastructureStop(results []CommandResult) string {
	for _, result := range results {
		if prerequisite := commandHumanPrerequisite(result); prerequisite != "" {
			return prerequisite
		}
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

func commandHumanPrerequisite(result CommandResult) string {
	output := strings.ToLower(strings.Join([]string{result.ID, result.Command, result.Stdout, result.Stderr}, "\n"))
	if strings.Contains(output, "docker daemon") && (strings.Contains(output, "not running") || strings.Contains(output, "cannot connect") || strings.Contains(output, "error during connect")) {
		return humanPrerequisitePrefix + "docker-not-running"
	}
	if strings.Contains(output, "docker_engine") && (strings.Contains(output, "cannot find") || strings.Contains(output, "not found")) {
		return humanPrerequisitePrefix + "docker-not-running"
	}
	if (strings.Contains(output, "gamecore") || strings.Contains(output, "hok") || strings.Contains(output, "aiarena")) &&
		(strings.Contains(output, "connection refused") || strings.Contains(output, "failed to connect") || strings.Contains(output, "connection reset") ||
			strings.Contains(output, "connection timed out") || strings.Contains(output, "timed out") || strings.Contains(output, "timeout")) {
		return humanPrerequisitePrefix + "gamecore-server-not-ready"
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
	if checkerResult.Verdict != "" && !checkerVerdictPassesGate(checkerResult.Verdict) {
		return failureEvidence("checker-"+checkerResult.Verdict, attempt.Commands, findingsFromChecker(checkerResult))
	}
	return failureEvidence("verification-failed", attempt.Commands, findingsFromChecker(attempt.Checker))
}

func checkerVerdictPassesGate(verdict string) bool {
	return verdict == "pass" || verdict == string(CheckerModeMechanicalSkip)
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
