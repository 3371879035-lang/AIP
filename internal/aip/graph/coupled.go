package graph

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// L3OutcomePublication is the only execution feedback that leaves the worker
// lane. It intentionally contains observed results and artifact references,
// never the Builder transcript or hidden overlay source.
type L3OutcomePublication struct {
	TaskHash            string       `json:"task_hash"`
	RevisionHash        string       `json:"revision_hash"`
	Attempt             int          `json:"attempt"`
	Goal                string       `json:"goal,omitempty"`
	ObservableOutcomes  []string     `json:"observable_outcomes,omitempty"`
	Requirements        []string     `json:"requirements,omitempty"`
	NonGoals            []string     `json:"non_goals,omitempty"`
	PriorCanonicalDiffs []string     `json:"prior_canonical_diffs,omitempty"`
	PatchMetrics        PatchMetrics `json:"patch_metrics"`
	// MethodSummary is retained only to decode historical receipts. New
	// publications leave it empty so diagnosis cannot inherit Builder rationale.
	MethodSummary       string                             `json:"method_summary,omitempty"`
	PatchHash           string                             `json:"patch_hash,omitempty"`
	CanonicalDiff       string                             `json:"canonical_diff,omitempty"`
	DiffTruncated       bool                               `json:"diff_truncated,omitempty"`
	ProjectPaths        []string                           `json:"project_paths,omitempty"`
	ChangedPaths        []string                           `json:"changed_paths,omitempty"`
	WorkerChangedPaths  []string                           `json:"worker_changed_paths,omitempty"`
	AcceptancePaths     []string                           `json:"acceptance_paths,omitempty"`
	ScopeValid          bool                               `json:"scope_valid"`
	ScopeFindings       []string                           `json:"scope_findings,omitempty"`
	Commands            []PublicCommandEvidence            `json:"commands,omitempty"`
	Observations        []PublicObservationEvidence        `json:"observations,omitempty"`
	CandidateCheckpoint *PublicCandidateCheckpointEvidence `json:"candidate_checkpoint,omitempty"`
	TargetLifecycle     []TargetLifecycle                  `json:"target_lifecycle,omitempty"`
	Inspection          *OutcomeInspectionReceipt          `json:"inspection,omitempty"`
	CheckerVerdict      string                             `json:"checker_verdict,omitempty"`
	TechnicalPass       bool                               `json:"technical_pass"`
	FailureFingerprint  string                             `json:"failure_fingerprint,omitempty"`
	StopReason          string                             `json:"stop_reason,omitempty"`
	Findings            []string                           `json:"findings,omitempty"`
	EvidenceIDs         []string                           `json:"evidence_ids"`
}

type PublicObservationEvidence struct {
	PlanID          string `json:"plan_id"`
	Target          string `json:"target,omitempty"`
	Observer        string `json:"observer,omitempty"`
	ObserverVersion string `json:"observer_version,omitempty"`
	Status          string `json:"status,omitempty"`
	Passed          bool   `json:"passed"`
	ManualReview    bool   `json:"manual_review"`
	CaseCount       int    `json:"case_count"`
	PassedCaseCount int    `json:"passed_case_count"`
	StopReason      string `json:"stop_reason,omitempty"`
}

// PublicCommandEvidence contains the mechanical status of a public command and
// independent bounded, credential-redacted stdout and stderr projections.
// Command text, unbounded output, and hidden-test evidence remain inside the
// Harness store.
type PublicCommandEvidence struct {
	ID                 string                            `json:"id"`
	ExitCode           int                               `json:"exit_code"`
	TimedOut           bool                              `json:"timed_out"`
	DurationMS         int64                             `json:"duration_ms"`
	Stdout             string                            `json:"stdout,omitempty"`
	Stderr             string                            `json:"stderr,omitempty"`
	RuntimeEnvironment *PublicRuntimeEnvironmentEvidence `json:"runtime_environment,omitempty"`
}

// PublicCandidateCheckpointEvidence proves which cumulative candidate the
// Host retained without exposing its patch bytes or artifact location.
type PublicCandidateCheckpointEvidence struct {
	Attempt               int               `json:"attempt"`
	BaselineSnapshotHash  string            `json:"baseline_snapshot_hash,omitempty"`
	CumulativePatchSHA256 string            `json:"cumulative_patch_sha256,omitempty"`
	ChangedPaths          []string          `json:"changed_paths,omitempty"`
	TargetLifecycle       []TargetLifecycle `json:"target_lifecycle,omitempty"`
	VerificationStatus    string            `json:"verification_status,omitempty"`
}

type RepairScope string

const (
	RepairNoChange   RepairScope = "no-change"
	RepairLocal      RepairScope = "local"
	RepairStructural RepairScope = "structural"
	RepairNonCode    RepairScope = "non-code"
	RepairSemantic   RepairScope = "semantic"
	RepairUnknown    RepairScope = "unknown"
)

type PatchMetrics struct {
	AddedLines       int `json:"added_lines"`
	DeletedLines     int `json:"deleted_lines"`
	ChangedFiles     int `json:"changed_files"`
	NewFiles         int `json:"new_files"`
	SameFailureCount int `json:"same_failure_count"`
}

// FailureClass is a bounded diagnosis category. It helps L1 decide whether
// another code edit is justified without treating the model's diagnosis as a
// Harness fact.
type FailureClass string

const (
	FailureImplementation FailureClass = "implementation"
	FailureRuntimePath    FailureClass = "runtime-path"
	FailureDependency     FailureClass = "dependency"
	FailurePlatform       FailureClass = "platform"
	FailureAcceptance     FailureClass = "acceptance"
	FailureUserValue      FailureClass = "user-value"
	FailureUnknown        FailureClass = "unknown"
)

type FailureEvidenceAssessment struct {
	FailureClass                  FailureClass `json:"failure_class"`
	RepairScope                   RepairScope  `json:"repair_scope,omitempty"`
	EvidenceSufficient            bool         `json:"evidence_sufficient"`
	CompetingExplanations         []string     `json:"competing_explanations,omitempty"`
	MissingDiscriminatingEvidence []string     `json:"missing_discriminating_evidence,omitempty"`
	RecommendedAction             string       `json:"recommended_action"`
	CodeChangeRequired            bool         `json:"code_change_required"`
	EvidenceIDs                   []string     `json:"evidence_ids"`
}

// OutcomeInspectionReceipt is a deterministic Host-only reconstruction of
// already-published evidence. It never opens arbitrary runtime files or calls
// a model, so it cannot alter the workspace or consume a Builder attempt.
type OutcomeInspectionReceipt struct {
	Attempt         int                                `json:"attempt"`
	InputHash       string                             `json:"input_hash"`
	Checkpoint      *PublicCandidateCheckpointEvidence `json:"checkpoint,omitempty"`
	TargetLifecycle []TargetLifecycle                  `json:"target_lifecycle,omitempty"`
	Commands        []PublicCommandEvidence            `json:"commands,omitempty"`
	Findings        []string                           `json:"findings,omitempty"`
	EvidenceIDs     []string                           `json:"evidence_ids"`
}

type L2CriticRecord struct {
	PublicationHash string                     `json:"publication_hash"`
	Targets         []string                   `json:"targets"`
	Findings        []string                   `json:"findings"`
	Alternatives    []string                   `json:"alternatives,omitempty"`
	Recommendation  string                     `json:"recommendation"`
	EvidenceIDs     []string                   `json:"evidence_ids"`
	Assessment      *FailureEvidenceAssessment `json:"failure_evidence_assessment,omitempty"`
}

type L1ArbitrationRecord struct {
	PublicationHash    string   `json:"publication_hash"`
	CriticHash         string   `json:"critic_hash"`
	Decision           string   `json:"decision"`
	ProposedDecision   string   `json:"proposed_decision,omitempty"`
	Reason             string   `json:"reason"`
	HostOverrideReason string   `json:"host_override_reason,omitempty"`
	EvidenceIDs        []string `json:"evidence_ids"`
	Context            string   `json:"context,omitempty"`
}

// L2ReplanRecord is produced by a fresh L2 responsibility session after L1
// has selected replan_l2. It may choose only an already-hosted recovery edge;
// it cannot change frozen semantics, acceptance, scope, or authority.
type L2ReplanRecord struct {
	PublicationHash    string            `json:"publication_hash"`
	CriticHash         string            `json:"critic_hash"`
	ArbitrationHash    string            `json:"arbitration_hash"`
	Action             string            `json:"action"`
	ProposedAction     string            `json:"proposed_action,omitempty"`
	Reason             string            `json:"reason"`
	HostOverrideReason string            `json:"host_override_reason,omitempty"`
	Instructions       string            `json:"l3_advisory_context,omitempty"`
	EvidenceIDs        []string          `json:"evidence_ids"`
	Recovery           *RecoveryProposal `json:"recovery_proposal,omitempty"`
}

type ClaimStatus string

const (
	ClaimVerified ClaimStatus = "verified"
	ClaimPartial  ClaimStatus = "partial"
	ClaimUnknown  ClaimStatus = "unknown"
	ClaimFailed   ClaimStatus = "failed"
)

type DeliveryClaim struct {
	Statement   string      `json:"statement"`
	Status      ClaimStatus `json:"status"`
	EvidenceIDs []string    `json:"evidence_ids"`
}

type DeliveryWorkKind string

const (
	DeliveryGreenfield   DeliveryWorkKind = "greenfield"
	DeliveryModification DeliveryWorkKind = "modification"
	DeliveryMixed        DeliveryWorkKind = "mixed"
)

type DeliveryForecast struct {
	CapabilityKey     string   `json:"capability_key,omitempty"`
	Model             string   `json:"model,omitempty"`
	Low               float64  `json:"low"`
	High              float64  `json:"high"`
	Basis             []string `json:"basis,omitempty"`
	Assumptions       []string `json:"assumptions,omitempty"`
	FailureFactors    []string `json:"failure_factors,omitempty"`
	RecordedBeforeRun bool     `json:"recorded_before_run"`
	HistoricalSamples int      `json:"historical_samples"`
}

type L1DeliveryContext struct {
	WorkKind         DeliveryWorkKind `json:"work_kind"`
	Goal             string           `json:"goal"`
	Requirements     []string         `json:"requirements,omitempty"`
	NonGoals         []string         `json:"non_goals,omitempty"`
	WritePaths       []string         `json:"write_paths,omitempty"`
	CreatePaths      []string         `json:"create_paths,omitempty"`
	ExplanationStyle string           `json:"explanation_style,omitempty"`
	DeliveryStyle    string           `json:"delivery_style,omitempty"`
	Forecast         DeliveryForecast `json:"pre_run_forecast"`
}

type DeliveryModule struct {
	Name        string   `json:"name"`
	Purpose     string   `json:"purpose"`
	Files       []string `json:"files"`
	Functions   []string `json:"functions"`
	EvidenceIDs []string `json:"evidence_ids,omitempty"`
}

type DeliveryFileChange struct {
	Path        string   `json:"path"`
	ChangeKind  string   `json:"change_kind"`
	Purpose     string   `json:"purpose"`
	Locations   []string `json:"locations,omitempty"`
	Details     []string `json:"details"`
	UserImpact  []string `json:"user_impact,omitempty"`
	EvidenceIDs []string `json:"evidence_ids,omitempty"`
}

type DeliveryDecision struct {
	Choice        string   `json:"choice"`
	Why           string   `json:"why"`
	Basis         []string `json:"basis"`
	Benefits      []string `json:"benefits"`
	Drawbacks     []string `json:"drawbacks"`
	Alternatives  []string `json:"alternatives,omitempty"`
	Risks         []string `json:"risks"`
	Mitigations   []string `json:"mitigations"`
	Reversibility string   `json:"reversibility"`
	EvidenceIDs   []string `json:"evidence_ids,omitempty"`
}

// L1DeliveryReport is an evidence-bound explanation for a person. It never
// owns the ready state: DeliverGate still checks Harness and Checker.
type L1DeliveryReport struct {
	WorkKind           DeliveryWorkKind     `json:"work_kind,omitempty"`
	Summary            string               `json:"summary,omitempty"`
	Modules            []DeliveryModule     `json:"modules,omitempty"`
	FileChanges        []DeliveryFileChange `json:"file_changes,omitempty"`
	VerificationAssets []DeliveryFileChange `json:"verification_assets,omitempty"`
	Decisions          []DeliveryDecision   `json:"decisions,omitempty"`
	Forecast           DeliveryForecast     `json:"pre_run_forecast,omitempty"`
	Claims             []DeliveryClaim      `json:"claims"`
	Risks              []string             `json:"risks,omitempty"`
	Rollback           string               `json:"rollback,omitempty"`
	EvidenceIDs        []string             `json:"evidence_ids"`
}

func ValidateDeliveryExplanation(report L1DeliveryReport, context L1DeliveryContext, publication L3OutcomePublication) error {
	if context.WorkKind == "" {
		return nil
	}
	if report.WorkKind != context.WorkKind || strings.TrimSpace(report.Summary) == "" {
		return fmt.Errorf("L1 delivery requires the host work kind and a human summary")
	}
	workerChanged, acceptanceChanged := deliveryChangedPathSets(publication)
	if len(workerChanged) > 0 && len(report.FileChanges) == 0 {
		return fmt.Errorf("L1 delivery requires concrete Worker file changes")
	}
	if len(acceptanceChanged) > 0 && len(report.VerificationAssets) == 0 {
		return fmt.Errorf("L1 delivery requires the Verifier-owned acceptance assets to be explained separately")
	}
	if (context.WorkKind == DeliveryGreenfield || context.WorkKind == DeliveryMixed) && len(workerChanged) > 0 && len(report.Modules) == 0 {
		return fmt.Errorf("greenfield L1 delivery requires code modules")
	}
	allowedEvidence := map[string]bool{}
	for _, id := range publication.EvidenceIDs {
		allowedEvidence[strings.TrimSpace(id)] = true
	}
	validateEvidence := func(ids []string) error {
		for _, id := range ids {
			if !allowedEvidence[strings.TrimSpace(id)] {
				return fmt.Errorf("L1 delivery referenced unavailable evidence %q", id)
			}
		}
		return nil
	}
	validatePath := func(path string, allowed map[string]bool, kind string) error {
		path = strings.TrimSpace(path)
		if path == "" || !allowed[path] {
			return fmt.Errorf("L1 delivery referenced unavailable %s %q", kind, path)
		}
		return nil
	}
	for _, module := range report.Modules {
		if strings.TrimSpace(module.Name) == "" || strings.TrimSpace(module.Purpose) == "" || len(module.Files) == 0 || len(module.Functions) == 0 {
			return fmt.Errorf("L1 delivery module is incomplete")
		}
		for _, path := range module.Files {
			if err := validatePath(path, workerChanged, "Worker file"); err != nil {
				return err
			}
		}
		if err := validateEvidence(module.EvidenceIDs); err != nil {
			return err
		}
	}
	explained := map[string]bool{}
	for _, change := range report.FileChanges {
		if err := validatePath(change.Path, workerChanged, "Worker file"); err != nil {
			return err
		}
		explained[strings.TrimSpace(change.Path)] = true
		if strings.TrimSpace(change.ChangeKind) == "" || strings.TrimSpace(change.Purpose) == "" || len(change.Details) == 0 {
			return fmt.Errorf("L1 delivery file change %q is incomplete", change.Path)
		}
		if strings.EqualFold(strings.TrimSpace(change.ChangeKind), "modified") && len(change.Locations) == 0 {
			return fmt.Errorf("modified file %q requires code locations", change.Path)
		}
		if err := validateEvidence(change.EvidenceIDs); err != nil {
			return err
		}
	}
	for path := range workerChanged {
		if !explained[path] {
			return fmt.Errorf("L1 delivery omitted Worker file %q", path)
		}
	}
	verificationExplained := map[string]bool{}
	for _, asset := range report.VerificationAssets {
		if err := validatePath(asset.Path, acceptanceChanged, "Verifier acceptance asset"); err != nil {
			return err
		}
		verificationExplained[strings.TrimSpace(asset.Path)] = true
		if strings.TrimSpace(asset.ChangeKind) == "" || strings.TrimSpace(asset.Purpose) == "" || len(asset.Details) == 0 {
			return fmt.Errorf("L1 delivery verification asset %q is incomplete", asset.Path)
		}
		if strings.EqualFold(strings.TrimSpace(asset.ChangeKind), "modified") && len(asset.Locations) == 0 {
			return fmt.Errorf("modified verification asset %q requires code locations", asset.Path)
		}
		if err := validateEvidence(asset.EvidenceIDs); err != nil {
			return err
		}
	}
	for path := range acceptanceChanged {
		if !verificationExplained[path] {
			return fmt.Errorf("L1 delivery omitted Verifier acceptance asset %q", path)
		}
	}
	if len(report.Decisions) == 0 {
		return fmt.Errorf("L1 delivery requires at least one explained decision")
	}
	for index, decision := range report.Decisions {
		missing := missingDeliveryDecisionFields(decision)
		if len(missing) > 0 {
			return fmt.Errorf("L1 delivery decision %d %q is missing required fields: %s", index+1, strings.TrimSpace(decision.Choice), strings.Join(missing, ", "))
		}
		if err := validateEvidence(decision.EvidenceIDs); err != nil {
			return err
		}
	}
	if context.Forecast.RecordedBeforeRun && HashJSONOrEmpty(report.Forecast) != HashJSONOrEmpty(context.Forecast) {
		return fmt.Errorf("L1 delivery changed the host-recorded pre-run forecast")
	}
	return nil
}

func deliveryChangedPathSets(publication L3OutcomePublication) (map[string]bool, map[string]bool) {
	acceptance := map[string]bool{}
	for _, path := range publication.AcceptancePaths {
		if path = strings.TrimSpace(path); path != "" {
			acceptance[path] = true
		}
	}
	worker := map[string]bool{}
	for _, path := range publication.WorkerChangedPaths {
		if path = strings.TrimSpace(path); path != "" {
			worker[path] = true
		}
	}
	if len(worker) == 0 {
		for _, path := range publication.ChangedPaths {
			if path = strings.TrimSpace(path); path != "" && !acceptance[path] {
				worker[path] = true
			}
		}
	}
	return worker, acceptance
}

func missingDeliveryDecisionFields(decision DeliveryDecision) []string {
	hasText := func(values []string) bool {
		for _, value := range values {
			if strings.TrimSpace(value) != "" {
				return true
			}
		}
		return false
	}
	missing := make([]string, 0, 9)
	if strings.TrimSpace(decision.Choice) == "" {
		missing = append(missing, "choice")
	}
	if strings.TrimSpace(decision.Why) == "" {
		missing = append(missing, "why")
	}
	for name, values := range map[string][]string{
		"basis": decision.Basis, "benefits": decision.Benefits, "drawbacks": decision.Drawbacks,
		"alternatives": decision.Alternatives, "risks": decision.Risks, "mitigations": decision.Mitigations,
	} {
		if !hasText(values) {
			missing = append(missing, name)
		}
	}
	if strings.TrimSpace(decision.Reversibility) == "" {
		missing = append(missing, "reversibility")
	}
	slices.Sort(missing)
	return missing
}

// ClaimEvidence is the host-owned minimum evidence available to the final L1
// explanation. It intentionally describes evidence categories rather than
// exposing hidden tests, command output, or private role transcripts.
type ClaimEvidence struct {
	ID               string
	Kind             string
	SupportsVerified bool
}

// ValidateClaimSet makes delivery language subordinate to mechanical facts.
// A verified claim must cite both the Harness and Checker evidence that were
// actually observed for this execution. Partial, unknown and failed claims may
// be useful explanations, but cannot smuggle an unavailable evidence ID.
func ValidateClaimSet(report L1DeliveryReport, evidence []ClaimEvidence) error {
	allowed := map[string]ClaimEvidence{}
	for _, item := range evidence {
		if strings.TrimSpace(item.ID) != "" {
			allowed[item.ID] = item
		}
	}
	validateIDs := func(ids []string) error {
		for _, id := range ids {
			if _, ok := allowed[id]; !ok {
				return fmt.Errorf("delivery claim referenced unavailable evidence %q", id)
			}
		}
		return nil
	}
	if err := validateIDs(report.EvidenceIDs); err != nil {
		return err
	}
	for _, claim := range report.Claims {
		if strings.TrimSpace(claim.Statement) == "" {
			return fmt.Errorf("delivery claim has no statement")
		}
		switch claim.Status {
		case ClaimVerified, ClaimPartial, ClaimUnknown, ClaimFailed:
		default:
			return fmt.Errorf("delivery claim %q has invalid status %q", claim.Statement, claim.Status)
		}
		if err := validateIDs(claim.EvidenceIDs); err != nil {
			return err
		}
		if claim.Status != ClaimVerified {
			continue
		}
		seenHarness, seenChecker := false, false
		for _, id := range claim.EvidenceIDs {
			item := allowed[id]
			if !item.SupportsVerified {
				return fmt.Errorf("verified delivery claim %q cites non-verifying evidence %q", claim.Statement, id)
			}
			seenHarness = seenHarness || item.Kind == "harness"
			seenChecker = seenChecker || item.Kind == "checker"
		}
		if !seenHarness || !seenChecker {
			return fmt.Errorf("verified delivery claim %q requires harness and checker evidence", claim.Statement)
		}
	}
	return nil
}

// DowngradeUncorroboratedVerifiedClaims keeps a delivery explanation honest
// when a model labels a single-source observation as verified. The host never
// invents evidence or upgrades a claim: it only changes verified to partial
// when the configured two-source delivery contract is not met.
func DowngradeUncorroboratedVerifiedClaims(report L1DeliveryReport, evidence []ClaimEvidence) (L1DeliveryReport, []string) {
	allowed := map[string]ClaimEvidence{}
	for _, item := range evidence {
		if strings.TrimSpace(item.ID) != "" {
			allowed[item.ID] = item
		}
	}
	downgraded := make([]string, 0)
	for index := range report.Claims {
		claim := &report.Claims[index]
		if claim.Status != ClaimVerified {
			continue
		}
		seenHarness, seenChecker := false, false
		for _, id := range claim.EvidenceIDs {
			item, ok := allowed[id]
			if !ok || !item.SupportsVerified {
				continue
			}
			seenHarness = seenHarness || item.Kind == "harness"
			seenChecker = seenChecker || item.Kind == "checker"
		}
		if seenHarness && seenChecker {
			continue
		}
		claim.Status = ClaimPartial
		downgraded = append(downgraded, claim.Statement)
	}
	return report, downgraded
}

func ValidArbitrationDecision(value string) bool {
	switch value {
	case "retry_l3", "replan_l2", "research", "ask_user", "meta_critic", "inspect_runtime", "stop", "continue_checker":
		return true
	default:
		return false
	}
}

func ValidL2RecoveryAction(value string) bool {
	switch value {
	case "retry_l3", "inspect_runtime", "research", "ask_user", "stop":
		return true
	default:
		return false
	}
}

func ValidFailureClass(value FailureClass) bool {
	switch value {
	case FailureImplementation, FailureRuntimePath, FailureDependency, FailurePlatform, FailureAcceptance, FailureUserValue, FailureUnknown:
		return true
	default:
		return false
	}
}

func ValidRepairScope(value RepairScope) bool {
	switch value {
	case RepairNoChange, RepairLocal, RepairStructural, RepairNonCode, RepairSemantic, RepairUnknown:
		return true
	default:
		return false
	}
}

func repairScopeAllowsAction(scope RepairScope, action string) bool {
	switch scope {
	case RepairNoChange:
		return action == "stop" || action == "continue_checker"
	case RepairLocal:
		return action == "retry_l3"
	case RepairStructural:
		return action == "replan_l2"
	case RepairNonCode:
		return action == "ask_user" || action == "stop"
	case RepairSemantic:
		return action == "stop"
	case RepairUnknown:
		return action == "inspect_runtime" || action == "stop"
	default:
		return false
	}
}

func ValidateFailureEvidenceAssessment(assessment FailureEvidenceAssessment, allowedEvidence []string) error {
	if !ValidFailureClass(assessment.FailureClass) {
		return fmt.Errorf("invalid failure class %q", assessment.FailureClass)
	}
	if !ValidArbitrationDecision(assessment.RecommendedAction) {
		return fmt.Errorf("invalid failure evidence action %q", assessment.RecommendedAction)
	}
	if assessment.RepairScope != "" {
		if !ValidRepairScope(assessment.RepairScope) {
			return fmt.Errorf("invalid repair scope %q", assessment.RepairScope)
		}
		if !repairScopeAllowsAction(assessment.RepairScope, assessment.RecommendedAction) {
			return fmt.Errorf("repair scope %q cannot recommend %q", assessment.RepairScope, assessment.RecommendedAction)
		}
		codeScope := assessment.RepairScope == RepairLocal || assessment.RepairScope == RepairStructural
		if assessment.CodeChangeRequired != codeScope {
			return fmt.Errorf("repair scope %q conflicts with code_change_required=%t", assessment.RepairScope, assessment.CodeChangeRequired)
		}
	}
	allowed := make(map[string]bool, len(allowedEvidence))
	for _, id := range allowedEvidence {
		allowed[strings.TrimSpace(id)] = true
	}
	for _, id := range assessment.EvidenceIDs {
		if !allowed[strings.TrimSpace(id)] {
			return fmt.Errorf("failure assessment referenced unavailable evidence %q", id)
		}
	}
	if assessment.RecommendedAction == "inspect_runtime" && (assessment.EvidenceSufficient || assessment.CodeChangeRequired) {
		return fmt.Errorf("runtime inspection requires an unresolved non-code evidence gap")
	}
	return nil
}

// ValidateL2CriticRecord ensures a failed attempt has a bounded, evidence-
// grounded assessment before its recommendation reaches L1. The assessment is
// still an advisory model conclusion; this only proves it referred to evidence
// the Harness made public and did not silently choose a different recovery
// action.
func ValidateL2CriticRecord(record L2CriticRecord, publication L3OutcomePublication) error {
	if record.PublicationHash != HashJSONOrEmpty(publication) {
		return fmt.Errorf("L2 critic record was produced from a different publication")
	}
	if !ValidArbitrationDecision(record.Recommendation) {
		return fmt.Errorf("invalid L2 critic recommendation %q", record.Recommendation)
	}
	allowed := make(map[string]bool, len(publication.EvidenceIDs))
	for _, id := range publication.EvidenceIDs {
		allowed[strings.TrimSpace(id)] = true
	}
	for _, id := range record.EvidenceIDs {
		if !allowed[strings.TrimSpace(id)] {
			return fmt.Errorf("L2 critic referenced unavailable evidence %q", id)
		}
	}
	failedAttempt := publication.StopReason != "harness-verified" || !publication.TechnicalPass || !publication.ScopeValid
	if record.Assessment == nil {
		if failedAttempt {
			return errors.New("failed attempt requires a failure evidence assessment")
		}
		return nil
	}
	if err := ValidateFailureEvidenceAssessment(*record.Assessment, publication.EvidenceIDs); err != nil {
		return err
	}
	if failedAttempt && publication.Attempt >= 2 && record.Assessment.RepairScope == "" {
		return errors.New("second failed code attempt requires a repair scope diagnosis")
	}
	if record.Assessment.RecommendedAction != record.Recommendation {
		return fmt.Errorf("L2 critic recommendation %q conflicts with failure assessment action %q", record.Recommendation, record.Assessment.RecommendedAction)
	}
	return nil
}

// FallbackFailureEvidenceAssessment gives Host-only and contract-repair paths
// a conservative diagnosis without inventing a model conclusion. It only
// classifies already-public command streams. Unknown causes request the
// read-only outcome inspection before another code change can be authorized.
func FallbackFailureEvidenceAssessment(publication L3OutcomePublication, recommendation string) *FailureEvidenceAssessment {
	assessment := &FailureEvidenceAssessment{
		FailureClass:       FailureImplementation,
		RepairScope:        repairScopeForAction(recommendation),
		EvidenceSufficient: true,
		RecommendedAction:  recommendation,
		CodeChangeRequired: recommendation == "retry_l3" || recommendation == "replan_l2",
		EvidenceIDs:        append([]string(nil), publication.EvidenceIDs...),
	}
	if publication.StopReason == "harness-verified" && publication.TechnicalPass && publication.ScopeValid {
		assessment.FailureClass = FailureUnknown
		assessment.RepairScope = RepairNoChange
		assessment.RecommendedAction = "continue_checker"
		assessment.CodeChangeRequired = false
		return assessment
	}
	if lifecycleAssessment, _, ok := candidateLifecycleFailureAssessment(publication); ok {
		return lifecycleAssessment
	}

	streams := make([]string, 0, len(publication.Commands)*2)
	for _, command := range publication.Commands {
		streams = append(streams, command.Stdout, command.Stderr)
	}
	combined := strings.ToLower(strings.TrimSpace(strings.Join(streams, "\n")))
	if combined == "" {
		assessment.FailureClass = FailureUnknown
		assessment.RepairScope = RepairUnknown
		assessment.EvidenceSufficient = false
		assessment.CompetingExplanations = []string{"implementation defect", "runtime or dependency failure"}
		assessment.MissingDiscriminatingEvidence = []string{"bounded public command streams and runtime environment receipt"}
		assessment.RecommendedAction = "inspect_runtime"
		assessment.CodeChangeRequired = false
		return assessment
	}
	if strings.Contains(combined, "no module named") || strings.Contains(combined, "modulenotfounderror") || strings.Contains(combined, "cannot import") || strings.Contains(combined, "command not found") || strings.Contains(combined, "executable not found") {
		assessment.FailureClass = FailureDependency
		assessment.RepairScope = RepairNonCode
		assessment.RecommendedAction = "ask_user"
		assessment.CodeChangeRequired = false
		assessment.CompetingExplanations = []string{"required runtime dependency is absent", "the frozen runtime selection does not match the task environment"}
		assessment.MissingDiscriminatingEvidence = []string{"user decision to permit a runtime or dependency revision"}
		return assessment
	}
	if strings.Contains(combined, "no such file or directory") || strings.Contains(combined, "file not found") || strings.Contains(combined, "cannot find the path") {
		assessment.FailureClass = FailureRuntimePath
		assessment.RepairScope = RepairUnknown
		assessment.EvidenceSufficient = false
		assessment.CompetingExplanations = []string{"candidate path mismatch", "host-to-container mount mismatch"}
		assessment.MissingDiscriminatingEvidence = []string{"candidate checkpoint lifecycle and runtime mount receipt"}
		assessment.RecommendedAction = "inspect_runtime"
		assessment.CodeChangeRequired = false
		return assessment
	}
	if publication.Attempt >= 2 {
		// A generic command failure cannot distinguish a local defect from a
		// structural mismatch. Without a valid isolated diagnosis, inspect once
		// and then stop rather than authorizing the final write by heuristic.
		assessment.FailureClass = FailureUnknown
		assessment.RepairScope = RepairUnknown
		assessment.EvidenceSufficient = false
		assessment.CompetingExplanations = []string{"local implementation defect", "structural mismatch in the current method"}
		assessment.MissingDiscriminatingEvidence = []string{"isolated diagnosis or one new Host inspection receipt"}
		assessment.RecommendedAction = "inspect_runtime"
		assessment.CodeChangeRequired = false
	}
	return assessment
}

func repairScopeForAction(action string) RepairScope {
	switch action {
	case "continue_checker", "stop":
		return RepairNoChange
	case "retry_l3":
		return RepairLocal
	case "replan_l2":
		return RepairStructural
	case "ask_user":
		return RepairNonCode
	case "inspect_runtime":
		return RepairUnknown
	default:
		return RepairUnknown
	}
}

// ApplyHostFailureOwnership gives Host lifecycle and acceptance facts priority
// over a model's failure label. Missing worker targets stay in the bounded
// repair lane; intrinsic frozen-acceptance defects cannot be sent to Builder.
func ApplyHostFailureOwnership(publication L3OutcomePublication, record L2CriticRecord) L2CriticRecord {
	if assessment, fact, ok := candidateLifecycleFailureAssessment(publication); ok {
		record.Findings = append(record.Findings, "Host ownership override: "+fact+"; this is an implementation defect, not an external dependency failure.")
		record.Recommendation = assessment.RecommendedAction
		record.Assessment = assessment
		return record
	}
	path, failure, ok := intrinsicAcceptanceFailure(publication)
	if !ok {
		return record
	}
	record.Findings = append(record.Findings, fmt.Sprintf("Host ownership override: frozen acceptance asset %q terminated with %s; L3 cannot repair or replace this asset.", path, failure))
	record.Recommendation = "stop"
	record.Assessment = &FailureEvidenceAssessment{
		FailureClass:       FailureAcceptance,
		RepairScope:        RepairSemantic,
		EvidenceSufficient: true,
		CompetingExplanations: []string{
			"the frozen acceptance asset contains an intrinsic executable defect",
			"the current candidate may still have separate failures that cannot be evaluated until acceptance is revised",
		},
		MissingDiscriminatingEvidence: []string{"a user-approved acceptance revision followed by a fresh execution revision"},
		RecommendedAction:             "stop",
		CodeChangeRequired:            false,
		EvidenceIDs:                   append([]string(nil), publication.EvidenceIDs...),
	}
	return record
}

func candidateLifecycleFailureAssessment(publication L3OutcomePublication) (*FailureEvidenceAssessment, string, bool) {
	acceptance := make(map[string]bool)
	for _, path := range normalizedEvidencePaths(publication.AcceptancePaths) {
		acceptance[path] = true
	}
	targets := publication.TargetLifecycle
	if len(targets) == 0 && publication.CandidateCheckpoint != nil {
		targets = publication.CandidateCheckpoint.TargetLifecycle
	}
	for _, target := range targets {
		path := strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(strings.ToLower(target.Path), "\\", "/")), "./")
		if path == "" || acceptance[path] {
			continue
		}
		switch target.CurrentStatus {
		case TargetCreationMissingAfterBuilder, TargetCandidateDisappeared, TargetExistingRegression:
			fact := fmt.Sprintf("candidate target %q has Host lifecycle %q", path, target.CurrentStatus)
			return &FailureEvidenceAssessment{
				FailureClass:       FailureImplementation,
				RepairScope:        RepairLocal,
				EvidenceSufficient: true,
				CompetingExplanations: []string{
					fact,
				},
				RecommendedAction:  "retry_l3",
				CodeChangeRequired: true,
				EvidenceIDs:        append([]string(nil), publication.EvidenceIDs...),
			}, fact, true
		}
	}
	return nil, "", false
}

func intrinsicAcceptanceFailure(publication L3OutcomePublication) (string, string, bool) {
	acceptance := normalizedEvidencePaths(publication.AcceptancePaths)
	if len(acceptance) == 0 {
		return "", "", false
	}
	worker := normalizedEvidencePaths(publication.WorkerChangedPaths)
	for _, command := range publication.Commands {
		for _, stream := range []string{command.Stdout, command.Stderr} {
			lines := strings.Split(strings.ReplaceAll(strings.ToLower(stream), "\\", "/"), "\n")
			for index, line := range lines {
				failure := intrinsicSourceFailure(line)
				if failure == "" {
					continue
				}
				for frame := index; frame >= 0; frame-- {
					if path := matchingEvidencePath(lines[frame], worker); path != "" {
						break
					}
					if path := matchingEvidencePath(lines[frame], acceptance); path != "" {
						return path, failure, true
					}
					// The nearest Python traceback frame owns the terminal
					// exception. Do not walk through an unrelated helper frame
					// and blame an older acceptance caller below it.
					if frame != index && strings.Contains(lines[frame], "file \"") {
						break
					}
				}
			}
		}
	}
	return "", "", false
}

func normalizedEvidencePaths(paths []string) []string {
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		path = strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(strings.ToLower(path), "\\", "/")), "./")
		if path != "" {
			result = append(result, path)
		}
	}
	return result
}

func matchingEvidencePath(line string, paths []string) string {
	for _, path := range paths {
		if strings.Contains(line, path) {
			return path
		}
	}
	return ""
}

func intrinsicSourceFailure(line string) string {
	for _, failure := range []string{"nameerror:", "syntaxerror:", "indentationerror:", "taberror:", "unboundlocalerror:"} {
		if strings.Contains(line, failure) {
			return strings.TrimSuffix(failure, ":")
		}
	}
	return ""
}

func ValidateL2ReplanRecord(record L2ReplanRecord, publication L3OutcomePublication, critic L2CriticRecord, arbitration L1ArbitrationRecord) error {
	if !ValidL2RecoveryAction(record.Action) || strings.TrimSpace(record.Reason) == "" {
		return fmt.Errorf("invalid L2 replan action")
	}
	if record.PublicationHash != HashJSONOrEmpty(publication) || record.CriticHash != HashJSONOrEmpty(critic) || record.ArbitrationHash != HashJSONOrEmpty(arbitration) {
		return fmt.Errorf("L2 replan input hashes do not match published inputs")
	}
	allowedEvidence := make(map[string]bool, len(publication.EvidenceIDs))
	for _, id := range publication.EvidenceIDs {
		allowedEvidence[strings.TrimSpace(id)] = true
	}
	for _, id := range record.EvidenceIDs {
		if !allowedEvidence[strings.TrimSpace(id)] {
			return fmt.Errorf("L2 replan referenced unavailable evidence %q", id)
		}
	}
	return nil
}

// ValidateArbitrationAgainstEvidence prevents an L1 action token from
// contradicting the mechanically published state. L1 may still escalate a
// concern through research, user input, or meta-criticism, but "stop" means
// stop the whole task and cannot stand in for "stop repairing and continue".
func ValidateArbitrationAgainstEvidence(record L1ArbitrationRecord, publication L3OutcomePublication, critic L2CriticRecord) error {
	if !ValidArbitrationDecision(record.Decision) || strings.TrimSpace(record.Reason) == "" {
		return fmt.Errorf("invalid L1 arbitration decision")
	}
	allowedEvidence := make(map[string]bool, len(publication.EvidenceIDs))
	for _, id := range publication.EvidenceIDs {
		allowedEvidence[strings.TrimSpace(id)] = true
	}
	for _, id := range record.EvidenceIDs {
		if !allowedEvidence[strings.TrimSpace(id)] {
			return fmt.Errorf("L1 arbitration referenced unavailable evidence %q", id)
		}
	}
	verified := publication.StopReason == "harness-verified" && publication.TechnicalPass && publication.ScopeValid
	if record.Decision == "continue_checker" && (!verified || critic.Recommendation != "continue_checker") {
		return fmt.Errorf("L1 cannot continue to Checker without verified Harness evidence and the Critic continuation recommendation")
	}
	if record.Decision == "stop" && verified && critic.Recommendation == "continue_checker" {
		return fmt.Errorf("L1 stop contradicts verified Harness evidence and the Critic continuation recommendation; use continue_checker or an explicit escalation action")
	}
	return nil
}
