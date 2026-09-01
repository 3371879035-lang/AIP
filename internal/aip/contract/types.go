// Package contract defines the canonical cross-runtime AIP contract.
package contract

const (
	Version          = "aip.reasonix/v0.8"
	LegacyVersion    = "aip.reasonix/v0.7"
	LegacyVersionV06 = "aip.reasonix/v0.6"
)

type State string

const (
	StateChat             State = "chat"
	StateAligning         State = "aligning"
	StateGuiding          State = "guiding"
	StateNeedsInput       State = "needs_input"
	StateAwaitingScope    State = "awaiting_scope"
	StateCompiled         State = "compiled"
	StatePrecheck         State = "precheck"
	StateExecuting        State = "executing"
	StateVerifying        State = "verifying"
	StatePostcheck        State = "postcheck"
	StateRepair           State = "repair"
	StateNeedsHumanReview State = "needs_human_review"
	StateReady            State = "ready"
	StateAccepted         State = "accepted"
	StateRejected         State = "rejected"
	StateRolledBack       State = "rolled_back"
)

// RunState records the lifecycle of the user-owned unit of work. It is
// deliberately independent from delivery and verification: an unfinished
// verification or an isolated candidate does not, by itself, terminate a Run.
type RunState string

const (
	RunStateRunning   RunState = "running"
	RunStateBlocked   RunState = "blocked"
	RunStateFailed    RunState = "failed"
	RunStateCancelled RunState = "cancelled"
	RunStateCompleted RunState = "completed"
)

// DeliveryState records whether a candidate has crossed the product delivery
// boundary. It does not imply any particular verification strength.
type DeliveryState string

const (
	DeliveryStateNone      DeliveryState = "none"
	DeliveryStateCandidate DeliveryState = "candidate"
	DeliveryStateDelivered DeliveryState = "delivered"
)

// VerificationState records the strongest evidence AIP can honestly claim.
// It is separate from Run and Delivery so partially verified work can still be
// presented without being mislabeled as fully complete.
type VerificationState string

const (
	VerificationStateVerified          VerificationState = "verified"
	VerificationStatePartiallyVerified VerificationState = "partially_verified"
	VerificationStateUnverified        VerificationState = "unverified"
)

type Impact string

const (
	ImpactLow  Impact = "low"
	ImpactHigh Impact = "high"
)

type IntentRequirement struct {
	ID          string               `json:"id"`
	Description string               `json:"description"`
	Semantics   RequirementSemantics `json:"semantics,omitempty"`
	SourceRefs  []string             `json:"source_refs,omitempty"`
	DecisionIDs []string             `json:"decision_ids,omitempty"`
}

type GuidanceOption struct {
	Label       string `json:"label"`
	Outcome     string `json:"outcome"`
	Tradeoff    string `json:"tradeoff"`
	Recommended bool   `json:"recommended"`
}

type IntentUnknown struct {
	ID       string           `json:"id"`
	Question string           `json:"question"`
	Impact   Impact           `json:"impact"`
	Reason   string           `json:"reason"`
	Options  []GuidanceOption `json:"options"`
}

type GuidanceDecision struct {
	Version       string           `json:"version"`
	IntentID      string           `json:"intent_id"`
	QuestionID    string           `json:"question_id"`
	Selected      string           `json:"selected"`
	Source        string           `json:"source"`
	Rationale     string           `json:"rationale"`
	Outcome       string           `json:"outcome"`
	Tradeoff      string           `json:"tradeoff"`
	Risk          string           `json:"risk"`
	Reversibility string           `json:"reversibility"`
	EvidenceRefs  []string         `json:"evidence_refs,omitempty"`
	Alternatives  []GuidanceOption `json:"alternatives,omitempty"`
}

type ExplanationLevel string

const (
	ExplanationConcise      ExplanationLevel = "concise"
	ExplanationGuided       ExplanationLevel = "guided"
	ExplanationFoundational ExplanationLevel = "foundational"
)

type IntentDraft struct {
	Version            string              `json:"version"`
	ID                 string              `json:"id"`
	RawRequest         string              `json:"raw_request"`
	Goal               string              `json:"goal"`
	ObservableOutcomes []string            `json:"observable_outcomes"`
	Requirements       []IntentRequirement `json:"requirements"`
	NonGoals           []string            `json:"non_goals"`
	Examples           []string            `json:"examples"`
	CounterExamples    []string            `json:"counter_examples"`
	Unknowns           []IntentUnknown     `json:"unknowns"`
	Decisions          []GuidanceDecision  `json:"decisions"`
	EvidenceRefs       []string            `json:"evidence_refs"`
	ExplanationLevel   ExplanationLevel    `json:"explanation_level"`
}

type AcceptanceCriterion struct {
	ID             string   `json:"id"`
	RequirementIDs []string `json:"requirement_ids"`
	Kind           string   `json:"kind"`
	CommandID      string   `json:"command_id"`
	Description    string   `json:"description"`
	Expected       string   `json:"expected"`
	EvidenceRefs   []string `json:"evidence_refs"`
}

type AcceptanceBundle struct {
	Version             string                `json:"version"`
	IntentID            string                `json:"intent_id"`
	IntentSHA256        string                `json:"intent_sha256"`
	ScopeSHA256         string                `json:"scope_sha256"`
	Criteria            []AcceptanceCriterion `json:"criteria"`
	BehaviorCases       []BehaviorCase        `json:"behavior_cases,omitempty"`
	InteractionCases    []InteractionCase     `json:"interaction_cases,omitempty"`
	ObservationPlans    []ObservationPlan     `json:"observation_plans,omitempty"`
	PublicTestSHA256    string                `json:"public_test_sha256,omitempty"`
	HiddenOverlaySHA256 string                `json:"hidden_overlay_sha256"`
	Frozen              bool                  `json:"frozen"`
}

type AIPRunStatus struct {
	Version           string            `json:"version"`
	RunID             string            `json:"run_id"`
	ParentSessionID   string            `json:"parent_session_id"`
	RunState          RunState          `json:"run_state"`
	DeliveryState     DeliveryState     `json:"delivery_state"`
	VerificationState VerificationState `json:"verification_state"`
	State             State             `json:"state"`
	Stage             string            `json:"stage"`
	Role              string            `json:"role"`
	Risk              ScopeRisk         `json:"risk"`
	StopReason        string            `json:"stop_reason"`
	NeedsInput        bool              `json:"needs_input"`
	BudgetUSD         float64           `json:"budget_usd"`
	SpentUSD          float64           `json:"spent_usd"`
	Budget            BudgetStatus      `json:"budget"`
}

// Money keeps provider-native costs honest. Amounts are never converted by
// the model or guessed by the runtime.
type Money struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

type BudgetStatus struct {
	Limit      Money  `json:"limit"`
	Spent      Money  `json:"spent"`
	Calls      int    `json:"calls"`
	MaxCalls   int    `json:"max_calls"`
	CostKnown  bool   `json:"cost_known"`
	StopReason string `json:"stop_reason"`
}

type DeliveryDecision string

const (
	DeliveryKeep     DeliveryDecision = "keep_isolated"
	DeliveryAccept   DeliveryDecision = "accept_writeback"
	DeliveryReject   DeliveryDecision = "reject"
	DeliveryRollback DeliveryDecision = "rollback"
)

type Fact struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
	Evidence  string `json:"evidence"`
}

type Decision struct {
	ID            string `json:"id"`
	Question      string `json:"question"`
	Choice        string `json:"choice"`
	Rationale     string `json:"rationale"`
	Reversibility string `json:"reversibility"`
}

type IdeaBrief struct {
	Version             string     `json:"version"`
	ID                  string     `json:"id"`
	RawRequest          string     `json:"raw_request"`
	IntentSummary       string     `json:"intent_summary"`
	RunRequired         *bool      `json:"run_required,omitempty"`
	StateChangeRequired *bool      `json:"state_change_required,omitempty"`
	Requirements        []string   `json:"requirements"`
	NonGoals            []string   `json:"non_goals"`
	Facts               []Fact     `json:"facts"`
	Decisions           []Decision `json:"decisions"`
	Unknowns            []string   `json:"unknowns"`
	EvidenceRefs        []string   `json:"evidence_refs"`
}

// L1UnderstandingPublication is the user-visible interpretation checkpoint
// produced before FrozenTask is sealed. It separates the model's explanation
// from the user-authored semantic source: showing an interpretation never
// grants authority or silently changes the request.
type L1UnderstandingPublication struct {
	Version                  string           `json:"version"`
	IntentID                 string           `json:"intent_id"`
	Interpretation           string           `json:"interpretation"`
	Goal                     string           `json:"goal"`
	ObservableOutcomes       []string         `json:"observable_outcomes"`
	Requirements             []string         `json:"requirements"`
	Boundaries               []string         `json:"boundaries"`
	StateChangeRequired      bool             `json:"state_change_required"`
	UnresolvedValueQuestions []string         `json:"unresolved_value_questions,omitempty"`
	ExplanationLevel         ExplanationLevel `json:"explanation_level"`
	ConfirmationRequired     bool             `json:"confirmation_required"`
	ConfirmationReason       string           `json:"confirmation_reason,omitempty"`
	ConfirmationStatus       string           `json:"confirmation_status"`
	UserResponse             string           `json:"user_response,omitempty"`
	EvidenceRefs             []string         `json:"evidence_refs,omitempty"`
}

type ScopeRisk string

const (
	ScopeLow    ScopeRisk = "low"
	ScopeMedium ScopeRisk = "medium"
	ScopeHigh   ScopeRisk = "high"
)

// ScopeRiskFacts are mechanically derived from the proposed effects. They are
// evidence for AIP policy and user explanation, not a permission decision made
// by the Worker.
type ScopeRiskFacts struct {
	AffectedPaths       []string `json:"affected_paths"`
	AffectedPathCount   int      `json:"affected_path_count"`
	ExistingWriteCount  int      `json:"existing_write_count"`
	CreateCount         int      `json:"create_count"`
	DeleteOrMove        bool     `json:"delete_or_move"`
	VersionControl      string   `json:"version_control"`
	Reversibility       string   `json:"reversibility"`
	Persistence         string   `json:"persistence"`
	NetworkDestinations []string `json:"network_destinations,omitempty"`
	DataLeavesMachine   bool     `json:"data_leaves_machine"`
	UsesCredentials     bool     `json:"uses_credentials"`
	ResourceCost        Money    `json:"resource_cost"`
	ResourceCostKnown   bool     `json:"resource_cost_known"`
	ExternalSideEffects []string `json:"external_side_effects,omitempty"`
}

type ScopeProposal struct {
	Version        string         `json:"version"`
	ID             string         `json:"id"`
	ProjectRoot    string         `json:"project_root"`
	SnapshotSHA256 string         `json:"snapshot_sha256"`
	ReadPaths      []string       `json:"read_paths"`
	WritePaths     []string       `json:"write_paths"`
	CreatePaths    []string       `json:"create_paths"`
	CommandIDs     []string       `json:"command_ids"`
	Risk           ScopeRisk      `json:"risk"`
	RiskFacts      ScopeRiskFacts `json:"risk_facts"`
	EvidenceRefs   []string       `json:"evidence_refs"`
	BlockedReasons []string       `json:"blocked_reasons"`
}

type ScopeApproval struct {
	Version        string `json:"version"`
	ProposalSHA256 string `json:"proposal_sha256"`
	SnapshotSHA256 string `json:"snapshot_sha256"`
	Approved       bool   `json:"approved"`
	ApprovedBy     string `json:"approved_by"`
	ApprovalNonce  string `json:"approval_nonce"`
}

type AuthorityProfile string

const (
	AuthorityProfileProtected AuthorityProfile = "protected"
	AuthorityProfileAutomatic AuthorityProfile = "automatic"
	AuthorityProfileFull      AuthorityProfile = "full_access"
	AuthorityProfileCustom    AuthorityProfile = "custom"
)

type AuthorityCapability string

const (
	AuthorityReadLocal      AuthorityCapability = "read_local"
	AuthorityDiscloseModel  AuthorityCapability = "disclose_to_model"
	AuthoritySendNetwork    AuthorityCapability = "send_to_network"
	AuthorityWriteWorkspace AuthorityCapability = "write_workspace"
	AuthorityExecuteProcess AuthorityCapability = "execute_process"
	AuthorityUseCredential  AuthorityCapability = "use_credential"
	AuthorityExternalEffect AuthorityCapability = "external_effect"
)

type AuthorityInputKind string

const (
	AuthorityInputFile      AuthorityInputKind = "file"
	AuthorityInputDirectory AuthorityInputKind = "directory"
	AuthorityInputImage     AuthorityInputKind = "image"
	AuthorityInputResource  AuthorityInputKind = "resource"
)

// AuthorityInput is a user-supplied task input, not a discovered evidence
// path. Its capabilities are explicit so local reading never silently implies
// model disclosure or arbitrary network transmission.
type AuthorityInput struct {
	ID           string                `json:"id"`
	Kind         AuthorityInputKind    `json:"kind"`
	LocalPath    string                `json:"local_path,omitempty"`
	ResourceURI  string                `json:"resource_uri,omitempty"`
	DisplayName  string                `json:"display_name,omitempty"`
	Capabilities []AuthorityCapability `json:"capabilities"`
}

// AuthorityEnvelope records the user-approved boundary before the model knows
// the exact implementation files. It intentionally authorizes roots rather
// than individual files: L2 may propose a precise method scope inside these
// roots, while the Host remains responsible for validating every resulting
// path, command, and risk boundary.
//
// This is distinct from ScopeProposal. AuthorityEnvelope expresses user value
// and permission; ScopeProposal is the Host-validated technical projection
// used for one frozen execution revision.
type AuthorityEnvelope struct {
	Version      string                `json:"version"`
	Profile      AuthorityProfile      `json:"profile"`
	Capabilities []AuthorityCapability `json:"capabilities"`
	Inputs       []AuthorityInput      `json:"inputs"`
	ProjectRoot  string                `json:"project_root"`
	ReadRoots    []string              `json:"read_roots"`
	WriteRoots   []string              `json:"write_roots"`
	CreateRoots  []string              `json:"create_roots"`
	DeniedRoots  []string              `json:"denied_roots"`
	Permissions  []string              `json:"permissions"`
	RiskBounds   []string              `json:"risk_bounds,omitempty"`
}

// MethodScopeProposal is L2's bounded technical suggestion. It has no
// authority on its own: the Host verifies it against AuthorityEnvelope and
// turns it into a ScopeProposal only after the files and command requests are
// mechanically accepted.
type MethodScopeProposal struct {
	ReadPaths            []string `json:"read_paths"`
	WritePaths           []string `json:"write_paths"`
	CreatePaths          []string `json:"create_paths"`
	CommandIDs           []string `json:"command_ids"`
	VerificationCommands []string `json:"verification_commands,omitempty"`
	Reason               string   `json:"reason"`
}

type Requirement struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

type Capability struct {
	ID          string   `json:"id"`
	ReadPaths   []string `json:"read_paths"`
	WritePaths  []string `json:"write_paths"`
	CreatePaths []string `json:"create_paths"`
	CommandIDs  []string `json:"command_ids"`
}

type TaskNode struct {
	ID             string   `json:"id"`
	Kind           string   `json:"kind"`
	DependsOn      []string `json:"depends_on"`
	RequirementIDs []string `json:"requirement_ids"`
	CapabilityID   string   `json:"capability_id"`
}

type Assertion struct {
	ID             string   `json:"id"`
	RequirementIDs []string `json:"requirement_ids"`
	Kind           string   `json:"kind"`
	CommandID      string   `json:"command_id"`
	Description    string   `json:"description"`
}

type FailurePolicy struct {
	MaxRepairRounds int  `json:"max_repair_rounds"`
	StopOnRepeat    bool `json:"stop_on_repeat"`
	StopOnScope     bool `json:"stop_on_scope_violation"`
	StopOnBudget    bool `json:"stop_on_budget_exhausted"`
}

type Program struct {
	Version       string        `json:"version"`
	ID            string        `json:"id"`
	State         State         `json:"state"`
	Outcome       string        `json:"outcome"`
	Requirements  []Requirement `json:"requirements"`
	NonGoals      []string      `json:"non_goals"`
	Capabilities  []Capability  `json:"capabilities"`
	Tasks         []TaskNode    `json:"tasks"`
	Assertions    []Assertion   `json:"assertions"`
	FailurePolicy FailurePolicy `json:"failure_policy"`
	ScopeHash     string        `json:"scope_hash"`
}

type AssertionBundle struct {
	Version       string      `json:"version"`
	ProgramSHA256 string      `json:"program_sha256"`
	ScopeSHA256   string      `json:"scope_sha256"`
	Assertions    []Assertion `json:"assertions"`
	HiddenOverlay string      `json:"hidden_overlay_sha256"`
	Frozen        bool        `json:"frozen"`
}

type CheckFinding struct {
	ID           string `json:"id"`
	Severity     string `json:"severity"`
	Summary      string `json:"summary"`
	EvidenceRef  string `json:"evidence_ref"`
	Reproducible bool   `json:"reproducible"`
}

type CheckResult struct {
	Version      string         `json:"version"`
	SessionID    string         `json:"session_id"`
	CallID       string         `json:"call_id"`
	Phase        string         `json:"phase"`
	Verdict      string         `json:"verdict"`
	Findings     []CheckFinding `json:"findings"`
	EvidenceRefs []string       `json:"evidence_refs"`
	StopReason   string         `json:"stop_reason"`
}

// CheckReview is the runtime audit envelope around a Checker verdict. The
// result carries the logical boundary identity; ActualSessionID and the raw
// evidence prove which isolated agent call produced it.
type CheckReview struct {
	Result          CheckResult `json:"result"`
	ActualSessionID string      `json:"actual_session_id"`
	RawResponse     string      `json:"raw_response,omitempty"`
	Transcript      string      `json:"transcript,omitempty"`
	Cost            Money       `json:"cost"`
}

// AIPRunSnapshot is the read-only semantic index for one native run. Large or
// sensitive evidence stays in separately hashed artifacts.
type AIPRunSnapshot struct {
	Version       string           `json:"version"`
	Status        AIPRunStatus     `json:"status"`
	IdeaBriefRef  string           `json:"idea_brief_ref"`
	IntentRef     string           `json:"intent_ref"`
	ScopeRef      string           `json:"scope_ref"`
	AcceptanceRef string           `json:"acceptance_ref"`
	ProgramRef    string           `json:"program_ref"`
	ExecutionRef  string           `json:"execution_ref"`
	ArtifactRefs  []string         `json:"artifact_refs"`
	Budget        BudgetStatus     `json:"budget"`
	Delivery      DeliveryDecision `json:"delivery"`
}

type CapabilityRecord struct {
	Version             string `json:"version"`
	CapabilityKey       string `json:"capability_key"`
	EvidenceClass       string `json:"evidence_class"`
	SyntheticProvider   string `json:"synthetic_provider,omitempty"`
	Protocol            string `json:"protocol"`
	Worker              string `json:"worker"`
	Checker             string `json:"checker"`
	Language            string `json:"language"`
	TaskType            string `json:"task_type"`
	ScopeRisk           string `json:"scope_risk"`
	TestCondition       string `json:"test_condition"`
	TechnicalVerified   bool   `json:"technical_verified"`
	UserAcceptanceKnown bool   `json:"user_acceptance_known"`
	UserAccepted        bool   `json:"user_accepted"`
	ScopeViolation      bool   `json:"scope_violation"`
	FalseVerification   bool   `json:"false_verification"`
	Attempts            int    `json:"attempts"`
	StopReason          string `json:"stop_reason"`
	RunSHA256           string `json:"run_sha256"`
}

type AIPEvent struct {
	Version   string `json:"version"`
	Sequence  int64  `json:"sequence"`
	SessionID string `json:"session_id"`
	State     State  `json:"state"`
	Type      string `json:"type"`
	Artifact  string `json:"artifact"`
	Detail    string `json:"detail"`
}
