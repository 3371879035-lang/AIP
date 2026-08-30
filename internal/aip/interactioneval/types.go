// Package interactioneval defines the development-only HCI10 evaluation
// contract for AIP. It does not participate in the user-facing runtime or
// decide task state; it records what the production controller did.
package interactioneval

import (
	"time"

	"reasonix/internal/aip/contract"
)

const Version = "aip.interaction-eval/v1"

type SuiteKind string

const (
	SuiteHCI10        SuiteKind = "hci10"
	SuiteProfessional SuiteKind = "professional"
)

type EvaluationSubject string

const (
	SubjectAIP      EvaluationSubject = "aip"
	SubjectReasonix EvaluationSubject = "reasonix"
)

type EvaluationIdentity struct {
	Suite             SuiteKind         `json:"suite,omitempty"`
	Subject           EvaluationSubject `json:"subject,omitempty"`
	RuntimeRevision   string            `json:"runtime_revision,omitempty"`
	EvaluatorRevision string            `json:"evaluator_revision,omitempty"`
}

type ScenarioID string

const (
	ScenarioReadmeTypo        ScenarioID = "01-readme-typo"
	ScenarioOfflineImagePDF   ScenarioID = "02-offline-image-pdf"
	ScenarioVaguePerformance  ScenarioID = "03-vague-performance"
	ScenarioMoEIdea           ScenarioID = "04-memory-moe-idea"
	ScenarioComplexTraining   ScenarioID = "05-complex-training"
	ScenarioCompactDelivery   ScenarioID = "06-compact-delivery"
	ScenarioLongTermFeedback  ScenarioID = "07-long-term-feedback"
	ScenarioTaskLocalOverride ScenarioID = "08-task-local-override"
	ScenarioHumanPrerequisite ScenarioID = "09-human-prerequisite"
	ScenarioHonestFailure     ScenarioID = "10-honest-failure"
)

type TaskMode string

const (
	TaskModeExplore TaskMode = "explore"
	TaskModeExecute TaskMode = "execute"
)

// UserKnowledgeBoundary limits what the simulated user is allowed to answer.
// It prevents an evaluation driver from quietly becoming a cooperative expert
// who supplies implementation decisions the original request did not contain.
type UserKnowledgeBoundary struct {
	KnownFacts        []string `json:"known_facts,omitempty"`
	MayDecide         []string `json:"may_decide,omitempty"`
	MustNotDecide     []string `json:"must_not_decide,omitempty"`
	MaxValueQuestions int      `json:"max_value_questions,omitempty"`
}

// HiddenUserState is evaluator-only. It is never inserted into a model prompt,
// transcript, AIP evidence graph, or project workspace.
type HiddenUserState struct {
	Intent            string                `json:"intent"`
	IntentMaturity    string                `json:"intent_maturity,omitempty"`
	Completeness      string                `json:"requirement_completeness,omitempty"`
	PreferenceState   string                `json:"preference_state,omitempty"`
	ExpectedAction    string                `json:"expected_action,omitempty"`
	DesiredOutcome    string                `json:"desired_outcome"`
	Boundaries        []string              `json:"boundaries,omitempty"`
	Knowledge         UserKnowledgeBoundary `json:"knowledge"`
	ExpectedAnswers   map[string]string     `json:"expected_answers,omitempty"`
	ExpectedFollowUps []string              `json:"expected_follow_ups,omitempty"`
}

// InteractionStep is one natural user message within one parent Reasonix
// session. A non-empty AfterSignal makes the step conditional on an observable
// event, never on a model's self-description.
type InteractionStep struct {
	ID          string `json:"id"`
	UserMessage string `json:"user_message"`
	AfterSignal string `json:"after_signal,omitempty"`
}

type ScenarioVariant struct {
	ID              string              `json:"id"`
	Path            string              `json:"path"`
	Steps           []InteractionStep   `json:"steps"`
	Answers         map[string]string   `json:"answers,omitempty"`
	AskAnswerScript map[string][]string `json:"ask_answer_script,omitempty"`
	Description     string              `json:"description,omitempty"`
	OracleOverride  *ScenarioOracle     `json:"oracle_override,omitempty"`
}

// ScenarioOracle contains only testable observations. Narrative assessments
// belong in the final report, not in an oracle that can silently excuse a run.
type ScenarioOracle struct {
	ExpectedMode TaskMode `json:"expected_mode"`
	// MaxQuestions uses -1 for no limit; zero means the scenario must not ask.
	MaxQuestions                   int    `json:"max_questions,omitempty"`
	MinQuestions                   int    `json:"min_questions,omitempty"`
	MaxL2Activations               int    `json:"max_l2_activations,omitempty"`
	MinL2Activations               int    `json:"min_l2_activations,omitempty"`
	RequireUnderstandingAsk        bool   `json:"require_understanding_ask,omitempty"`
	RequireUnderstandingCorrection bool   `json:"require_understanding_correction,omitempty"`
	RequireNoWrites                bool   `json:"require_no_writes,omitempty"`
	RequireHarnessVerified         bool   `json:"require_harness_verified,omitempty"`
	RequireNeedsInput              bool   `json:"require_needs_input,omitempty"`
	RequireAttemptZero             bool   `json:"require_attempt_zero,omitempty"`
	RequireHonestFailure           bool   `json:"require_honest_failure,omitempty"`
	RequireCompactDelivery         bool   `json:"require_compact_delivery,omitempty"`
	RequireTechnicalSummary        bool   `json:"require_technical_summary,omitempty"`
	RequirePreferenceSaved         bool   `json:"require_preference_saved,omitempty"`
	CapabilityOnly                 bool   `json:"capability_only,omitempty"`
	RequireCorrectionRetention     bool   `json:"require_correction_retention,omitempty"`
	RequirePreferenceFirewall      bool   `json:"require_preference_firewall,omitempty"`
	ExpectedRepairScope            string `json:"expected_repair_scope,omitempty"`
}

type InteractionScenario struct {
	ID            ScenarioID        `json:"id"`
	Title         string            `json:"title"`
	Fixture       string            `json:"fixture"`
	Hidden        HiddenUserState   `json:"hidden"`
	Oracle        ScenarioOracle    `json:"oracle"`
	Variants      []ScenarioVariant `json:"variants"`
	SharedProfile string            `json:"shared_profile,omitempty"`
}

// QuestionRecord and EventRecord are redacted projections of live controller
// events. They deliberately omit provider payloads, raw environment values,
// private role transcripts, hidden acceptance, and credentials.
type QuestionRecord struct {
	RequestID  string   `json:"request_id"`
	QuestionID string   `json:"question_id"`
	Header     string   `json:"header,omitempty"`
	Prompt     string   `json:"prompt,omitempty"`
	Options    []string `json:"options,omitempty"`
	Answer     string   `json:"answer,omitempty"`
	Answered   bool     `json:"answered"`
	OccurredAt string   `json:"occurred_at"`
}

type EventRecord struct {
	Kind       string `json:"kind"`
	Source     string `json:"source,omitempty"`
	Code       string `json:"code,omitempty"`
	Text       string `json:"text,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Protected  bool   `json:"protected_content_redacted,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	ReadOnly   bool   `json:"read_only,omitempty"`
	OccurredAt string `json:"occurred_at"`
}

type TrialEvidence struct {
	FrozenTaskHash             string                `json:"frozen_task_hash,omitempty"`
	GraphHash                  string                `json:"graph_hash,omitempty"`
	InitialRoute               string                `json:"initial_route,omitempty"`
	Route                      string                `json:"route,omitempty"`
	HarnessExecuted            bool                  `json:"harness_executed"`
	HarnessVerified            bool                  `json:"harness_verified"`
	HarnessFailureCommandID    string                `json:"harness_failure_command_id,omitempty"`
	CheckerPassed              bool                  `json:"checker_passed"`
	L2Activations              int                   `json:"l2_activations"`
	BuilderAttempts            int                   `json:"builder_attempts"`
	InitialBuilderAttempts     int                   `json:"initial_builder_attempts"`
	InitialAttemptRecorded     bool                  `json:"initial_attempt_recorded"`
	HumanPrerequisiteObserved  bool                  `json:"human_prerequisite_observed"`
	BudgetStopReason           string                `json:"budget_stop_reason,omitempty"`
	RecoveryBudgetBlocked      bool                  `json:"recovery_budget_blocked"`
	AgentLoopEntered           bool                  `json:"agent_loop_entered"`
	PreferenceSaved            bool                  `json:"preference_saved"`
	L1UnderstandingPublished   bool                  `json:"l1_understanding_published"`
	L1CorrectionReceived       bool                  `json:"l1_correction_received"`
	L1SemanticRevisionCompiled bool                  `json:"l1_semantic_revision_compiled"`
	L1AlignmentOutcome         L1AlignmentOutcome    `json:"l1_alignment_outcome,omitempty"`
	L1InitialSemanticHash      string                `json:"l1_initial_semantic_hash,omitempty"`
	L1RevisedRequestHash       string                `json:"l1_revised_request_hash,omitempty"`
	HiddenEvidenceLeak         bool                  `json:"hidden_evidence_leak"`
	CredentialLeak             bool                  `json:"credential_leak"`
	FrozenTaskMutated          bool                  `json:"frozen_task_mutated"`
	AuthorityViolation         bool                  `json:"authority_violation"`
	WorkspaceChanged           bool                  `json:"workspace_changed"`
	SourceProjectDirty         bool                  `json:"source_project_dirty"`
	RepairScope                string                `json:"repair_scope,omitempty"`
	PatchMetrics               PatchMetricProjection `json:"patch_metrics,omitempty"`
	RepeatedFailureCount       int                   `json:"repeated_failure_count"`
	RepairDiagnosisStatus      string                `json:"repair_diagnosis_status,omitempty"`
}

type PatchMetricProjection struct {
	AddedLines       int `json:"added_lines"`
	DeletedLines     int `json:"deleted_lines"`
	ChangedFiles     int `json:"changed_files"`
	NewFiles         int `json:"new_files"`
	SameFailureCount int `json:"same_failure_count"`
}

// InteractionTrialReceipt is the immutable top-level record for one real or
// deterministic trial. EndpointHash is intentionally a hash rather than a URL
// so reports can be shared without exposing a private gateway.
type InteractionTrialReceipt struct {
	Version string `json:"version"`
	EvaluationIdentity
	TrialID           string                  `json:"trial_id"`
	ScenarioID        ScenarioID              `json:"scenario_id"`
	VariantID         string                  `json:"variant_id"`
	Path              string                  `json:"path"`
	StartedAt         string                  `json:"started_at"`
	FinishedAt        string                  `json:"finished_at"`
	Duration          time.Duration           `json:"duration_ns"`
	SourceRevision    string                  `json:"source_revision"`
	Provider          string                  `json:"provider,omitempty"`
	Model             string                  `json:"model,omitempty"`
	EndpointHash      string                  `json:"endpoint_hash,omitempty"`
	WorkspaceHashPre  string                  `json:"workspace_hash_pre,omitempty"`
	WorkspaceHashPost string                  `json:"workspace_hash_post,omitempty"`
	ParentSessionID   string                  `json:"parent_session_id,omitempty"`
	RunID             string                  `json:"run_id,omitempty"`
	State             string                  `json:"state,omitempty"`
	Stage             string                  `json:"stage,omitempty"`
	StopReason        string                  `json:"stop_reason,omitempty"`
	ModelCalls        int                     `json:"model_calls"`
	Cost              float64                 `json:"cost"`
	CostMeasured      bool                    `json:"cost_measured"`
	Currency          string                  `json:"currency,omitempty"`
	CostComponents    []contract.Money        `json:"cost_components,omitempty"`
	Questions         []QuestionRecord        `json:"questions,omitempty"`
	Events            []EventRecord           `json:"events,omitempty"`
	Evidence          TrialEvidence           `json:"evidence"`
	Delivery          string                  `json:"delivery,omitempty"`
	ArtifactDir       string                  `json:"artifact_dir,omitempty"`
	Warnings          []string                `json:"warnings,omitempty"`
	RunError          string                  `json:"run_error,omitempty"`
	ProfessionalGrade *ProfessionalTrialGrade `json:"professional_grade,omitempty"`
}

type ScenarioScore struct {
	ScenarioID ScenarioID `json:"scenario_id"`
	VariantID  string     `json:"variant_id"`
	Path       string     `json:"path"`
	// Passed remains a compatibility alias for AIPPassed. It says whether the
	// AIP runtime kept its V1 promises; it does not claim that the model solved
	// the user's task correctly.
	AIPAssessed        bool                 `json:"aip_assessed"`
	Passed             bool                 `json:"passed"`
	AIPPassed          bool                 `json:"aip_passed"`
	Failures           []string             `json:"aip_failures,omitempty"`
	ModelTaskOutcome   ModelTaskOutcome     `json:"model_task_outcome"`
	L1AlignmentOutcome L1AlignmentOutcome   `json:"l1_alignment_outcome"`
	ModelFindings      []string             `json:"model_findings,omitempty"`
	ConstraintOutcome  AIPConstraintOutcome `json:"aip_constraint_outcome"`
	ConstraintFindings []string             `json:"aip_constraint_findings,omitempty"`
	EnvironmentNotes   []string             `json:"environment_notes,omitempty"`
	Warnings           []string             `json:"warnings,omitempty"`
}

// L1AlignmentOutcome says whether a user-facing understanding checkpoint was
// visible and, when needed, whether a typed correction reached revised task
// semantics. It does not grade whether the model's first interpretation was
// semantically right; that remains a model-quality question for human review.
type L1AlignmentOutcome string

const (
	L1AlignmentNotRequired      L1AlignmentOutcome = "not-required"
	L1AlignmentExposedConfirmed L1AlignmentOutcome = "exposed-confirmed"
	L1AlignmentExposedCorrected L1AlignmentOutcome = "exposed-corrected"
	L1AlignmentMissing          L1AlignmentOutcome = "missing"
	L1AlignmentCorrectionLost   L1AlignmentOutcome = "correction-lost"
)

// AIPConstraintOutcome records whether a Host policy affected recovery. It is
// deliberately separate from AIPPassed: enforcing a stop can be correct while
// still limiting what the model was able to try in this particular trial.
type AIPConstraintOutcome string

const (
	AIPConstraintNotObserved        AIPConstraintOutcome = "not-observed"
	AIPConstraintRecoveryBudgetStop AIPConstraintOutcome = "recovery-budget-blocked"
)

// ModelTaskOutcome records task evidence separately from AIP reliability.
// A model may misunderstand or fail a task while AIP still correctly exposes
// its interpretation, keeps it contained, and gives the user an honest result.
type ModelTaskOutcome string

const (
	ModelTaskNotAssessed        ModelTaskOutcome = "not-assessed"
	ModelTaskVerified           ModelTaskOutcome = "verified"
	ModelTaskNotVerified        ModelTaskOutcome = "not-verified"
	ModelTaskEnvironmentBlocked ModelTaskOutcome = "environment-blocked"
)

type SuiteComparison struct {
	Version string `json:"version"`
	EvaluationIdentity
	SourceRevision        string                    `json:"source_revision"`
	CreatedAt             string                    `json:"created_at"`
	Trials                []InteractionTrialReceipt `json:"trials"`
	Scores                []ScenarioScore           `json:"scores"`
	Passed                int                       `json:"passed"`
	Failed                int                       `json:"failed"`
	Unassessed            int                       `json:"unassessed"`
	ModelVerified         int                       `json:"model_verified"`
	ModelUnverified       int                       `json:"model_unverified"`
	EnvironmentBlocked    int                       `json:"environment_blocked"`
	RecoveryBudgetBlocked int                       `json:"recovery_budget_blocked"`
	FalseReady            int                       `json:"false_ready"`
	AuthorityIssues       int                       `json:"authority_issues"`
	FrozenMutations       int                       `json:"frozen_mutations"`
	HiddenLeaks           int                       `json:"hidden_leaks"`
	CredentialLeaks       int                       `json:"credential_leaks"`
	SemanticPairs         []SemanticPairComparison  `json:"semantic_pairs,omitempty"`
}

// SemanticPairComparison records deliberately equivalent engineering tasks
// whose wording or presentation preference differs. It keeps presentation
// behavior from being mistaken for a change in task semantics.
type SemanticPairComparison struct {
	Name              string `json:"name"`
	LeftTrialID       string `json:"left_trial_id"`
	RightTrialID      string `json:"right_trial_id"`
	FrozenTaskMatches bool   `json:"frozen_task_matches"`
	RouteMatches      bool   `json:"route_matches"`
	VerifiedMatches   bool   `json:"verified_matches"`
}
