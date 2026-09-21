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

	"reasonix/internal/agent"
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
	CommittedRequest(conversationID, requestID string) (requestHash, turnID string, found bool, err error)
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
	ApplyManager      *outcome.ApplyManager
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
	ConversationID  string                       `json:"conversation_id,omitempty"`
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
			return Receipt{}, fmt.Errorf("conversation ID is required to continue an AIP Run")
		}
		conversationID, turnID, err := h.allocateInteractionIdentity(requestedConversationID)
		if err != nil {
			return Receipt{}, err
		}
		requestID := strings.TrimSpace(request.RequestID)
		if requestID == "" {
			requestID = turnID
		}
		runID := strings.TrimSpace(request.ContinueRunID)
		requestHash, err := interaction.ContinuationFingerprint(conversationID, runID)
		if err != nil {
			return Receipt{}, err
		}
		requestLease, err := h.acquireRequestLease(ctx, conversationID, requestID)
		if err != nil {
			return Receipt{}, err
		}
		defer requestLease.Release()
		if _, found, findErr := h.dependencies.Store.FindRunByRequest(
			ctx, h.dependencies.WorkGovernor, conversationID, requestID,
		); findErr != nil {
			return Receipt{}, fmt.Errorf("resolve initial request before continuation: %w", findErr)
		} else if found {
			return Receipt{}, fmt.Errorf("request ID was already committed with different input")
		}
		if _, _, found, findErr := h.dependencies.Decider.CommittedRequest(conversationID, requestID); findErr != nil {
			return Receipt{}, fmt.Errorf("resolve parent-conversation request before continuation: %w", findErr)
		} else if found {
			return Receipt{}, fmt.Errorf("request ID was already committed with different input")
		}
		if existing, committedHash, committedTurnID, found, findErr := h.dependencies.Store.FindRunActionByRequest(
			ctx, h.dependencies.WorkGovernor, conversationID, requestID,
		); findErr != nil {
			return Receipt{}, fmt.Errorf("resolve committed continuation: %w", findErr)
		} else if found {
			if existing.ID() != runID || committedHash != requestHash {
				return Receipt{}, fmt.Errorf("request ID was already committed with different input")
			}
			receipt, inspectErr := h.InspectRun(conversationID, existing.ID())
			receipt.RequestID = requestID
			receipt.TurnID = committedTurnID
			receipt.ConversationID = conversationID
			return receipt, inspectErr
		}
		receipt, continuationErr := h.handleContinuation(ctx, runID, eventIdentity{
			conversationID: conversationID, requestID: requestID, requestHash: requestHash, turnID: turnID,
		})
		receipt.RequestID = requestID
		receipt.TurnID = turnID
		if _, committedHash, committedTurnID, found, findErr := h.dependencies.Store.FindRunActionByRequest(
			ctx, h.dependencies.WorkGovernor, conversationID, requestID,
		); findErr == nil && found && committedHash == requestHash {
			receipt.TurnID = committedTurnID
		}
		receipt.ConversationID = conversationID
		return receipt, continuationErr
	}
	prepared, err := h.prepareInteraction(request)
	if err != nil {
		return Receipt{}, err
	}
	conversationLease, err := h.acquireConversationLease(ctx, prepared.request.ConversationID)
	if err != nil {
		return Receipt{}, err
	}
	requestHash, err := interaction.RequestFingerprint(prepared.request)
	if err != nil {
		conversationLease.Release()
		return Receipt{}, err
	}
	requestLease, err := h.acquireRequestLease(ctx, prepared.request.ConversationID, prepared.request.RequestID)
	if err != nil {
		conversationLease.Release()
		return Receipt{}, err
	}
	defer requestLease.Release()
	if _, _, _, found, findErr := h.dependencies.Store.FindRunActionByRequest(
		ctx, h.dependencies.WorkGovernor, prepared.request.ConversationID, prepared.request.RequestID,
	); findErr != nil {
		conversationLease.Release()
		return Receipt{}, fmt.Errorf("resolve continuation request before initial turn: %w", findErr)
	} else if found {
		conversationLease.Release()
		return Receipt{}, fmt.Errorf("request ID was already committed with different input")
	}
	if existing, found, findErr := h.dependencies.Store.FindRunByRequest(ctx, h.dependencies.WorkGovernor, prepared.request.ConversationID, prepared.request.RequestID); findErr != nil {
		conversationLease.Release()
		return Receipt{}, fmt.Errorf("resolve committed request: %w", findErr)
	} else if found {
		conversationLease.Release()
		if existing.RequestHash() != "" && existing.RequestHash() != requestHash {
			return Receipt{}, fmt.Errorf("request ID was already committed with different input")
		}
		return h.receiptForExistingRun(existing, prepared.request), nil
	}
	result, err := h.dependencies.Decider.Decide(ctx, prepared.request)
	if err != nil {
		conversationLease.Release()
		if errors.Is(err, interaction.ErrInteractionFormat) {
			return Receipt{Message: "AIP could not form a valid turn. No work was started."}, err
		}
		return Receipt{}, err
	}
	if err := interaction.Validate(result); err != nil {
		conversationLease.Release()
		return Receipt{}, err
	}
	if strings.TrimSpace(result.TurnID) != "" {
		prepared.request.TurnID = result.TurnID
	}
	switch result.Disposition {
	case interaction.Chat:
		conversationLease.Release()
		return Receipt{Disposition: interaction.Chat, Message: result.Message, ConversationID: prepared.request.ConversationID, RequestID: prepared.request.RequestID, TurnID: prepared.request.TurnID}, nil
	case interaction.Explore:
		conversationLease.Release()
		return Receipt{Disposition: interaction.Explore, Message: result.Message, ConversationID: prepared.request.ConversationID, RequestID: prepared.request.RequestID, TurnID: prepared.request.TurnID}, nil
	case interaction.Clarify:
		conversationLease.Release()
		return Receipt{
			Disposition: interaction.Clarify, Message: result.Message, ConversationID: prepared.request.ConversationID, RequestID: prepared.request.RequestID, TurnID: prepared.request.TurnID,
			UnderstandingID: result.UnderstandingID, Understanding: cloneDraft(result.Contract),
		}, nil
	case interaction.Run:
		preparedRun, runLease, prepareErr := h.prepareRun(ctx, request, prepared.request, requestHash, result, prepared.inputs, prepared.scope)
		conversationLease.Release()
		if prepareErr != nil {
			return Receipt{}, prepareErr
		}
		receipt, runErr := h.executeWithAcquiredActivity(ctx, preparedRun.run.ConversationID(), preparedRun.run.ID(), runLease, func(runCtx context.Context) (Receipt, error) {
			return h.executeAttempt(runCtx, preparedRun.contract, preparedRun.run, preparedRun.attempt, preparedRun.grant, preparedRun.candidate, preparedRun.identity, result.Observations...)
		})
		receipt.RequestID = prepared.request.RequestID
		receipt.TurnID = prepared.request.TurnID
		receipt.ConversationID = prepared.request.ConversationID
		receipt.UnderstandingID = result.UnderstandingID
		receipt.Understanding = cloneDraft(result.Contract)
		return receipt, runErr
	default:
		conversationLease.Release()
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
	authorityFingerprint, err := authority.ScopeFingerprint(scope)
	if err != nil {
		return preparedInteraction{}, fmt.Errorf("fingerprint Authority selection: %w", err)
	}
	conversationID, turnID, err := h.allocateInteractionIdentity(request.ConversationID)
	if err != nil {
		return preparedInteraction{}, err
	}
	prepared := preparedInteraction{scope: scope, request: interaction.Request{
		ConversationID: conversationID, TurnID: turnID, UserInput: request.UserInput,
		InReplyToTurnID:        request.InReplyToTurnID,
		ConfirmUnderstandingID: request.ConfirmUnderstandingID,
		AuthorityFingerprint:   authorityFingerprint,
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
	pendingClosure, hasPendingClosure, pendingErr := h.dependencies.Store.PendingAttemptClosure(h.dependencies.WorkGovernor, run)
	if pendingErr != nil {
		return Receipt{}, false, fmt.Errorf("inspect interrupted Attempt commit for Run %q: %w", runID, pendingErr)
	}
	if hasPendingClosure && pendingClosure.FinishedAt() != nil {
		finishedAt = *pendingClosure.FinishedAt()
	}
	blockReason := "execution was interrupted by an AIP process restart"
	if attempt.Status() == work.AttemptSucceeded {
		blockReason = "verification was interrupted by an AIP process restart"
	}
	if hasPendingClosure && pendingClosure.Status() == work.AttemptFailed {
		blockReason = "execution stopped before its failed Attempt was fully committed"
	}
	blocked, transitionErr := h.dependencies.WorkGovernor.BlockRun(run, blockReason, finishedAt)
	if transitionErr != nil {
		return Receipt{}, false, fmt.Errorf("pause Run %q: %w", runID, transitionErr)
	}
	recoveredAttempt := attempt
	if hasPendingClosure {
		recoveredAttempt = pendingClosure
		switch pendingClosure.Status() {
		case work.AttemptFailed:
			transitionErr = h.dependencies.Store.SaveFailureAndBlock(ctx, run, attempt, pendingClosure, blocked)
		case work.AttemptInterrupted:
			transitionErr = h.dependencies.Store.SaveInterruptionAndBlock(ctx, run, attempt, pendingClosure, blocked)
		}
	} else {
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

type preparedRunExecution struct {
	contract  work.TaskContractRevision
	run       work.RunRecord
	attempt   work.AttemptRecord
	grant     authority.Grant
	candidate work.Candidate
	identity  eventIdentity
}

func (h *TurnHost) prepareRun(ctx context.Context, request TurnRequest, interactionRequest interaction.Request, requestHash string, interactionResult interaction.Result, inputs []work.InputArtifact, scope authority.Scope) (preparedRunExecution, *agent.SessionLease, error) {
	requestedWorkspace := strings.TrimSpace(request.Workspace)
	if requestedWorkspace == "" {
		return preparedRunExecution{}, nil, fmt.Errorf("source workspace is required for a Run")
	}
	workspace, err := filepath.Abs(requestedWorkspace)
	if err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("resolve source workspace: %w", err)
	}
	workspace, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("canonicalize source workspace: %w", err)
	}
	workspace = filepath.Clean(workspace)
	info, err := os.Stat(workspace)
	if err != nil || !info.IsDir() {
		return preparedRunExecution{}, nil, fmt.Errorf("source workspace must be a directory: %w", err)
	}
	if err := authority.ValidateScopeForWorkspace(scope, workspace); err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("validate explicit Authority: %w", err)
	}
	if err := work.ValidateInputsCurrent(inputs); err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("validate task inputs before Run: %w", err)
	}
	if err := authority.ValidateScopeForInputs(scope, inputs); err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("validate task input Authority: %w", err)
	}
	runID, err := h.nextID("run")
	if err != nil {
		return preparedRunExecution{}, nil, err
	}
	runLease, err := h.acquireRunLease(runID)
	if err != nil {
		return preparedRunExecution{}, nil, err
	}
	keepLease := false
	defer func() {
		if !keepLease {
			runLease.Release()
		}
	}()
	authorityID, err := h.nextID("authority")
	if err != nil {
		return preparedRunExecution{}, nil, err
	}
	createdAt := h.now()
	contract, err := h.dependencies.WorkGovernor.NewTaskContractRevisionWithInputs(runID, 1, *interactionResult.Contract, inputs, createdAt)
	if err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("create Task Contract: %w", err)
	}
	runRoot := filepath.Join(h.dependencies.CandidateRoot, runID)
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("create Run candidate root: %w", err)
	}
	run, err := h.dependencies.WorkGovernor.NewRun(work.NewRunParams{
		ID: runID, ContractRevision: contract, AuthorityGrantID: authorityID,
		ConversationID: interactionRequest.ConversationID, RequestID: interactionRequest.RequestID,
		RequestHash: requestHash,
		TurnID:      interactionRequest.TurnID, UnderstandingID: interactionResult.UnderstandingID,
		SourceWorkspace: workspace, CandidateWorkspaceRoot: runRoot, CreatedAt: createdAt,
	})
	if err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("create Run: %w", err)
	}
	attempt, err := h.dependencies.WorkGovernor.NewAttempt(run, 1, createdAt)
	if err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("create Attempt: %w", err)
	}
	grant, err := h.dependencies.AuthorityGovernor.NewRunGrant(authorityID, run, scope)
	if err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("create Authority Grant: %w", err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, workspace)
	if err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("create candidate: %w", err)
	}
	if err := h.dependencies.Store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		return preparedRunExecution{}, nil, fmt.Errorf("persist initial work: %w", err)
	}
	keepLease = true
	return preparedRunExecution{
		contract: contract, run: run, attempt: attempt, grant: grant, candidate: candidate,
		identity: eventIdentity{conversationID: run.ConversationID(), requestID: run.RequestID(), requestHash: run.RequestHash(), turnID: run.TurnID()},
	}, runLease, nil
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
		Disposition: interaction.Run, Message: message, ConversationID: run.ConversationID(), RequestID: request.RequestID,
		TurnID: run.TurnID(), UnderstandingID: run.UnderstandingID(), RunID: run.ID(), RunStatus: run.Status(),
	}
}

func (h *TurnHost) handleContinuation(ctx context.Context, runID string, identity eventIdentity) (Receipt, error) {
	return h.executeWithActivity(ctx, identity.conversationID, runID, func(runCtx context.Context) (Receipt, error) {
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
		candidate, restoreErr := work.NewCandidateFactory().RestoreSealed(blockedRun, previousAttempt)
		if restoreErr != nil {
			return Receipt{}, fmt.Errorf("restore sealed candidate: %w", restoreErr)
		}
		evidence, loadErr := h.dependencies.Store.LoadAttemptEvidence(
			h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, runID, previousAttempt.Sequence(),
		)
		if loadErr != nil {
			return Receipt{}, fmt.Errorf("restore verification Evidence: %w", loadErr)
		}
		resumedRun, resumeErr := h.dependencies.WorkGovernor.ResumeVerificationForRequest(
			blockedRun, previousAttempt, identity.requestID, identity.requestHash, identity.turnID, h.now(),
		)
		if resumeErr != nil {
			return Receipt{}, fmt.Errorf("resume verification: %w", resumeErr)
		}
		if saveErr := h.dependencies.Store.SaveRun(ctx, blockedRun, resumedRun); saveErr != nil {
			return Receipt{}, fmt.Errorf("persist verification resumption: %w", saveErr)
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
	repairDiagnosis, diagnosisEvidence, err := h.restoreRepairReview(ctx, contract, blockedRun, previousAttempt, history)
	if err != nil {
		return Receipt{}, err
	}
	liveReview := repairDiagnosis != nil
	terminalDiagnosis, terminalEvidence, err := h.repairDiagnosisBeforeThirdAttempt(ctx, contract, blockedRun, previousAttempt, history)
	if err != nil {
		return Receipt{}, err
	}
	coveredThrough := func(result *outcome.RepairDiagnosis) int {
		if result != nil {
			for _, item := range history {
				if item.ID() == result.AttemptIDs[len(result.AttemptIDs)-1] {
					return item.Sequence()
				}
			}
		}
		return 0
	}
	if terminalDiagnosis != nil && coveredThrough(terminalDiagnosis) >= coveredThrough(repairDiagnosis) {
		repairDiagnosis, diagnosisEvidence, liveReview = terminalDiagnosis, terminalEvidence, false
	}
	if repairDiagnosis != nil && repairDiagnosis.Scope != outcome.RepairLocal && repairDiagnosis.Scope != outcome.RepairStructural &&
		(!liveReview || repairDiagnosis.Scope == outcome.RepairSemantic || repairDiagnosis.Scope == outcome.RepairNoChange) {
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
	resumeAt := h.now()
	if pendingAttempt, found, pendingErr := h.dependencies.Store.PendingResumptionAttempt(h.dependencies.WorkGovernor, blockedRun); pendingErr != nil {
		return Receipt{}, fmt.Errorf("inspect interrupted Run resumption: %w", pendingErr)
	} else if found {
		if pendingAttempt.RequestID() != identity.requestID || pendingAttempt.RequestHash() != identity.requestHash {
			return Receipt{}, fmt.Errorf("Run resumption is already committed to a different request")
		}
		resumeAt = pendingAttempt.StartedAt()
		identity.turnID = pendingAttempt.TurnID()
	}
	resumedRun, nextAttempt, err := h.dependencies.WorkGovernor.ResumeRunForRequest(
		blockedRun, identity.requestID, identity.requestHash, identity.turnID, resumeAt,
	)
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
	var guidance []string
	if repairDiagnosis != nil {
		guidance = append(guidance, "Independent repair diagnosis (not new authority): "+string(repairDiagnosis.Scope)+"\n"+repairDiagnosis.Explanation+"\n"+repairDiagnosis.NextStep)
		if liveReview {
			guidance = append(guidance, "The user explicitly requested continuation after a repair pause. First inspect the unresolved cause and prerequisites using current facts. This is not evidence that they are resolved, permission to change the goal, or a request to repeat the failed patch.")
		}
	}
	return h.executeAttempt(ctx, contract, resumedRun, nextAttempt, grant, candidate, identity, guidance...)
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
				if len(existing.AttemptIDs) != 2 {
					continue // Live-loop observations are not this cross-Attempt pair.
				}
				if err := request.ValidateResult(existing); err != nil {
					return nil, nil, fmt.Errorf("validate persisted Repair diagnosis: %w", err)
				}
				return &existing, evidenceIDs(records), nil
			}
		}
	}
	record, err := h.diagnoseRepair(ctx, contract, run, latest, request)
	if err != nil {
		return nil, nil, err
	}
	result, _ := record.RepairDiagnosis()
	latestEvidence = append(latestEvidence, record)
	return &result, evidenceIDs(latestEvidence), nil
}

func (h *TurnHost) executeAttempt(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, grant authority.Grant, candidate work.Candidate, identity eventIdentity, observations ...string) (Receipt, error) {
	identity.runID = run.ID()
	identity.attemptID = attempt.ID()
	sourceWorkspace := run.SourceWorkspace()
	if sourceWorkspace == "" {
		// Pre-SourceWorkspace records keep the authenticated origin in their
		// Candidate metadata. Recovery narrows execution from that fact instead
		// of treating an empty historical field as broader authority.
		sourceWorkspace = candidate.SourcePath()
	}
	executionGrant, err := grant.ForCandidateExecution(sourceWorkspace, candidate.WorkspacePath())
	if err != nil {
		return Receipt{}, fmt.Errorf("project Authority for Execution Engine: %w", err)
	}
	executionRequest := execution.Request{
		RunID: run.ID(), AttemptID: attempt.ID(), Workspace: candidate.WorkspacePath(),
		Contract: contract, Authority: executionGrant, Approver: h.approvals.bind(identity),
		Sink:         h.events.executionSink(identity),
		Observations: observations,
	}
	review := &repairReview{host: h, contract: contract, run: run, attempt: attempt}
	executionRequest.Review = review.observe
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
	if review.stopped != nil {
		return h.finishRepairReview(ctx, contract, run, attempt, executionResult.Facts, review)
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

	evidence := append([]outcome.EvidenceRecord(nil), review.evidence...)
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
	blocked, err := h.dependencies.WorkGovernor.BlockRun(run, reason, finishedAt)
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
		if blockErr := h.blockVerificationIntegrityFailure(ctx, run); blockErr != nil {
			return Receipt{}, fmt.Errorf("verification changed sealed work: %v; persist blocked Run: %w", err, blockErr)
		}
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
		// publish raw provider errors, which may contain credentials. The
		// implementation Attempt remains succeeded while the Run stays resumable
		// for verification-only retry.
		findings = []outcome.Finding{{ID: "verification-unavailable", Condition: "independent verification is available",
			Status: outcome.FindingUnavailable, Required: false, Detail: "Independent verification could not complete; the sealed candidate remains available with this limit."}}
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

func (h *TurnHost) blockVerificationIntegrityFailure(ctx context.Context, run work.RunRecord) error {
	blocked, err := h.dependencies.WorkGovernor.BlockRun(run, "verification changed the sealed candidate", h.now())
	if err != nil {
		return err
	}
	return h.dependencies.Store.SaveRun(context.WithoutCancel(ctx), run, blocked)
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
