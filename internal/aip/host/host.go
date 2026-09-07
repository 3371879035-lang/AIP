// Package host sequences AIP-owned modules for one top-level turn. It owns no
// duplicate lifecycle, authority, verification, or delivery state.
package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/presentation"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

type Decider interface {
	Decide(context.Context, interaction.Request) (interaction.Result, error)
}

type Diagnoser interface {
	Diagnose(context.Context, diagnosis.Request) (outcome.RepairDiagnosis, error)
}

type Clock interface {
	Now() time.Time
}

type IDSource interface {
	Next(kind string) (string, error)
}

type Dependencies struct {
	Decider           Decider
	Engine            *execution.Engine
	Diagnoser         Diagnoser
	Harness           outcome.Harness
	Store             *state.Store
	WorkGovernor      *work.Governor
	AuthorityGovernor *authority.Governor
	OutcomeGovernor   *outcome.Governor
	CandidateRoot     string
	Clock             Clock
	IDs               IDSource
	EventJournal      *EventJournal
}

type TurnHost struct {
	dependencies          Dependencies
	resourcesMu           sync.Mutex
	identityMu            sync.Mutex
	defaultConversationID string
	events                *eventBus
	activityMu            sync.Mutex
	activities            map[string]*runActivity
	approvals             *approvalBroker
}

type TurnRequest struct {
	ConversationID         string
	RequestID              string
	UserInput              string
	InReplyToTurnID        string
	ConfirmUnderstandingID string
	Workspace              string
	Inputs                 []work.InputSpec
	Authority              authority.Selection
	ContinueRunID          string
}

// Receipt is a read-only snapshot of the typed records formed by this turn.
// It is not a second persistence model.
type Receipt struct {
	Disposition     interaction.Disposition      `json:"disposition"`
	Message         string                       `json:"message"`
	RequestID       string                       `json:"request_id,omitempty"`
	TurnID          string                       `json:"turn_id,omitempty"`
	UnderstandingID string                       `json:"understanding_id,omitempty"`
	Understanding   *work.ContractDraft          `json:"understanding,omitempty"`
	RunID           string                       `json:"run_id,omitempty"`
	AttemptID       string                       `json:"attempt_id,omitempty"`
	EvidenceIDs     []string                     `json:"evidence_ids,omitempty"`
	AcceptanceID    string                       `json:"acceptance_id,omitempty"`
	DeliveryID      string                       `json:"delivery_id,omitempty"`
	RunStatus       work.RunStatus               `json:"run_status,omitempty"`
	Verification    outcome.VerificationStrength `json:"verification,omitempty"`
	Delivery        outcome.DeliveryStatus       `json:"delivery,omitempty"`
	View            *presentation.View           `json:"view,omitempty"`
}

func New(dependencies Dependencies) (*TurnHost, error) {
	if dependencies.Decider == nil || dependencies.Engine == nil || dependencies.Diagnoser == nil || dependencies.Harness == nil ||
		dependencies.Store == nil || dependencies.WorkGovernor == nil || dependencies.AuthorityGovernor == nil ||
		dependencies.OutcomeGovernor == nil || dependencies.Clock == nil || dependencies.IDs == nil {
		return nil, fmt.Errorf("all AIP TurnHost dependencies are required")
	}
	root, err := filepath.Abs(strings.TrimSpace(dependencies.CandidateRoot))
	if err != nil || root == "" || filepath.Clean(root) != root {
		return nil, fmt.Errorf("candidate root must be an absolute clean path")
	}
	dependencies.CandidateRoot = root
	host := &TurnHost{
		dependencies: dependencies, events: newEventBus(dependencies.EventJournal),
		activities: map[string]*runActivity{},
	}
	host.approvals = newApprovalBroker(host.nextID, host.events)
	return host, nil
}

func (h *TurnHost) SubscribeEvents(ctx context.Context, conversationID string, after uint64) (<-chan Event, func(), error) {
	if h == nil || h.events == nil {
		return nil, nil, fmt.Errorf("AIP TurnHost event stream is unavailable")
	}
	return h.events.subscribe(ctx, conversationID, after)
}

func (h *TurnHost) HandleTurn(ctx context.Context, request TurnRequest) (Receipt, error) {
	if h == nil {
		return Receipt{}, fmt.Errorf("AIP TurnHost is required")
	}
	if strings.TrimSpace(request.ContinueRunID) != "" {
		if !request.Authority.IsZero() {
			return Receipt{}, fmt.Errorf("continuation uses the persisted Run Authority; a new permission selection cannot replace it")
		}
		requestedConversationID := strings.TrimSpace(request.ConversationID)
		if requestedConversationID == "" {
			run, loadErr := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, strings.TrimSpace(request.ContinueRunID))
			if loadErr != nil {
				return Receipt{}, fmt.Errorf("restore Run conversation: %w", loadErr)
			}
			requestedConversationID = run.ConversationID()
		}
		conversationID, turnID, err := h.allocateInteractionIdentity(requestedConversationID)
		if err != nil {
			return Receipt{}, err
		}
		requestID := strings.TrimSpace(request.RequestID)
		if requestID == "" {
			requestID = turnID
		}
		receipt, continuationErr := h.handleContinuation(ctx, strings.TrimSpace(request.ContinueRunID), eventIdentity{
			conversationID: conversationID, requestID: requestID, turnID: turnID,
		})
		receipt.RequestID = requestID
		receipt.TurnID = turnID
		return receipt, continuationErr
	}
	prepared, err := h.prepareInteraction(request)
	if err != nil {
		return Receipt{}, err
	}
	if existing, found, err := h.dependencies.Store.FindRunByRequest(ctx, h.dependencies.WorkGovernor, prepared.request.ConversationID, prepared.request.RequestID); err != nil {
		return Receipt{}, fmt.Errorf("resolve committed request: %w", err)
	} else if found {
		return h.receiptForExistingRun(existing, prepared.request), nil
	}
	result, err := h.dependencies.Decider.Decide(ctx, prepared.request)
	if err != nil {
		if errors.Is(err, interaction.ErrInteractionFormat) {
			return Receipt{Message: "AIP could not form a valid turn. No work was started."}, err
		}
		return Receipt{}, err
	}
	if err := interaction.Validate(result); err != nil {
		return Receipt{}, err
	}
	switch result.Disposition {
	case interaction.Chat:
		return Receipt{Disposition: interaction.Chat, Message: result.Message, RequestID: prepared.request.RequestID, TurnID: prepared.request.TurnID}, nil
	case interaction.Explore:
		return Receipt{Disposition: interaction.Explore, Message: result.Message, RequestID: prepared.request.RequestID, TurnID: prepared.request.TurnID}, nil
	case interaction.Clarify:
		return Receipt{
			Disposition: interaction.Clarify, Message: result.Message, RequestID: prepared.request.RequestID, TurnID: prepared.request.TurnID,
			UnderstandingID: result.UnderstandingID, Understanding: cloneDraft(result.Contract),
		}, nil
	case interaction.Run:
		receipt, runErr := h.handleRun(ctx, request, prepared.request, result, prepared.inputs, prepared.scope)
		receipt.RequestID = prepared.request.RequestID
		receipt.TurnID = prepared.request.TurnID
		receipt.UnderstandingID = result.UnderstandingID
		receipt.Understanding = cloneDraft(result.Contract)
		return receipt, runErr
	default:
		return Receipt{}, fmt.Errorf("disposition %q is not part of the first persistent-work slice", result.Disposition)
	}
}

func cloneDraft(draft *work.ContractDraft) *work.ContractDraft {
	if draft == nil {
		return nil
	}
	copy := *draft
	copy.ObservableResults = append([]string(nil), draft.ObservableResults...)
	copy.Constraints = append([]string(nil), draft.Constraints...)
	copy.NonGoals = append([]string(nil), draft.NonGoals...)
	copy.UnresolvedDecisions = append([]string(nil), draft.UnresolvedDecisions...)
	return &copy
}

type preparedInteraction struct {
	request interaction.Request
	inputs  []work.InputArtifact
	scope   authority.Scope
}

func (h *TurnHost) prepareInteraction(request TurnRequest) (preparedInteraction, error) {
	scope, err := authority.CompileSelection(request.Authority, request.Workspace, request.Inputs)
	if err != nil {
		return preparedInteraction{}, fmt.Errorf("compile Authority selection: %w", err)
	}
	conversationID, turnID, err := h.allocateInteractionIdentity(request.ConversationID)
	if err != nil {
		return preparedInteraction{}, err
	}
	prepared := preparedInteraction{scope: scope, request: interaction.Request{
		ConversationID: conversationID, TurnID: turnID, UserInput: request.UserInput,
		InReplyToTurnID:        request.InReplyToTurnID,
		ConfirmUnderstandingID: request.ConfirmUnderstandingID,
	}}
	prepared.request.RequestID = strings.TrimSpace(request.RequestID)
	if prepared.request.RequestID == "" {
		prepared.request.RequestID = turnID
	}
	if len(request.Inputs) != 0 {
		if err := authority.ValidateScopeForInputSpecs(scope, request.Inputs); err != nil {
			return preparedInteraction{}, fmt.Errorf("authorize interaction inputs before registration: %w", err)
		}
		prepared.inputs, err = work.RegisterInputs(request.Inputs)
		if err != nil {
			return preparedInteraction{}, fmt.Errorf("register interaction inputs: %w", err)
		}
		if err := authority.ValidateScopeForDisclosureInputs(scope, prepared.inputs); err != nil {
			return preparedInteraction{}, fmt.Errorf("authorize interaction input disclosure: %w", err)
		}
	}
	workspace := strings.TrimSpace(request.Workspace)
	if !interactionScopeRequested(scope) || (workspace == "" && len(prepared.inputs) == 0) {
		prepared.request.Inputs = append([]work.InputArtifact(nil), prepared.inputs...)
		return prepared, nil
	}
	if workspace != "" {
		workspace, err = filepath.Abs(workspace)
		if err != nil {
			return preparedInteraction{}, fmt.Errorf("resolve interaction workspace: %w", err)
		}
		if err := authority.ValidateScopeForWorkspace(scope, workspace); err != nil {
			return preparedInteraction{}, fmt.Errorf("validate interaction workspace Authority: %w", err)
		}
	}
	authorityID, err := h.nextID("authority")
	if err != nil {
		return preparedInteraction{}, err
	}
	grant, err := h.dependencies.AuthorityGovernor.NewInteractionGrant(authorityID, conversationID, turnID, scope)
	if err != nil {
		return preparedInteraction{}, fmt.Errorf("create Interaction Authority Grant: %w", err)
	}
	prepared.request.Workspace = workspace
	prepared.request.Inputs = append([]work.InputArtifact(nil), prepared.inputs...)
	prepared.request.Authority = grant
	return prepared, nil
}

func (h *TurnHost) allocateInteractionIdentity(requestedConversationID string) (string, string, error) {
	h.identityMu.Lock()
	defer h.identityMu.Unlock()
	conversationID := strings.TrimSpace(requestedConversationID)
	if conversationID == "" {
		if h.defaultConversationID == "" {
			id, err := h.nextID("conversation")
			if err != nil {
				return "", "", err
			}
			h.defaultConversationID = id
		}
		conversationID = h.defaultConversationID
	}
	turnID, err := h.nextID("turn")
	if err != nil {
		return "", "", err
	}
	return conversationID, turnID, nil
}

func interactionScopeRequested(scope authority.Scope) bool {
	for _, capability := range scope.Capabilities {
		if capability == authority.ReadLocal || capability == authority.DiscloseToModel {
			return true
		}
	}
	return false
}

// RecoverInterruptedRuns pauses work that was left running by a previous
// process. It never calls a model, tool, Harness, or diagnoser; only an explicit
// later HandleTurn continuation can resume execution.
func (h *TurnHost) RecoverInterruptedRuns(ctx context.Context) ([]Receipt, error) {
	if h == nil {
		return nil, fmt.Errorf("AIP TurnHost is required")
	}
	runIDs, err := h.dependencies.Store.ListRunIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list Runs for recovery: %w", err)
	}
	receipts := make([]Receipt, 0)
	for _, runID := range runIDs {
		lease, leaseErr := h.acquireRunLease(runID)
		if errors.Is(leaseErr, ErrRunActive) {
			continue
		}
		if leaseErr != nil {
			return nil, fmt.Errorf("acquire recovery ownership for Run %q: %w", runID, leaseErr)
		}
		receipt, recovered, recoverErr := h.recoverInterruptedRun(ctx, runID)
		lease.Release()
		if recoverErr != nil {
			return nil, recoverErr
		}
		if recovered {
			receipts = append(receipts, receipt)
		}
	}
	return receipts, nil
}

func (h *TurnHost) recoverInterruptedRun(ctx context.Context, runID string) (Receipt, bool, error) {
	run, loadErr := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, runID)
	if loadErr != nil {
		return Receipt{}, false, fmt.Errorf("restore Run %q for recovery: %w", runID, loadErr)
	}
	if run.Status() != work.RunRunning {
		return Receipt{}, false, nil
	}
	attemptIDs := run.AttemptIDs()
	attempt, loadErr := h.dependencies.Store.LoadAttempt(h.dependencies.WorkGovernor, runID, len(attemptIDs))
	if loadErr != nil {
		return Receipt{}, false, fmt.Errorf("restore current Attempt for Run %q: %w", runID, loadErr)
	}
	finishedAt := h.now()
	blockReason := "execution was interrupted by an AIP process restart"
	if attempt.Status() == work.AttemptSucceeded {
		blockReason = "verification was interrupted by an AIP process restart"
	}
	blocked, transitionErr := h.dependencies.WorkGovernor.BlockRun(run, blockReason, finishedAt)
	if transitionErr != nil {
		return Receipt{}, false, fmt.Errorf("pause Run %q: %w", runID, transitionErr)
	}
	recoveredAttempt := attempt
	switch attempt.Status() {
	case work.AttemptRunning:
		recoveredAttempt, transitionErr = h.dependencies.WorkGovernor.InterruptAttempt(run, attempt, "AIP process ended before the Attempt completed", finishedAt)
		if transitionErr == nil {
			transitionErr = h.dependencies.Store.SaveInterruptionAndBlock(ctx, run, attempt, recoveredAttempt, blocked)
		}
	case work.AttemptSucceeded:
		transitionErr = h.dependencies.Store.SaveRun(ctx, run, blocked)
	default:
		transitionErr = fmt.Errorf("running Run has non-recoverable current Attempt %q", attempt.Status())
	}
	if transitionErr != nil {
		return Receipt{}, false, fmt.Errorf("persist recovery for Run %q: %w", runID, transitionErr)
	}
	view, projectErr := presentation.ProjectInterruption(blocked)
	if projectErr != nil {
		return Receipt{}, false, fmt.Errorf("project recovery for Run %q: %w", runID, projectErr)
	}
	return Receipt{
		Disposition: interaction.Run, Message: view.Summary, RunID: blocked.ID(), AttemptID: recoveredAttempt.ID(),
		RunStatus: blocked.Status(), Verification: outcome.Unverified, Delivery: outcome.DeliveryNone, View: &view,
	}, true, nil
}

func (h *TurnHost) handleRun(ctx context.Context, request TurnRequest, interactionRequest interaction.Request, interactionResult interaction.Result, inputs []work.InputArtifact, scope authority.Scope) (Receipt, error) {
	requestedWorkspace := strings.TrimSpace(request.Workspace)
	if requestedWorkspace == "" {
		return Receipt{}, fmt.Errorf("source workspace is required for a Run")
	}
	workspace, err := filepath.Abs(requestedWorkspace)
	if err != nil {
		return Receipt{}, fmt.Errorf("resolve source workspace: %w", err)
	}
	info, err := os.Stat(workspace)
	if err != nil || !info.IsDir() {
		return Receipt{}, fmt.Errorf("source workspace must be a directory: %w", err)
	}
	if err := authority.ValidateScopeForWorkspace(scope, workspace); err != nil {
		return Receipt{}, fmt.Errorf("validate explicit Authority: %w", err)
	}
	if err := work.ValidateInputsCurrent(inputs); err != nil {
		return Receipt{}, fmt.Errorf("validate task inputs before Run: %w", err)
	}
	if err := authority.ValidateScopeForInputs(scope, inputs); err != nil {
		return Receipt{}, fmt.Errorf("validate task input Authority: %w", err)
	}
	runID, err := h.nextID("run")
	if err != nil {
		return Receipt{}, err
	}
	authorityID, err := h.nextID("authority")
	if err != nil {
		return Receipt{}, err
	}
	createdAt := h.now()
	contract, err := h.dependencies.WorkGovernor.NewTaskContractRevisionWithInputs(runID, 1, *interactionResult.Contract, inputs, createdAt)
	if err != nil {
		return Receipt{}, fmt.Errorf("create Task Contract: %w", err)
	}
	runRoot := filepath.Join(h.dependencies.CandidateRoot, runID)
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		return Receipt{}, fmt.Errorf("create Run candidate root: %w", err)
	}
	run, err := h.dependencies.WorkGovernor.NewRun(work.NewRunParams{
		ID: runID, ContractRevision: contract, AuthorityGrantID: authorityID,
		ConversationID: interactionRequest.ConversationID, RequestID: interactionRequest.RequestID,
		TurnID: interactionRequest.TurnID, UnderstandingID: interactionResult.UnderstandingID,
		CandidateWorkspaceRoot: runRoot, CreatedAt: createdAt,
	})
	if err != nil {
		return Receipt{}, fmt.Errorf("create Run: %w", err)
	}
	attempt, err := h.dependencies.WorkGovernor.NewAttempt(run, 1, createdAt)
	if err != nil {
		return Receipt{}, fmt.Errorf("create Attempt: %w", err)
	}
	grant, err := h.dependencies.AuthorityGovernor.NewRunGrant(authorityID, run, scope)
	if err != nil {
		return Receipt{}, fmt.Errorf("create Authority Grant: %w", err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, workspace)
	if err != nil {
		return Receipt{}, fmt.Errorf("create candidate: %w", err)
	}
	if err := h.dependencies.Store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		return Receipt{}, fmt.Errorf("persist initial work: %w", err)
	}
	return h.executeWithActivity(ctx, run.ID(), func(runCtx context.Context) (Receipt, error) {
		return h.executeAttempt(runCtx, contract, run, attempt, grant, candidate, eventIdentity{
			conversationID: run.ConversationID(), requestID: run.RequestID(), turnID: run.TurnID(),
		})
	})
}

func (h *TurnHost) receiptForExistingRun(run work.RunRecord, request interaction.Request) Receipt {
	message := "This request already owns an AIP Run."
	switch run.Status() {
	case work.RunRunning:
		message = "This task is already running."
	case work.RunBlocked:
		message = "This task is paused and can be continued."
	case work.RunCompleted:
		message = "This task is already completed."
	case work.RunCancelled:
		message = "This task was cancelled."
	case work.RunFailed:
		message = "This task has ended without completion."
	}
	return Receipt{
		Disposition: interaction.Run, Message: message, RequestID: request.RequestID,
		TurnID: run.TurnID(), UnderstandingID: run.UnderstandingID(), RunID: run.ID(), RunStatus: run.Status(),
	}
}

func (h *TurnHost) handleContinuation(ctx context.Context, runID string, identity eventIdentity) (Receipt, error) {
	return h.executeWithActivity(ctx, runID, func(runCtx context.Context) (Receipt, error) {
		return h.continueRun(runCtx, runID, identity)
	})
}

func (h *TurnHost) continueRun(ctx context.Context, runID string, identity eventIdentity) (Receipt, error) {
	blockedRun, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, runID)
	if err != nil {
		return Receipt{}, fmt.Errorf("restore Run: %w", err)
	}
	if blockedRun.ConversationID() != "" && identity.conversationID != blockedRun.ConversationID() {
		return Receipt{}, fmt.Errorf("Run %q belongs to another conversation", runID)
	}
	if blockedRun.Status() != work.RunBlocked {
		return Receipt{}, fmt.Errorf("Run %q is %q, not blocked", runID, blockedRun.Status())
	}
	attemptIDs := blockedRun.AttemptIDs()
	previousAttempt, err := h.dependencies.Store.LoadAttempt(h.dependencies.WorkGovernor, runID, len(attemptIDs))
	if err != nil {
		return Receipt{}, fmt.Errorf("restore latest Attempt: %w", err)
	}
	if previousAttempt.Status() != work.AttemptFailed && previousAttempt.Status() != work.AttemptInterrupted && previousAttempt.Status() != work.AttemptSucceeded {
		return Receipt{}, fmt.Errorf("Run %q is not blocked by a continuable Attempt", runID)
	}
	contract, err := h.dependencies.Store.LoadCurrentTaskContract(h.dependencies.WorkGovernor, runID)
	if err != nil {
		return Receipt{}, fmt.Errorf("restore Task Contract: %w", err)
	}
	if err := work.ValidateInputsCurrent(contract.Inputs()); err != nil {
		return Receipt{}, fmt.Errorf("validate current task inputs: %w", err)
	}
	grant, err := h.dependencies.Store.LoadAuthority(h.dependencies.AuthorityGovernor, h.dependencies.WorkGovernor, runID)
	if err != nil {
		return Receipt{}, fmt.Errorf("restore Authority: %w", err)
	}
	if previousAttempt.Status() == work.AttemptSucceeded {
		resumedRun, resumeErr := h.dependencies.WorkGovernor.ResumeVerification(blockedRun, previousAttempt, h.now())
		if resumeErr != nil {
			return Receipt{}, fmt.Errorf("resume verification: %w", resumeErr)
		}
		if saveErr := h.dependencies.Store.SaveRun(ctx, blockedRun, resumedRun); saveErr != nil {
			return Receipt{}, fmt.Errorf("persist verification resumption: %w", saveErr)
		}
		candidate, restoreErr := work.NewCandidateFactory().RestoreSealed(resumedRun, previousAttempt)
		if restoreErr != nil {
			return Receipt{}, fmt.Errorf("restore sealed candidate: %w", restoreErr)
		}
		evidence, loadErr := h.dependencies.Store.LoadAttemptEvidence(
			h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, runID, previousAttempt.Sequence(),
		)
		if loadErr != nil {
			return Receipt{}, fmt.Errorf("restore verification Evidence: %w", loadErr)
		}
		return h.verifyAttempt(ctx, contract, resumedRun, previousAttempt, grant, candidate, evidence)
	}
	history, err := h.attemptHistory(blockedRun)
	if err != nil {
		return Receipt{}, err
	}
	failures := 0
	for _, item := range history {
		if item.Status() == work.AttemptFailed {
			failures++
		}
	}
	if failures >= 3 {
		evidence, loadErr := h.dependencies.Store.LoadAttemptEvidence(
			h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, runID, previousAttempt.Sequence(),
		)
		if loadErr != nil {
			return Receipt{}, fmt.Errorf("restore exhausted Repair Evidence: %w", loadErr)
		}
		ids := evidenceIDs(evidence)
		view, projectErr := presentation.ProjectRepairExhausted(blockedRun, ids)
		if projectErr != nil {
			return Receipt{}, fmt.Errorf("project exhausted Repair: %w", projectErr)
		}
		return Receipt{
			Disposition: interaction.Run, Message: view.Summary, RunID: blockedRun.ID(), AttemptID: previousAttempt.ID(),
			EvidenceIDs: ids, RunStatus: blockedRun.Status(), Verification: outcome.Unverified,
			Delivery: outcome.DeliveryNone, View: &view,
		}, nil
	}
	repairDiagnosis, diagnosisEvidence, err := h.repairDiagnosisBeforeThirdAttempt(ctx, contract, blockedRun, previousAttempt, history)
	if err != nil {
		return Receipt{}, err
	}
	if repairDiagnosis != nil && repairDiagnosis.Scope != outcome.RepairLocal {
		view, projectErr := presentation.ProjectRepairDiagnosis(blockedRun, *repairDiagnosis, diagnosisEvidence)
		if projectErr != nil {
			return Receipt{}, fmt.Errorf("project repair diagnosis: %w", projectErr)
		}
		return Receipt{
			Disposition: interaction.Run, Message: view.Summary, RunID: blockedRun.ID(), AttemptID: previousAttempt.ID(),
			EvidenceIDs: diagnosisEvidence, RunStatus: blockedRun.Status(), Verification: outcome.Unverified,
			Delivery: outcome.DeliveryNone, View: &view,
		}, nil
	}
	resumedRun, nextAttempt, err := h.dependencies.WorkGovernor.ResumeRun(blockedRun, h.now())
	if err != nil {
		return Receipt{}, fmt.Errorf("resume Run: %w", err)
	}
	candidate, err := work.NewCandidateFactory().Continue(resumedRun, previousAttempt, nextAttempt)
	if err != nil {
		return Receipt{}, fmt.Errorf("continue candidate: %w", err)
	}
	if err := h.dependencies.Store.SaveResumption(ctx, blockedRun, resumedRun, nextAttempt); err != nil {
		return Receipt{}, fmt.Errorf("persist Run resumption: %w", err)
	}
	return h.executeAttempt(ctx, contract, resumedRun, nextAttempt, grant, candidate, identity)
}

func (h *TurnHost) attemptHistory(run work.RunRecord) ([]work.AttemptRecord, error) {
	history := make([]work.AttemptRecord, 0, len(run.AttemptIDs()))
	for sequence := 1; sequence <= len(run.AttemptIDs()); sequence++ {
		attempt, err := h.dependencies.Store.LoadAttempt(h.dependencies.WorkGovernor, run.ID(), sequence)
		if err != nil {
			return nil, fmt.Errorf("restore implementation history: %w", err)
		}
		history = append(history, attempt)
	}
	return history, nil
}

func (h *TurnHost) repairDiagnosisBeforeThirdAttempt(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, latest work.AttemptRecord, history []work.AttemptRecord) (*outcome.RepairDiagnosis, []string, error) {
	var failed []work.AttemptRecord
	for _, attempt := range history {
		if attempt.Status() == work.AttemptFailed {
			failed = append(failed, attempt)
		}
	}
	if len(failed) < 2 {
		return nil, nil, nil
	}
	previous, lastFailure := failed[len(failed)-2], failed[len(failed)-1]
	previousEvidence, err := h.dependencies.Store.LoadAttemptEvidence(
		h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run.ID(), previous.Sequence(),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("restore previous failure Evidence: %w", err)
	}
	failureEvidence, err := h.dependencies.Store.LoadAttemptEvidence(
		h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run.ID(), lastFailure.Sequence(),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("restore latest failure Evidence: %w", err)
	}
	request, err := diagnosis.NewRequest(
		contract,
		diagnosis.AttemptFacts{Attempt: previous, Evidence: previousEvidence},
		diagnosis.AttemptFacts{Attempt: lastFailure, Evidence: failureEvidence},
		history[previous.Sequence():lastFailure.Sequence()-1]...,
	)
	if errors.Is(err, diagnosis.ErrFailuresDiffer) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("build Repair diagnosis: %w", err)
	}
	latestEvidence, err := h.dependencies.Store.LoadAttemptEvidence(
		h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run.ID(), latest.Sequence(),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("restore current Attempt Evidence: %w", err)
	}
	// A setup interruption does not change the failure pair. The diagnosis
	// belongs to that pair even when a newer interrupted record now exists.
	for _, item := range history[lastFailure.Sequence()-1:] {
		records, err := h.dependencies.Store.LoadAttemptEvidence(
			h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run.ID(), item.Sequence(),
		)
		if err != nil {
			return nil, nil, fmt.Errorf("restore persisted Repair diagnosis: %w", err)
		}
		for _, record := range records {
			if existing, ok := record.RepairDiagnosis(); ok {
				if err := request.ValidateResult(existing); err != nil {
					return nil, nil, fmt.Errorf("validate persisted Repair diagnosis: %w", err)
				}
				return &existing, evidenceIDs(records), nil
			}
		}
	}
	result, err := h.dependencies.Diagnoser.Diagnose(ctx, request)
	if err != nil {
		return nil, nil, fmt.Errorf("diagnose repeated failure: %w", err)
	}
	if err := request.ValidateResult(result); err != nil {
		return nil, nil, fmt.Errorf("validate Repair diagnosis: %w", err)
	}
	id, err := h.nextID("evidence")
	if err != nil {
		return nil, nil, err
	}
	record, err := h.dependencies.OutcomeGovernor.RecordRepairDiagnosis(id, contract, run, latest, result)
	if err != nil {
		return nil, nil, fmt.Errorf("record Repair diagnosis: %w", err)
	}
	if err := h.dependencies.Store.SaveEvidence(ctx, contract, run, latest, record); err != nil {
		return nil, nil, fmt.Errorf("persist Repair diagnosis: %w", err)
	}
	latestEvidence = append(latestEvidence, record)
	return &result, evidenceIDs(latestEvidence), nil
}

func (h *TurnHost) executeAttempt(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, grant authority.Grant, candidate work.Candidate, identity eventIdentity) (Receipt, error) {
	identity.runID = run.ID()
	identity.attemptID = attempt.ID()
	executionRequest := execution.Request{
		RunID: run.ID(), AttemptID: attempt.ID(), Workspace: candidate.WorkspacePath(),
		Contract: contract, Authority: grant, Approver: h.approvals.bind(identity),
		Sink: h.events.executionSink(identity),
	}
	executionResult, err := h.dependencies.Engine.Execute(ctx, executionRequest)
	if err != nil {
		executionResult = execution.Result{
			Facts: []execution.Fact{execution.NewExecutionErrorFact(err)}, CandidateRoot: candidate.WorkspacePath(),
		}
	}
	if err := execution.ValidateResult(executionRequest, executionResult); err != nil {
		executionResult = execution.Result{
			Facts:         []execution.Fact{execution.NewExecutionErrorFact(fmt.Errorf("validate execution facts: %w", err))},
			CandidateRoot: candidate.WorkspacePath(),
		}
	}
	if ctx.Err() != nil {
		return h.finishInterruptedAttempt(context.WithoutCancel(ctx), contract, run, attempt, executionResult.Facts, "execution was stopped")
	}
	if executionResult.CandidateRoot != candidate.WorkspacePath() {
		executionResult = execution.Result{
			Facts:         []execution.Fact{execution.NewExecutionErrorFact(fmt.Errorf("Execution Engine did not return the current candidate"))},
			CandidateRoot: candidate.WorkspacePath(),
		}
	}
	if failure, beforeWork := executionFailure(executionResult.Facts); failure != "" {
		return h.finishStoppedAttempt(ctx, contract, run, attempt, executionResult.Facts, failure, beforeWork)
	}
	finishedAttempt, err := h.dependencies.WorkGovernor.SucceedAttempt(run, attempt, candidate, h.now())
	if err != nil {
		return Receipt{}, fmt.Errorf("seal Attempt candidate: %w", err)
	}
	if err := h.dependencies.Store.SaveAttempt(ctx, run, attempt, finishedAttempt); err != nil {
		return Receipt{}, fmt.Errorf("persist Attempt result: %w", err)
	}

	evidence := make([]outcome.EvidenceRecord, 0, len(executionResult.Facts)+4)
	for _, fact := range executionResult.Facts {
		record, recordErr := h.recordExecutionEvidence(ctx, contract, run, finishedAttempt, fact)
		if recordErr != nil {
			return Receipt{}, recordErr
		}
		evidence = append(evidence, record)
	}
	return h.verifyAttempt(ctx, contract, run, finishedAttempt, grant, candidate, evidence)
}

func (h *TurnHost) finishInterruptedAttempt(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, facts []execution.Fact, reason string) (Receipt, error) {
	finishedAt := h.now()
	interrupted, err := h.dependencies.WorkGovernor.InterruptAttempt(run, attempt, reason, finishedAt)
	if err != nil {
		return Receipt{}, fmt.Errorf("interrupt Attempt: %w", err)
	}
	blocked, err := h.dependencies.WorkGovernor.BlockRun(run, "execution stopped by user", finishedAt)
	if err != nil {
		return Receipt{}, fmt.Errorf("block interrupted Run: %w", err)
	}
	if err := h.dependencies.Store.SaveInterruptionAndBlock(ctx, run, attempt, interrupted, blocked); err != nil {
		return Receipt{}, fmt.Errorf("persist execution interruption: %w", err)
	}
	evidence := make([]outcome.EvidenceRecord, 0, len(facts))
	for _, fact := range facts {
		record, recordErr := h.recordExecutionEvidence(ctx, contract, blocked, interrupted, fact)
		if recordErr != nil {
			return Receipt{}, recordErr
		}
		evidence = append(evidence, record)
	}
	ids := evidenceIDs(evidence)
	view, err := presentation.ProjectInterruption(blocked)
	if err != nil {
		return Receipt{}, fmt.Errorf("project interrupted user view: %w", err)
	}
	return Receipt{
		Disposition: interaction.Run, Message: view.Summary, RunID: blocked.ID(), AttemptID: interrupted.ID(),
		EvidenceIDs: ids, RunStatus: blocked.Status(), Verification: outcome.Unverified,
		Delivery: outcome.DeliveryNone, View: &view,
	}, nil
}

func (h *TurnHost) verifyAttempt(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, finishedAttempt work.AttemptRecord, grant authority.Grant, candidate work.Candidate, evidence []outcome.EvidenceRecord) (Receipt, error) {
	request := outcome.VerifyRequest{Run: run, Attempt: finishedAttempt, Candidate: candidate, Contract: contract, Authority: grant}
	if err := request.Validate(); err != nil {
		return Receipt{}, fmt.Errorf("validate verification work: %w", err)
	}
	// Earlier verification remains in the immutable ledger, not in this
	// decision's evidence batch. Execution facts still refer to the same seal.
	currentEvidence := make([]outcome.EvidenceRecord, 0, len(evidence))
	for _, record := range evidence {
		if record.Source() != outcome.SourceHarness {
			currentEvidence = append(currentEvidence, record)
		}
	}
	evidence = currentEvidence
	findings, verifyErr := h.dependencies.Harness.Verify(ctx, request)
	if err := request.Validate(); err != nil {
		return Receipt{}, fmt.Errorf("verification changed sealed work: %w", err)
	}
	if err := ctx.Err(); err != nil {
		verifyErr = err
		// Only durable finalization outlives cancellation, never model/tool work.
		finalizeContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		ctx = finalizeContext
	}
	if verifyErr != nil {
		// An interrupted verifier supplies no trusted result batch. Do not
		// publish raw provider errors, which may contain credentials.
		findings = []outcome.Finding{{ID: "verification-unavailable", Condition: "independent verification is available",
			Status: outcome.FindingUnavailable, Required: true, Detail: "Independent verification could not complete; retry verification on the preserved candidate."}}
	}
	for _, finding := range findings {
		record, recordErr := h.recordHarnessEvidence(ctx, contract, run, finishedAttempt, finding)
		if recordErr != nil {
			return Receipt{}, recordErr
		}
		evidence = append(evidence, record)
	}
	acceptanceID, err := h.nextID("acceptance")
	if err != nil {
		return Receipt{}, err
	}
	acceptance, err := h.dependencies.OutcomeGovernor.Evaluate(acceptanceID, contract, run, finishedAttempt, evidence)
	if err != nil {
		return Receipt{}, fmt.Errorf("evaluate Acceptance: %w", err)
	}
	if err := h.dependencies.Store.SaveAcceptance(ctx, contract, run, finishedAttempt, acceptance, evidence); err != nil {
		return Receipt{}, fmt.Errorf("persist Acceptance: %w", err)
	}

	var finalRun work.RunRecord
	if verifyErr != nil {
		finalRun, err = h.dependencies.WorkGovernor.BlockRun(run, "independent verification is unavailable", h.now())
	} else if acceptance.BlocksCompletion() {
		finalRun, err = h.dependencies.WorkGovernor.BlockRun(run, "required verification did not pass", h.now())
	} else {
		finalRun, err = h.dependencies.WorkGovernor.CompleteRun(run, acceptance.ID(), h.now())
	}
	if err != nil {
		return Receipt{}, fmt.Errorf("transition Run: %w", err)
	}
	deliveryID, err := h.nextID("delivery")
	if err != nil {
		return Receipt{}, err
	}
	limits := acceptance.UnmetConditions()
	if acceptance.Strength() != outcome.Verified && len(limits) == 0 {
		limits = []string{"required verification evidence is not available"}
	}
	delivery, err := h.dependencies.OutcomeGovernor.OfferCandidate(deliveryID, finalRun, finishedAttempt, candidate, acceptance, limits)
	if err != nil {
		return Receipt{}, fmt.Errorf("offer candidate: %w", err)
	}
	finalRun, err = h.dependencies.WorkGovernor.AttachOutcomeDelivery(finalRun, delivery.ID())
	if err != nil {
		return Receipt{}, fmt.Errorf("link Delivery candidate: %w", err)
	}
	if err := h.dependencies.Store.PublishRunOutcome(ctx, run, finalRun, finishedAttempt, acceptance, delivery); err != nil {
		return Receipt{}, fmt.Errorf("publish Run outcome: %w", err)
	}
	view, err := presentation.Project(finalRun, acceptance.Strength(), &delivery, evidenceIDs(evidence))
	if err != nil {
		return Receipt{}, fmt.Errorf("project user view: %w", err)
	}

	return Receipt{
		Disposition: interaction.Run, Message: view.Summary,
		RunID: run.ID(), AttemptID: finishedAttempt.ID(), EvidenceIDs: evidenceIDs(evidence),
		AcceptanceID: acceptance.ID(), DeliveryID: delivery.ID(), RunStatus: finalRun.Status(),
		Verification: acceptance.Strength(), Delivery: delivery.Status(), View: &view,
	}, nil
}

func (h *TurnHost) finishStoppedAttempt(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, facts []execution.Fact, failure string, beforeWork bool) (Receipt, error) {
	finishedAt := h.now()
	closeAttempt := h.dependencies.WorkGovernor.FailAttempt
	persist := h.dependencies.Store.SaveFailureAndBlock
	reason := "execution did not finish"
	if beforeWork {
		closeAttempt = h.dependencies.WorkGovernor.InterruptAttempt
		persist = h.dependencies.Store.SaveInterruptionAndBlock
		reason = "execution could not start"
	}
	failedAttempt, err := closeAttempt(run, attempt, failure, finishedAt)
	if err != nil {
		return Receipt{}, fmt.Errorf("fail Attempt: %w", err)
	}
	blockedRun, err := h.dependencies.WorkGovernor.BlockRun(run, reason, finishedAt)
	if err != nil {
		return Receipt{}, fmt.Errorf("block Run: %w", err)
	}
	if err := persist(ctx, run, attempt, failedAttempt, blockedRun); err != nil {
		return Receipt{}, fmt.Errorf("persist execution failure: %w", err)
	}
	evidence := make([]outcome.EvidenceRecord, 0, len(facts))
	for _, fact := range facts {
		record, recordErr := h.recordExecutionEvidence(ctx, contract, blockedRun, failedAttempt, fact)
		if recordErr != nil {
			return Receipt{}, recordErr
		}
		evidence = append(evidence, record)
	}
	ids := evidenceIDs(evidence)
	view, err := presentation.Project(blockedRun, outcome.Unverified, nil, ids)
	if err != nil {
		return Receipt{}, fmt.Errorf("project blocked user view: %w", err)
	}
	return Receipt{
		Disposition: interaction.Run, Message: view.Summary,
		RunID: blockedRun.ID(), AttemptID: failedAttempt.ID(), EvidenceIDs: ids,
		RunStatus: blockedRun.Status(), Verification: outcome.Unverified,
		Delivery: outcome.DeliveryNone, View: &view,
	}, nil
}

func executionFailure(facts []execution.Fact) (string, bool) {
	for _, fact := range facts {
		if fact.Kind == execution.FactExecutionError && fact.ExecutionFailure != nil {
			return fact.ExecutionFailure.Message, fact.ExecutionFailure.BeforeWork
		}
	}
	return "", false
}

func (h *TurnHost) recordExecutionEvidence(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, fact execution.Fact) (outcome.EvidenceRecord, error) {
	id, err := h.nextID("evidence")
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	record, err := h.dependencies.OutcomeGovernor.RecordExecutionFact(id, contract, run, attempt, fact)
	if err == nil {
		err = h.dependencies.Store.SaveEvidence(ctx, contract, run, attempt, record)
	}
	return record, err
}

func (h *TurnHost) recordHarnessEvidence(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, finding outcome.Finding) (outcome.EvidenceRecord, error) {
	id, err := h.nextID("evidence")
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	record, err := h.dependencies.OutcomeGovernor.RecordHarnessFinding(id, contract, run, attempt, finding)
	if err == nil {
		err = h.dependencies.Store.SaveEvidence(ctx, contract, run, attempt, record)
	}
	return record, err
}

func (h *TurnHost) nextID(kind string) (string, error) {
	h.resourcesMu.Lock()
	defer h.resourcesMu.Unlock()
	id, err := h.dependencies.IDs.Next(kind)
	if err != nil {
		return "", fmt.Errorf("allocate %s id: %w", kind, err)
	}
	if strings.TrimSpace(id) == "" {
		return "", fmt.Errorf("allocate %s id: empty id", kind)
	}
	return id, nil
}

func (h *TurnHost) now() time.Time {
	h.resourcesMu.Lock()
	defer h.resourcesMu.Unlock()
	return h.dependencies.Clock.Now()
}

func evidenceIDs(records []outcome.EvidenceRecord) []string {
	ids := make([]string, len(records))
	for index, record := range records {
		ids[index] = record.ID()
	}
	return ids
}
