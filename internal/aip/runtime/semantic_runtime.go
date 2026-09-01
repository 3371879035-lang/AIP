package runtime

import (
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

const noSourceChangesSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

type WorkerTaskView struct {
	Version                   string                     `json:"version"`
	ProgramID                 string                     `json:"program_id"`
	SemanticSHA256            string                     `json:"semantic_sha256"`
	AuditSHA256               string                     `json:"audit_sha256"`
	GraphSHA256               string                     `json:"graph_sha256"`
	RequirementRevisionID     string                     `json:"requirement_revision_id"`
	RequirementRevisionSHA256 string                     `json:"requirement_revision_sha256"`
	AcceptanceRevisionID      string                     `json:"acceptance_revision_id"`
	AcceptanceRevisionSHA256  string                     `json:"acceptance_revision_sha256"`
	Outcome                   string                     `json:"outcome"`
	Requirements              []semantic.Requirement     `json:"requirements"`
	NonGoals                  []string                   `json:"non_goals"`
	BehaviorCases             []contract.BehaviorCase    `json:"behavior_cases"`
	Assertions                []semantic.Acceptance      `json:"assertions"`
	InteractionCases          []semantic.InteractionCase `json:"interaction_cases,omitempty"`
	ObservationPlans          []semantic.ObservationPlan `json:"observation_plans,omitempty"`
	ReadPaths                 []string                   `json:"read_paths"`
	WritePaths                []string                   `json:"write_paths"`
	CreatePaths               []string                   `json:"create_paths"`
	CommandIDs                []string                   `json:"command_ids"`
	PublicTestPatchSHA256     string                     `json:"public_test_patch_sha256,omitempty"`
	HiddenOverlaySHA256       string                     `json:"hidden_overlay_sha256,omitempty"`
	SHA256                    string                     `json:"sha256"`
}

// WorkerPromptView is the compact, responsibility-specific projection that
// enters an L3 session. WorkerTaskView remains the complete frozen execution
// artifact; this view deliberately excludes audit/source references and
// hidden-verification identity so a Builder receives shared task memory
// without inheriting every other role's context.
type WorkerPromptView struct {
	Version        string                     `json:"version"`
	TaskViewSHA256 string                     `json:"task_view_sha256"`
	Outcome        string                     `json:"outcome"`
	Requirements   []WorkerPromptRequirement  `json:"requirements"`
	NonGoals       []string                   `json:"non_goals,omitempty"`
	BehaviorCases  []WorkerPromptBehaviorCase `json:"behavior_cases"`
	Assertions     []WorkerPromptAssertion    `json:"assertions"`
	ReadPaths      []string                   `json:"read_paths"`
	WritePaths     []string                   `json:"write_paths"`
	CreatePaths    []string                   `json:"create_paths"`
	Commands       []WorkerPromptCommand      `json:"commands"`
	SHA256         string                     `json:"sha256"`
}

type WorkerPromptRequirement struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

type WorkerPromptBehaviorCase struct {
	ID   string `json:"id"`
	When string `json:"when"`
	Then string `json:"then"`
}

type WorkerPromptAssertion struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Expected    string `json:"expected"`
}

type WorkerPromptCommand struct {
	ID      string `json:"id"`
	Command string `json:"command"`
}

// NewWorkerPromptView projects only what an isolated Builder needs to begin
// implementation. It is not execution authority and must be derived from an
// already-frozen WorkerTaskView plus Host-approved public commands.
func NewWorkerPromptView(task WorkerTaskView, commands []CommandSpec) (WorkerPromptView, error) {
	if strings.TrimSpace(task.Version) == "" || strings.TrimSpace(task.SHA256) == "" {
		return WorkerPromptView{}, errors.New("worker prompt view requires a frozen worker task view")
	}
	view := WorkerPromptView{
		Version:        "aip.worker-prompt-view/v1",
		TaskViewSHA256: task.SHA256,
		Outcome:        task.Outcome,
		NonGoals:       append([]string(nil), task.NonGoals...),
		ReadPaths:      append([]string(nil), task.ReadPaths...),
		WritePaths:     append([]string(nil), task.WritePaths...),
		CreatePaths:    append([]string(nil), task.CreatePaths...),
	}
	for _, requirement := range task.Requirements {
		view.Requirements = append(view.Requirements, WorkerPromptRequirement{ID: requirement.ID, Description: requirement.Description})
	}
	for _, behavior := range task.BehaviorCases {
		view.BehaviorCases = append(view.BehaviorCases, WorkerPromptBehaviorCase{ID: behavior.ID, When: behavior.When, Then: behavior.Then})
	}
	for _, assertion := range task.Assertions {
		view.Assertions = append(view.Assertions, WorkerPromptAssertion{ID: assertion.ID, Description: assertion.Description, Expected: assertion.Expected})
	}
	for _, command := range commands {
		view.Commands = append(view.Commands, WorkerPromptCommand{ID: command.ID, Command: commandDisplay(command)})
	}
	var err error
	view.SHA256, err = contract.SHA256(view)
	return view, err
}

func NewWorkerTaskView(compiled semantic.CompileResult, plan contract.AcceptancePlan, scope contract.ScopeProposal) (WorkerTaskView, error) {
	recompiled, err := semantic.Compile(compiled.Program.Requirement, compiled.Program.Acceptance, compiled.Program.Implementation)
	if err != nil {
		return WorkerTaskView{}, err
	}
	if recompiled.SemanticSHA256 != compiled.SemanticSHA256 || recompiled.AuditSHA256 != compiled.AuditSHA256 || recompiled.GraphSHA256 != compiled.GraphSHA256 {
		return WorkerTaskView{}, errors.New("canonical compile evidence does not match the frozen Program")
	}
	if !plan.Frozen {
		return WorkerTaskView{}, errors.New("worker task view requires a frozen acceptance plan")
	}
	if len(compiled.Program.Implementation.Repository) != 1 {
		return WorkerTaskView{}, errors.New("worker task view requires one repository change")
	}
	change := compiled.Program.Implementation.Repository[0]
	writePaths := change.WritePaths
	if len(writePaths) == 0 {
		writePaths = change.AllowedPaths
	}
	if !sameStrings(scope.ReadPaths, change.ReadPaths) || !sameStrings(scope.WritePaths, writePaths) || !sameStrings(scope.CreatePaths, change.CreatePaths) {
		return WorkerTaskView{}, errors.New("worker task view scope differs from canonical permissions")
	}
	if !sameBehaviorIDs(plan.Cases, compiled.Program.Acceptance.Cases) {
		return WorkerTaskView{}, errors.New("worker task view acceptance cases differ from canonical revision")
	}
	interactionsMatch := len(plan.InteractionCases) == 0 && len(compiled.Program.Acceptance.InteractionCases) == 0 || sameCanonicalMeaning(plan.InteractionCases, compiled.Program.Acceptance.InteractionCases)
	plansMatch := len(plan.ObservationPlans) == 0 && len(compiled.Program.Acceptance.ObservationPlans) == 0 || sameCanonicalMeaning(plan.ObservationPlans, compiled.Program.Acceptance.ObservationPlans)
	if !interactionsMatch || !plansMatch {
		return WorkerTaskView{}, errors.New("worker task view interaction acceptance differs from canonical revision")
	}
	requirementHash, err := contract.SHA256(compiled.Program.Requirement)
	if err != nil {
		return WorkerTaskView{}, err
	}
	acceptanceHash, err := contract.SHA256(compiled.Program.Acceptance)
	if err != nil {
		return WorkerTaskView{}, err
	}
	outcome := ""
	if len(compiled.Program.Requirement.Requirements) > 0 {
		outcome = compiled.Program.Requirement.Requirements[0].Description
	}
	view := WorkerTaskView{
		Version: "aip.worker-task-view/v1", ProgramID: compiled.Program.ID,
		SemanticSHA256: compiled.SemanticSHA256, AuditSHA256: compiled.AuditSHA256, GraphSHA256: compiled.GraphSHA256,
		RequirementRevisionID: compiled.Program.Requirement.ID, RequirementRevisionSHA256: requirementHash,
		AcceptanceRevisionID: compiled.Program.Acceptance.ID, AcceptanceRevisionSHA256: acceptanceHash,
		Outcome: outcome, Requirements: append([]semantic.Requirement(nil), compiled.Program.Requirement.Requirements...),
		NonGoals:         append([]string(nil), compiled.Program.Requirement.NonGoals...),
		BehaviorCases:    append([]contract.BehaviorCase(nil), plan.Cases...),
		Assertions:       append([]semantic.Acceptance(nil), compiled.Program.Acceptance.Assertions...),
		InteractionCases: append([]semantic.InteractionCase(nil), compiled.Program.Acceptance.InteractionCases...),
		ObservationPlans: append([]semantic.ObservationPlan(nil), compiled.Program.Acceptance.ObservationPlans...),
		ReadPaths:        append([]string(nil), scope.ReadPaths...), WritePaths: append([]string(nil), scope.WritePaths...),
		CreatePaths: append([]string(nil), scope.CreatePaths...), CommandIDs: append([]string(nil), scope.CommandIDs...),
		PublicTestPatchSHA256: plan.PublicTestPatchSHA256,
		// The Worker may know that adversarial validation exists, but it receives
		// neither its source nor its identity hash; both stay verifier-side.
		HiddenOverlaySHA256: "",
	}
	view.SHA256, err = contract.SHA256(view)
	return view, err
}

func sameCanonicalMeaning(left, right any) bool {
	leftHash, leftErr := contract.SHA256(left)
	rightHash, rightErr := contract.SHA256(right)
	return leftErr == nil && rightErr == nil && leftHash == rightHash
}

func sameBehaviorIDs(left []contract.BehaviorCase, right []semantic.BehaviorCase) bool {
	if len(left) != len(right) {
		return false
	}
	leftIDs := make([]string, 0, len(left))
	rightIDs := make([]string, 0, len(right))
	for _, item := range left {
		leftIDs = append(leftIDs, item.ID)
	}
	for _, item := range right {
		rightIDs = append(rightIDs, item.ID)
	}
	return sameStrings(leftIDs, rightIDs)
}

type VerificationReceipt struct {
	Version                   string                   `json:"version"`
	ProgramID                 string                   `json:"program_id"`
	SemanticSHA256            string                   `json:"semantic_sha256"`
	AuditSHA256               string                   `json:"audit_sha256"`
	GraphSHA256               string                   `json:"graph_sha256"`
	RequirementRevisionSHA256 string                   `json:"requirement_revision_sha256"`
	AcceptanceRevisionSHA256  string                   `json:"acceptance_revision_sha256"`
	PublicTestPatchSHA256     string                   `json:"public_test_patch_sha256,omitempty"`
	HiddenOverlaySHA256       string                   `json:"hidden_overlay_sha256,omitempty"`
	HiddenVerification        HiddenVerificationStatus `json:"hidden_verification"`
	WorkerSessions            []string                 `json:"worker_sessions"`
	WorkerCalls               []string                 `json:"worker_calls"`
	DiffSHA256                string                   `json:"diff_sha256,omitempty"`
	CommandResults            []CommandResult          `json:"command_results"`
	CheckerVerdicts           []string                 `json:"checker_verdicts"`
	Observations              []observation.Receipt    `json:"observations,omitempty"`
	HiddenObservations        []observation.Receipt    `json:"hidden_observations,omitempty"`
	BaselineObservations      []observation.Receipt    `json:"baseline_observations,omitempty"`
	State                     contract.State           `json:"state"`
	StopReason                string                   `json:"stop_reason"`
	HarnessVerified           bool                     `json:"harness_verified"`
	ReceiptSHA256             string                   `json:"receipt_sha256"`
}

func BuildVerificationReceipt(request ExecutionRequest, result ExecutionResult) VerificationReceipt {
	receipt := VerificationReceipt{
		Version: "aip.verification-receipt/v1", ProgramID: request.TaskView.ProgramID,
		SemanticSHA256: request.TaskView.SemanticSHA256, AuditSHA256: request.TaskView.AuditSHA256,
		GraphSHA256:               request.TaskView.GraphSHA256,
		RequirementRevisionSHA256: request.TaskView.RequirementRevisionSHA256,
		AcceptanceRevisionSHA256:  request.TaskView.AcceptanceRevisionSHA256,
		DiffSHA256:                result.FinalSHA256, State: result.State, StopReason: result.StopReason,
	}
	receipt.BaselineObservations = append([]observation.Receipt(nil), result.BaselineObservations...)
	if request.AcceptancePlan != nil {
		receipt.PublicTestPatchSHA256 = request.AcceptancePlan.PublicTestPatchSHA256
		receipt.HiddenOverlaySHA256 = request.AcceptancePlan.HiddenOverlaySHA256
	}
	for _, attempt := range result.Attempts {
		if attempt.WorkerSession != "" {
			receipt.WorkerSessions = append(receipt.WorkerSessions, attempt.WorkerSession)
		}
		if attempt.WorkerCall != "" {
			receipt.WorkerCalls = append(receipt.WorkerCalls, attempt.WorkerCall)
		}
		receipt.CommandResults = append(receipt.CommandResults, attempt.Commands...)
		receipt.CommandResults = append(receipt.CommandResults, attempt.HiddenCommands...)
		if attempt.Checker.Verdict != "" {
			receipt.CheckerVerdicts = append(receipt.CheckerVerdicts, attempt.Checker.Verdict)
		}
		receipt.Observations = append(receipt.Observations, attempt.Observations...)
		receipt.HiddenObservations = append(receipt.HiddenObservations, attempt.HiddenObservations...)
	}
	if len(result.Attempts) > 0 {
		last := result.Attempts[len(result.Attempts)-1]
		receipt.HiddenVerification = last.HiddenVerification
		hiddenVerified := !requiresHiddenVerification(request.HiddenOverlay) || last.HiddenVerification == HiddenVerificationPassed
		observationVerified := len(request.TaskView.ObservationPlans) == 0 || observationsPass(last.Observations)
		candidateVerified := result.FinalSHA256 != "" || isVerifiedHostReadOnlyRuntime(result, last) || isHostObservedNoSourceCandidate(result, last)
		// Harness verification is an evidence finding, not a Run or Delivery
		// state. In particular it must not require an execution component to
		// predeclare the product-level StateReady value.
		receipt.HarnessVerified = candidateVerified && last.ScopeValid && last.TechnicalPass && hiddenVerified && observationVerified && commandResultsPass(last.Commands)
	}
	if receipt.HiddenVerification == "" {
		if requiresHiddenVerification(request.HiddenOverlay) {
			receipt.HiddenVerification = HiddenVerificationNotRun
		} else {
			receipt.HiddenVerification = HiddenVerificationNotApplicable
		}
	}
	receipt.WorkerSessions = contract.NormalizeStrings(receipt.WorkerSessions)
	receipt.WorkerCalls = contract.NormalizeStrings(receipt.WorkerCalls)
	receipt.CheckerVerdicts = contract.NormalizeStrings(receipt.CheckerVerdicts)
	hashView := receipt
	hashView.ReceiptSHA256 = ""
	receipt.ReceiptSHA256, _ = contract.SHA256(hashView)
	return receipt
}

func isHostObservedNoSourceCandidate(result ExecutionResult, attempt AttemptResult) bool {
	if !result.NoSourceChanges || len(result.FinalDiff) != 0 || result.FinalSHA256 != "" || attempt.Attempt <= 0 ||
		strings.TrimSpace(attempt.WorkerSession) == "" || strings.TrimSpace(attempt.WorkerCall) == "" ||
		attempt.PatchSHA256 != "" || !attempt.ScopeValid || len(attempt.ChangedPaths) != 0 ||
		len(attempt.AcceptancePaths) != 0 || len(attempt.DeliveryPaths) != 0 || attempt.CandidateCheckpoint == nil {
		return false
	}
	checkpoint := attempt.CandidateCheckpoint.Normalize()
	return checkpoint.Version == graph.ExecutionStateVersion && checkpoint.Attempt == attempt.Attempt &&
		checkpoint.CumulativePatchSHA256 == noSourceChangesSHA256 && len(checkpoint.ChangedPaths) == 0 &&
		len(checkpoint.CumulativePatch) == 0
}

// isVerifiedHostReadOnlyRuntime recognizes the one legitimate no-diff success
// case that does not enter Builder: a Host-owned read-only runtime probe.
func isVerifiedHostReadOnlyRuntime(result ExecutionResult, attempt AttemptResult) bool {
	return result.NoSourceChanges && len(result.FinalDiff) == 0 && result.FinalSHA256 == "" &&
		attempt.Attempt == 0 && attempt.WorkerSession == "host-read-only-runtime" && attempt.WorkerCall == "read-only-runtime"
}

func commandResultsPass(results []CommandResult) bool {
	if len(results) == 0 {
		return false
	}
	for _, result := range results {
		if result.TimedOut || result.ExitCode != 0 {
			return false
		}
	}
	return true
}

func validateTaskView(view WorkerTaskView, program contract.Program) error {
	if strings.TrimSpace(view.Version) == "" {
		return nil
	}
	if view.ProgramID != program.ID || view.SemanticSHA256 == "" || view.GraphSHA256 == "" || view.SHA256 == "" {
		return fmt.Errorf("worker task view is not bound to the execution projection")
	}
	hashView := view
	hashView.SHA256 = ""
	hash, err := contract.SHA256(hashView)
	if err != nil {
		return err
	}
	if hash != view.SHA256 {
		return errors.New("worker task view changed after freeze")
	}
	return nil
}
