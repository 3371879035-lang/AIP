// Package host sequences AIP-owned modules for one top-level turn. It owns no
// duplicate lifecycle, authority, verification, or delivery state.
package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	"reasonix/internal/provider"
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
	Decider            Decider
	Engine             *execution.Engine
	Diagnoser          Diagnoser
	Harness            outcome.Harness
	InspectionOnDemand bool
	PrivateTextFilter  func(string) string
	Store              *state.Store
	WorkGovernor       *work.Governor
	AuthorityGovernor  *authority.Governor
	OutcomeGovernor    *outcome.Governor
	ApplyManager       *outcome.ApplyManager
	CandidateRoot      string
	Clock              Clock
	IDs                IDSource
	EventJournal       *EventJournal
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
	VerificationOnly       bool
}

// Receipt is a read-only snapshot of the typed records formed by this turn.
// It is not a second persistence model.
type Receipt struct {
	Disposition        interaction.Disposition      `json:"disposition"`
	Message            string                       `json:"message"`
	ConversationID     string                       `json:"conversation_id,omitempty"`
	RequestID          string                       `json:"request_id,omitempty"`
	TurnID             string                       `json:"turn_id,omitempty"`
	UnderstandingID    string                       `json:"understanding_id,omitempty"`
	Understanding      *work.ContractDraft          `json:"understanding,omitempty"`
	Inputs             []work.InputArtifact         `json:"inputs,omitempty"`
	RunID              string                       `json:"run_id,omitempty"`
	ContractRevisionID string                       `json:"contract_revision_id,omitempty"`
	AttemptID          string                       `json:"attempt_id,omitempty"`
	OutcomeAttemptID   string                       `json:"outcome_attempt_id,omitempty"`
	EvidenceIDs        []string                     `json:"evidence_ids,omitempty"`
	AcceptanceID       string                       `json:"acceptance_id,omitempty"`
	DeliveryID         string                       `json:"delivery_id,omitempty"`
	RunStatus          work.RunStatus               `json:"run_status,omitempty"`
	Verification       outcome.VerificationStrength `json:"verification,omitempty"`
	Delivery           outcome.DeliveryStatus       `json:"delivery,omitempty"`
	View               *presentation.View           `json:"view,omitempty"`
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

func (h *TurnHost) HandleTurn(ctx context.Context, request TurnRequest) (receipt Receipt, err error) {
	if h == nil {
		return Receipt{}, fmt.Errorf("AIP TurnHost is required")
	}
	if h.dependencies.PrivateTextFilter != nil {
		ctx = agent.WithPrivateTextFilter(ctx, h.dependencies.PrivateTextFilter)
	}
	runID := strings.TrimSpace(request.ContinueRunID)
	explicitContinuation := runID != ""
	if request.VerificationOnly && !explicitContinuation {
		return Receipt{}, fmt.Errorf("verification requires an existing Run")
	}
	var prepared preparedInteraction
	var requestHash string
	if explicitContinuation {
		if !request.Authority.IsZero() {
			return Receipt{}, fmt.Errorf("continuation uses the persisted Run Authority; a new permission selection cannot replace it")
		}
		requestedConversationID := strings.TrimSpace(request.ConversationID)
		if requestedConversationID == "" {
			return Receipt{}, fmt.Errorf("conversation ID is required to continue an AIP Run")
		}
		prepared.request.ConversationID, prepared.request.TurnID, err = h.allocateInteractionIdentity(requestedConversationID)
		if err != nil {
			return Receipt{}, err
		}
		prepared.request.RequestID = strings.TrimSpace(request.RequestID)
		if prepared.request.RequestID == "" {
			prepared.request.RequestID = prepared.request.TurnID
		}
		requestHash, err = interaction.ContinuationFingerprint(prepared.request.ConversationID, runID, request.VerificationOnly)
	} else {
		prepared, err = h.prepareInteraction(request)
		if err == nil {
			requestHash, err = interaction.RequestFingerprint(prepared.request)
		}
	}
	if err != nil {
		return Receipt{}, err
	}
	conversationLease, err := h.acquireConversationLease(ctx, prepared.request.ConversationID)
	if err != nil {
		return Receipt{}, err
	}
	// One conversation lease spans request deduplication, interaction and work.
	defer conversationLease.Release()
	requestLease, err := h.acquireRequestLease(ctx, prepared.request.ConversationID, prepared.request.RequestID)
	if err != nil {
		return Receipt{}, err
	}
	defer requestLease.Release()
	// Finish authorized delivery while this conversation still owns the turn.
	// Verification strength labels the result; it is not a second application permission.
	defer func() {
		if err != nil || h.dependencies.ApplyManager == nil || receipt.RunStatus != work.RunCompleted || receipt.Delivery != outcome.DeliveryCandidate {
			return
		}
		applied, applyErr := h.applyDelivery(ctx, receipt.ConversationID, receipt.RunID, receipt.DeliveryID, true)
		if applied.RunID != "" {
			applied.ConversationID, applied.RequestID, applied.TurnID = receipt.ConversationID, receipt.RequestID, receipt.TurnID
			applied.UnderstandingID, applied.Understanding, applied.Inputs = receipt.UnderstandingID, receipt.Understanding, receipt.Inputs
			receipt = applied
		}
		err = applyErr
	}()
	if explicitContinuation {
		if _, _, found, findErr := h.dependencies.Decider.CommittedRequest(prepared.request.ConversationID, prepared.request.RequestID); findErr != nil {
			return Receipt{}, fmt.Errorf("resolve parent-conversation request before continuation: %w", findErr)
		} else if found {
			return Receipt{}, fmt.Errorf("request ID was already committed with different input")
		}
	}
	if match, found, findErr := h.dependencies.Store.FindRunRequest(
		ctx, h.dependencies.WorkGovernor, prepared.request.ConversationID, prepared.request.RequestID,
	); findErr != nil {
		return Receipt{}, fmt.Errorf("resolve committed work request: %w", findErr)
	} else if found {
		existing := match.Run
		if (match.Continuation || match.Hash != "") && match.Hash != requestHash ||
			explicitContinuation && (!match.Continuation || existing.ID() != runID) {
			return Receipt{}, fmt.Errorf("request ID was already committed with different input")
		}
		receipt, err := h.inspectRun(existing)
		receipt.RequestID, receipt.TurnID, receipt.ConversationID = prepared.request.RequestID, match.TurnID, prepared.request.ConversationID
		if !match.Continuation {
			receipt.UnderstandingID = existing.UnderstandingID()
		}
		return receipt, err
	}
	result := interaction.Result{Disposition: interaction.Continue, RunID: runID}
	if !explicitContinuation {
		prepared.request.WorkContext, err = h.interactionWorkContext(ctx, prepared.request)
		if err != nil {
			return Receipt{}, fmt.Errorf("load current work context: %w", err)
		}
		prepared.request.ValidateResult = func(result interaction.Result) error {
			return h.validateInteractionTarget(prepared.request, result)
		}
		result, err = h.dependencies.Decider.Decide(ctx, prepared.request)
		if err != nil {
			if errors.Is(err, interaction.ErrInteractionFormat) {
				return Receipt{Message: "AIP could not form a valid turn. No work was started."}, err
			}
			return Receipt{}, err
		}
		if err := interaction.Validate(result); err != nil {
			return Receipt{}, err
		}
	}
	if strings.TrimSpace(result.TurnID) != "" {
		prepared.request.TurnID = result.TurnID
	}
	if !explicitContinuation {
		// Replays and alternate Deciders must pass the same Host policy.
		if err := h.validateInteractionTarget(prepared.request, result); err != nil {
			return Receipt{}, err
		}
	}
	switch result.Disposition {
	case interaction.Continue:
		current, loadErr := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, result.RunID)
		if loadErr != nil {
			return Receipt{}, loadErr
		}
		if current.Status() == work.RunCompleted && result.Contract != nil {
			return h.startRun(ctx, request, prepared, requestHash, result)
		}
		if owner, ok := h.dependencies.Decider.(interface {
			HasTaskRevision(string, string, string) (bool, error)
		}); ok && result.Contract == nil {
			run, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, result.RunID)
			if err != nil {
				return Receipt{}, err
			}
			pending, err := owner.HasTaskRevision(prepared.request.ConversationID, run.ID(), run.ContractRevisionID())
			if err != nil {
				return Receipt{}, err
			}
			if pending {
				return Receipt{}, fmt.Errorf("confirm or correct the proposed task revision before continuing")
			}
		}
		receipt, err := h.handleContinuation(ctx, result.RunID, eventIdentity{
			conversationID: prepared.request.ConversationID, requestID: prepared.request.RequestID,
			requestHash: requestHash, turnID: prepared.request.TurnID,
		}, result, request.VerificationOnly)
		receipt.RequestID, receipt.ConversationID = prepared.request.RequestID, prepared.request.ConversationID
		if receipt.TurnID == "" {
			receipt.TurnID = prepared.request.TurnID
			// A publication error can leave a committed Run on disk. Successful
			// commits return their identity directly, including crash recovery.
			if err != nil {
				if match, found, findErr := h.dependencies.Store.FindRunRequest(
					ctx, h.dependencies.WorkGovernor, prepared.request.ConversationID, prepared.request.RequestID,
				); findErr == nil && found && match.Continuation && match.Hash == requestHash {
					receipt.TurnID = match.TurnID
				}
			}
		}
		return receipt, err
	case interaction.Chat:
		return Receipt{Disposition: interaction.Chat, Message: result.Message, ConversationID: prepared.request.ConversationID, RequestID: prepared.request.RequestID, TurnID: prepared.request.TurnID}, nil
	case interaction.Explore:
		return Receipt{Disposition: interaction.Explore, Message: result.Message, ConversationID: prepared.request.ConversationID, RequestID: prepared.request.RequestID, TurnID: prepared.request.TurnID}, nil
	case interaction.Clarify:
		return Receipt{
			Disposition: interaction.Clarify, Message: result.Message, ConversationID: prepared.request.ConversationID, RequestID: prepared.request.RequestID, TurnID: prepared.request.TurnID,
			UnderstandingID: result.UnderstandingID, Understanding: result.Contract.Clone(),
			RunID: result.RunID, ContractRevisionID: result.BaseContractID,
			Inputs: append([]work.InputArtifact(nil), prepared.inputs...),
		}, nil
	case interaction.Run:
		return h.startRun(ctx, request, prepared, requestHash, result)
	default:
		return Receipt{}, fmt.Errorf("disposition %q is not part of the first persistent-work slice", result.Disposition)
	}
}

func (h *TurnHost) startRun(ctx context.Context, request TurnRequest, prepared preparedInteraction, requestHash string, result interaction.Result) (Receipt, error) {
	preparedRun, runLease, err := h.prepareRun(ctx, request, prepared.request, requestHash, result, prepared.inputs, prepared.scope)
	if err != nil {
		return Receipt{}, err
	}
	receipt, err := h.executeWithAcquiredActivity(ctx, preparedRun.run.ConversationID(), preparedRun.run.ID(), runLease, func(runCtx context.Context) (Receipt, error) {
		return h.executeAttempt(runCtx, preparedRun.contract, preparedRun.run, preparedRun.attempt, preparedRun.grant, preparedRun.candidate, preparedRun.identity, result.Lesson)
	})
	receipt.RequestID, receipt.TurnID, receipt.ConversationID = prepared.request.RequestID, prepared.request.TurnID, prepared.request.ConversationID
	receipt.UnderstandingID, receipt.Understanding = result.UnderstandingID, result.Contract.Clone()
	return receipt, err
}

func (h *TurnHost) validateInteractionTarget(request interaction.Request, result interaction.Result) error {
	if result.RunID == "" {
		return nil
	}
	run, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, result.RunID)
	if err != nil {
		return err
	}
	if run.ConversationID() != request.ConversationID {
		return fmt.Errorf("Run belongs to another conversation")
	}
	source, err := os.Stat(run.SourceWorkspace())
	if err != nil {
		return err
	}
	current, err := os.Stat(request.Workspace)
	if err != nil || !os.SameFile(source, current) {
		return fmt.Errorf("continuation must use the existing Run workspace")
	}
	if result.Contract != nil && run.Status() != work.RunBlocked && run.Status() != work.RunCompleted {
		return fmt.Errorf("task revision requires the current blocked or completed Run contract")
	}
	if result.Contract != nil && result.BaseContractID != run.ContractRevisionID() {
		return fmt.Errorf("%w: base_contract_id %q is not current; use %q for Run %q", interaction.ErrInteractionSemantics,
			result.BaseContractID, run.ContractRevisionID(), run.ID())
	}
	return nil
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
		prepared.inputs, err = work.RegisterInputs(request.Inputs, func(path string) error {
			return authority.ValidateScopeForInputSpecs(scope, []work.InputSpec{{Path: path}})
		})
		if err != nil {
			return preparedInteraction{}, fmt.Errorf("register interaction inputs: %w", err)
		}
		if err := authority.ValidateScopeForDisclosureInputs(scope, prepared.inputs); err != nil {
			return preparedInteraction{}, fmt.Errorf("authorize interaction input disclosure: %w", err)
		}
	}
	workspace := strings.TrimSpace(request.Workspace)
	if !interactionScopeRequested(scope) {
		prepared.request.Inputs = append([]work.InputArtifact(nil), prepared.inputs...)
		return prepared, nil
	}
	if workspace != "" {
		workspace, err = filepath.Abs(workspace)
		if err != nil {
			return preparedInteraction{}, fmt.Errorf("resolve interaction workspace: %w", err)
		}
		if slices.Contains(scope.Capabilities, authority.ReadLocal) {
			if err := authority.ValidateScopeForWorkspace(scope, workspace); err != nil {
				return preparedInteraction{}, fmt.Errorf("validate interaction workspace Authority: %w", err)
			}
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
	if scope.ToolPolicy != nil {
		return true
	}
	for _, capability := range scope.Capabilities {
		if capability == authority.ReadLocal || capability == authority.DiscloseToModel || capability == authority.SendToNetwork {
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
	if hasPendingClosure {
		switch pendingClosure.Status() {
		case work.AttemptFailed:
			transitionErr = h.dependencies.Store.SaveFailureAndBlock(ctx, run, attempt, pendingClosure, blocked)
		case work.AttemptInterrupted:
			transitionErr = h.dependencies.Store.SaveInterruptionAndBlock(ctx, run, attempt, pendingClosure, blocked)
		}
	} else {
		switch attempt.Status() {
		case work.AttemptRunning:
			var recoveredAttempt work.AttemptRecord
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
	receipt, projectErr := h.inspectRun(blocked)
	if projectErr != nil {
		return Receipt{}, false, fmt.Errorf("project recovery for Run %q: %w", runID, projectErr)
	}
	return receipt, true, nil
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
	var previousRun *work.RunRecord
	if interactionResult.RunID != "" {
		previous, contract, err := h.dependencies.Store.LoadRunWithContract(h.dependencies.WorkGovernor, interactionResult.RunID)
		if err != nil {
			return preparedRunExecution{}, nil, err
		}
		if previous.Status() != work.RunCompleted || contract.ID() != interactionResult.BaseContractID {
			return preparedRunExecution{}, nil, fmt.Errorf("followup requires the current completed work contract")
		}
		previousRun = &previous
		// Completed work is immutable. The new snapshot and backup describe the
		// project's current contents, not its pre-delivery baseline.
		for _, input := range contract.Inputs() {
			if !slices.ContainsFunc(inputs, func(current work.InputArtifact) bool { return current.Path == input.Path }) {
				input.ID = fmt.Sprintf("input-%04d", len(inputs)+1)
				inputs = append(inputs, input)
			}
		}
	}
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
		PreviousRun: previousRun,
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

func (h *TurnHost) handleContinuation(ctx context.Context, runID string, identity eventIdentity, proposal interaction.Result, verificationOnly bool) (Receipt, error) {
	return h.executeWithActivity(ctx, identity.conversationID, runID, func(runCtx context.Context) (Receipt, error) {
		return h.continueRun(runCtx, runID, identity, proposal, verificationOnly)
	})
}

func (h *TurnHost) continueRun(ctx context.Context, runID string, identity eventIdentity, proposal interaction.Result, verificationOnly bool) (Receipt, error) {
	blockedRun, contract, err := h.dependencies.Store.LoadRunWithContract(h.dependencies.WorkGovernor, runID)
	if err != nil {
		return Receipt{}, fmt.Errorf("restore Run: %w", err)
	}
	if blockedRun.ConversationID() != "" && identity.conversationID != blockedRun.ConversationID() {
		return Receipt{}, fmt.Errorf("Run %q belongs to another conversation", runID)
	}
	if blockedRun.Status() != work.RunBlocked && !(verificationOnly && blockedRun.Status() == work.RunCompleted) {
		return Receipt{}, fmt.Errorf("Run %q is %q, not blocked", runID, blockedRun.Status())
	}
	revising := proposal.Contract != nil
	if revising && proposal.BaseContractID != contract.ID() {
		return Receipt{}, fmt.Errorf("task revision targets a stale contract")
	}
	attemptIDs := blockedRun.AttemptIDs()
	previousAttempt, err := h.dependencies.Store.LoadAttempt(h.dependencies.WorkGovernor, runID, len(attemptIDs))
	if err != nil {
		return Receipt{}, fmt.Errorf("restore latest Attempt: %w", err)
	}
	if previousAttempt.Status() != work.AttemptFailed && previousAttempt.Status() != work.AttemptInterrupted && previousAttempt.Status() != work.AttemptSucceeded {
		return Receipt{}, fmt.Errorf("Run %q is not blocked by a continuable Attempt", runID)
	}
	if verificationOnly && (revising || previousAttempt.Status() != work.AttemptSucceeded) {
		return Receipt{}, fmt.Errorf("verification requires the existing sealed result, not implementation resumption")
	}
	if err := work.ValidateInputsCurrent(contract.Inputs()); err != nil {
		return Receipt{}, fmt.Errorf("validate current task inputs: %w", err)
	}
	grant, err := h.dependencies.Store.LoadAuthority(h.dependencies.AuthorityGovernor, h.dependencies.WorkGovernor, runID)
	if err != nil {
		return Receipt{}, fmt.Errorf("restore Authority: %w", err)
	}
	var repairLimits []string
	if !revising && blockedRun.AcceptanceID() != "" {
		assessment, loadErr := h.dependencies.Store.LoadAcceptance(h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, runID, blockedRun.AcceptanceID())
		if loadErr != nil {
			return Receipt{}, fmt.Errorf("restore current assessment: %w", loadErr)
		}
		if assessment.BlocksCompletion() {
			repairLimits = assessment.UnmetConditions()
		}
	}
	if !revising && previousAttempt.Status() == work.AttemptSucceeded && (verificationOnly || len(repairLimits) == 0) {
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
		inspect := verificationOnly || !h.dependencies.InspectionOnDemand || blockedRun.AcceptanceID() != ""
		receipt, err := h.verifyAttempt(ctx, contract, resumedRun, previousAttempt, grant, candidate, evidence, inspect)
		receipt.TurnID = resumedRun.ActionTurnID()
		return receipt, err
	}
	history, err := h.dependencies.Store.LoadAttempts(h.dependencies.WorkGovernor, runID, 1, len(attemptIDs))
	if err != nil {
		return Receipt{}, fmt.Errorf("restore implementation history: %w", err)
	}
	var repairDiagnosis *outcome.RepairDiagnosis
	if !revising {
		repairDiagnosis, err = h.restoreRepairReview(ctx, contract, blockedRun, previousAttempt, history)
	}
	if err != nil {
		return Receipt{}, err
	}
	resumeAt := h.now()
	resumeExecution := !revising && previousAttempt.Status() == work.AttemptInterrupted
	if pendingAttempt, found, pendingErr := h.dependencies.Store.PendingResumptionAttempt(h.dependencies.WorkGovernor, blockedRun); pendingErr != nil {
		return Receipt{}, fmt.Errorf("inspect interrupted Run resumption: %w", pendingErr)
	} else if found {
		if pendingAttempt.RequestID() != identity.requestID || pendingAttempt.RequestHash() != identity.requestHash {
			return Receipt{}, fmt.Errorf("Run resumption is already committed to a different request")
		}
		if pendingAttempt.ID() != previousAttempt.ID() {
			resumeAt = pendingAttempt.StartedAt()
		}
		identity.turnID = pendingAttempt.TurnID()
		resumeExecution = resumeExecution && pendingAttempt.ID() == previousAttempt.ID()
	}
	var resumedRun work.RunRecord
	var nextAttempt work.AttemptRecord
	var revisions []work.TaskContractRevision
	if revising {
		previousContract := contract
		contract, resumedRun, nextAttempt, err = h.dependencies.WorkGovernor.ReviseRunForRequest(blockedRun, contract, *proposal.Contract, identity.requestID, identity.requestHash, identity.turnID, resumeAt)
		revisions = []work.TaskContractRevision{previousContract, contract}
	} else if resumeExecution {
		resumedRun, nextAttempt, err = h.dependencies.WorkGovernor.ResumeExecutionForRequest(blockedRun, previousAttempt, identity.requestID, identity.requestHash, identity.turnID, resumeAt)
	} else {
		resumedRun, nextAttempt, err = h.dependencies.WorkGovernor.ResumeRunForRequest(blockedRun, identity.requestID, identity.requestHash, identity.turnID, resumeAt)
	}
	if err != nil {
		return Receipt{}, fmt.Errorf("resume Run: %w", err)
	}
	candidate, err := work.NewCandidateFactory().Continue(resumedRun, previousAttempt, nextAttempt)
	if err != nil {
		return Receipt{}, fmt.Errorf("continue candidate: %w", err)
	}
	if resumeExecution {
		err = h.dependencies.Store.SaveExecutionResumption(ctx, blockedRun, resumedRun, previousAttempt, nextAttempt)
	} else {
		err = h.dependencies.Store.SaveResumption(ctx, blockedRun, resumedRun, nextAttempt, revisions...)
	}
	if err != nil {
		return Receipt{}, fmt.Errorf("persist Run resumption: %w", err)
	}
	var guidance []string
	if len(repairLimits) != 0 {
		guidance = append(guidance, "The previous candidate failed independent acceptance. Inspect the candidate and correct these observed limits without changing the task or permissions:\n"+strings.Join(repairLimits, "\n"))
	}
	if repairDiagnosis != nil {
		guidance = append(guidance, "Independent repair diagnosis (not new authority): "+string(repairDiagnosis.Scope)+"\n"+repairDiagnosis.Explanation+"\n"+repairDiagnosis.NextStep)
		guidance = append(guidance, "The user requested continuation. Use the diagnosis as advice, not a prescribed implementation or proof that the blocker is resolved. Check current facts and decide whether to inspect, change the approach, repair, or report a remaining prerequisite. The confirmed goal and permissions remain unchanged.")
	}
	receipt, err := h.executeAttempt(ctx, contract, resumedRun, nextAttempt, grant, candidate, identity, proposal.Lesson, guidance...)
	receipt.TurnID = resumedRun.ActionTurnID()
	return receipt, err
}

func (h *TurnHost) executeAttempt(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, grant authority.Grant, candidate work.Candidate, identity eventIdentity, lesson string, observations ...string) (Receipt, error) {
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
		ProjectWorkspace: sourceWorkspace, ApplicationMode: "review",
		Contract: contract, Authority: executionGrant, Approver: h.approvals.bind(identity),
		Sink:         h.events.executionSink(identity),
		Observations: observations,
		ContextPath:  filepath.Join(run.CandidateWorkspaceRoot(), ".execution-context", "session.jsonl"),
	}
	automatic, err := h.automaticApplicationSelected(run, contract, grant)
	if err != nil {
		return Receipt{}, fmt.Errorf("restore current delivery preference: %w", err)
	}
	if automatic {
		executionRequest.ApplicationMode = "automatic_after_acceptance"
	}
	if h.dependencies.ApplyManager != nil {
		executionRequest.Observations = append(executionRequest.Observations,
			"AIP backs up overwritten and deleted project files when applying a result. You are preparing changes in a separate working copy.")
	}
	review := &repairReview{host: h, contract: contract, run: run, attempt: attempt}
	executionRequest.Review = review.observe
	inputOwner, acceptsInput := h.dependencies.Decider.(workInputOwner)
	if acceptsInput {
		executionRequest.Preferences, executionRequest.RepairAnalogy = inputOwner.WorkMemory(sourceWorkspace, grant, lesson)
		executionRequest.DeliveryPreference = inputOwner.DeliveryPreferenceTool(run.ConversationID(), run.ID(), contract.ID())
		executionRequest.AdditionalInputs = func() ([]work.InputArtifact, error) {
			return inputOwner.WorkInputArtifacts(run.ConversationID(), run.ID())
		}
		executionRequest.ReceiveInput = func(inputCtx context.Context, history []provider.Message) ([]provider.Message, error) {
			return inputOwner.ReceiveInput(inputCtx, run.ConversationID(), run.ID(), history)
		}
		h.setInputIntake(run.ID(), true)
	}
	var executionResult execution.Result
	if conversation, ok := h.dependencies.Decider.(interface {
		WithSession(string, func(*agent.Session, func([]provider.Message) error) error) error
	}); ok {
		err = conversation.WithSession(run.ConversationID(), func(session *agent.Session, save func([]provider.Message) error) error {
			executionRequest.Session, executionRequest.SaveMessages = session, save
			var executeErr error
			executionResult, executeErr = h.dependencies.Engine.Execute(ctx, executionRequest)
			return executeErr
		})
	} else {
		executionResult, err = h.dependencies.Engine.Execute(ctx, executionRequest)
	}
	// Serialize closing intake with QueueInput. An accepted late message must
	// block verification of the old answer, not vanish behind completion.
	h.setInputIntake(run.ID(), false)
	pendingInput := false
	if acceptsInput {
		var inputErr error
		pendingInput, inputErr = inputOwner.HasPendingInput(run.ConversationID(), run.ID())
		err = errors.Join(err, inputErr)
	}
	if err != nil {
		executionResult.Facts = append(executionResult.Facts, execution.NewRuntimeErrorFact(err))
		if executionResult.CandidateRoot == "" {
			executionResult.CandidateRoot = candidate.WorkspacePath()
		}
	}
	if err := execution.ValidateResult(executionRequest, executionResult); err != nil {
		executionResult = execution.Result{
			Facts:         []execution.Fact{execution.NewExecutionErrorFact(fmt.Errorf("validate execution facts: %w", err))},
			CandidateRoot: candidate.WorkspacePath(),
		}
	}
	if ctx.Err() != nil {
		reason := "execution was stopped"
		return h.finishStoppedAttempt(context.WithoutCancel(ctx), contract, run, attempt, executionResult.Facts, reason, reason, true)
	}
	if pendingInput {
		reason := "New input is saved for continuation; the previous response has not been accepted."
		return h.finishStoppedAttempt(ctx, contract, run, attempt, executionResult.Facts, reason, reason, true)
	}
	if review.stopped != nil {
		reason := work.BlockedRepairReview
		return h.finishStoppedAttempt(ctx, contract, run, attempt, executionResult.Facts, reason, reason, true)
	}
	if executionResult.CandidateRoot != candidate.WorkspacePath() {
		executionResult = execution.Result{
			Facts:         []execution.Fact{execution.NewExecutionErrorFact(fmt.Errorf("Execution Engine did not return the current candidate"))},
			CandidateRoot: candidate.WorkspacePath(),
		}
	}
	if failure := executionFailure(executionResult.Facts); failure != nil {
		reason := "execution did not finish"
		if failure.BeforeWork {
			reason = "execution could not start"
		}
		return h.finishStoppedAttempt(ctx, contract, run, attempt, executionResult.Facts, failure.Message, reason,
			failure.BeforeWork || failure.Origin == execution.FailureOriginRuntime)
	}
	finishedAttempt, err := h.dependencies.WorkGovernor.SucceedAttempt(run, attempt, candidate, h.now())
	if err != nil {
		return Receipt{}, fmt.Errorf("seal Attempt candidate: %w", err)
	}
	if err := h.dependencies.Store.SaveAttempt(ctx, run, attempt, finishedAttempt); err != nil {
		return Receipt{}, fmt.Errorf("persist Attempt result: %w", err)
	}

	evidence := append([]outcome.EvidenceRecord(nil), review.evidence...)
	records, err := h.recordExecutionEvidence(ctx, contract, run, finishedAttempt, executionResult.Facts...)
	if err != nil {
		return Receipt{}, err
	}
	evidence = append(evidence, records...)
	return h.verifyAttempt(ctx, contract, run, finishedAttempt, grant, candidate, evidence, !h.dependencies.InspectionOnDemand)
}

func (h *TurnHost) verifyAttempt(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, finishedAttempt work.AttemptRecord, grant authority.Grant, candidate work.Candidate, evidence []outcome.EvidenceRecord, inspect bool) (Receipt, error) {
	request := outcome.VerifyRequest{Run: run, Attempt: finishedAttempt, Candidate: candidate, Contract: contract, Authority: grant}
	var delivery outcome.DeliveryRecord
	if ids := run.DeliveryRecordIDs(); len(ids) != 0 {
		prior, loadErr := h.dependencies.Store.LoadDelivery(h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run.ID(), ids[len(ids)-1])
		if loadErr != nil {
			return Receipt{}, fmt.Errorf("restore prior delivery: %w", loadErr)
		}
		delivery = prior
		if delivery.CandidateID() == candidate.ID() {
			request.Delivery = &delivery
		}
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
	for _, record := range evidence {
		if fact, ok := record.ExecutionFact(); ok && (fact.ToolResult != nil || fact.ProcessBoundary != nil) {
			request.ExecutionEvidence = append(request.ExecutionEvidence, record)
		}
	}
	if err := request.Validate(); err != nil {
		return Receipt{}, fmt.Errorf("validate verification work: %w", err)
	}
	var findings []outcome.Finding
	var verifyErr error
	verificationStage := "user-requirements"
	verifyErr = h.inspectionUserRequests(&request)
	var taskSources []outcome.VerifyRequest
	if request.UserRequests != nil {
		// Snapshot source inputs before the verifier can inspect or mutate them.
		source := request
		source.UserRequests = append([]string(nil), request.UserRequests...)
		source.TaskRequests = append([]string(nil), request.TaskRequests...)
		taskSources = append(taskSources, source)
	}
	if verifyErr == nil && inspect {
		verificationStage = "independent-inspection"
		findings, verifyErr = h.dependencies.Harness.Verify(ctx, request)
	}
	reportedFailure := slices.ContainsFunc(findings, func(f outcome.Finding) bool { return f.Status == outcome.FindingFail })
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
	verificationBlocks := verifyErr != nil
	if verifyErr != nil && verificationStage == "independent-inspection" && !reportedFailure &&
		!errors.Is(verifyErr, context.Canceled) && !errors.Is(verifyErr, context.DeadlineExceeded) {
		automatic, err := h.automaticApplicationSelected(run, contract, grant)
		if err != nil {
			return Receipt{}, err
		}
		verificationBlocks = !automatic
	}
	if verifyErr != nil {
		// An interrupted verifier supplies no trusted result batch. Do not
		// publish arbitrary error text. Evidence retains typed failure facts;
		// neither provider payloads nor source contents become diagnostics. The
		// implementation Attempt remains succeeded. Automatic delivery may still
		// publish it as unverified; paused/review-first work stays resumable.
		diagnostic := map[string]any{"stage": verificationStage, "error_type": fmt.Sprintf("%T", verifyErr)}
		var apiError *provider.APIError
		if errors.As(verifyErr, &apiError) {
			diagnostic["http_status"] = apiError.Status
		}
		if errors.Is(verifyErr, outcome.ErrInspectionResult) {
			diagnostic["missing_structured_result"] = true
		}
		if errors.Is(verifyErr, context.Canceled) || errors.Is(verifyErr, context.DeadlineExceeded) {
			diagnostic["interrupted"] = true
		}
		detail, err := json.Marshal(diagnostic)
		if err != nil {
			return Receipt{}, err
		}
		findings = []outcome.Finding{{ID: "verification-unavailable", Condition: "independent verification is available",
			Status: outcome.FindingUnavailable, Required: false, Detail: string(detail)}}
	}
	records, err := h.recordEvidence(ctx, contract, run, finishedAttempt, len(findings), func(id string, index int) (outcome.EvidenceRecord, error) {
		return h.dependencies.OutcomeGovernor.RecordHarnessFinding(id, contract, run, finishedAttempt, findings[index])
	})
	if err != nil {
		return Receipt{}, err
	}
	evidence = append(evidence, records...)
	acceptanceID, err := h.nextID("acceptance")
	if err != nil {
		return Receipt{}, err
	}
	acceptance, err := h.dependencies.OutcomeGovernor.Evaluate(acceptanceID, contract, run, finishedAttempt, evidence, taskSources...)
	if err != nil {
		return Receipt{}, fmt.Errorf("evaluate Acceptance: %w", err)
	}

	var finalRun work.RunRecord
	if verificationBlocks {
		finalRun, err = h.dependencies.WorkGovernor.BlockRun(run, "independent verification is unavailable", h.now())
	} else if acceptance.BlocksCompletion() {
		finalRun, err = h.dependencies.WorkGovernor.BlockRun(run, "required verification did not pass", h.now())
	} else {
		finalRun, err = h.dependencies.WorkGovernor.CompleteRun(run, acceptance.ID(), h.now())
	}
	if err != nil {
		return Receipt{}, fmt.Errorf("transition Run: %w", err)
	}
	limits := acceptance.UnmetConditions()
	if acceptance.Strength() != outcome.Verified && len(limits) == 0 {
		limits = []string{"required verification evidence is not available"}
	}
	if delivery.CandidateID() != candidate.ID() {
		var deliveryID string
		deliveryID, err = h.nextID("delivery")
		if err == nil {
			delivery, err = h.dependencies.OutcomeGovernor.OfferCandidate(deliveryID, finalRun, finishedAttempt, candidate, acceptance, limits)
		}
	}
	if err != nil {
		return Receipt{}, fmt.Errorf("offer candidate: %w", err)
	}
	finalRun, err = h.dependencies.WorkGovernor.AttachOutcome(finalRun, acceptance.ID(), delivery.ID())
	if err != nil {
		return Receipt{}, fmt.Errorf("link Delivery candidate: %w", err)
	}
	if err := h.dependencies.Store.PublishRunOutcome(ctx, contract, run, finalRun, finishedAttempt, acceptance, evidence, delivery); err != nil {
		return Receipt{}, fmt.Errorf("publish Run outcome: %w", err)
	}
	return h.inspectRun(finalRun)
}

func (h *TurnHost) blockVerificationIntegrityFailure(ctx context.Context, run work.RunRecord) error {
	blocked, err := h.dependencies.WorkGovernor.BlockRun(run, "verification changed the sealed candidate", h.now())
	if err != nil {
		return err
	}
	return h.dependencies.Store.SaveRun(context.WithoutCancel(ctx), run, blocked)
}

func (h *TurnHost) finishStoppedAttempt(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, facts []execution.Fact, detail, reason string, interrupted bool) (Receipt, error) {
	finishedAt := h.now()
	closeAttempt := h.dependencies.WorkGovernor.FailAttempt
	persist := h.dependencies.Store.SaveFailureAndBlock
	if interrupted {
		closeAttempt = h.dependencies.WorkGovernor.InterruptAttempt
		persist = h.dependencies.Store.SaveInterruptionAndBlock
	}
	closedAttempt, err := closeAttempt(run, attempt, detail, finishedAt)
	if err != nil {
		return Receipt{}, fmt.Errorf("close stopped Attempt: %w", err)
	}
	blockedRun, err := h.dependencies.WorkGovernor.BlockRun(run, reason, finishedAt)
	if err != nil {
		return Receipt{}, fmt.Errorf("block Run: %w", err)
	}
	if err := persist(ctx, run, attempt, closedAttempt, blockedRun); err != nil {
		return Receipt{}, fmt.Errorf("persist stopped execution: %w", err)
	}
	if _, err := h.recordExecutionEvidence(ctx, contract, blockedRun, closedAttempt, facts...); err != nil {
		return Receipt{}, err
	}
	return h.inspectRun(blockedRun)
}

func executionFailure(facts []execution.Fact) *execution.ExecutionFailure {
	for _, fact := range facts {
		if fact.Kind == execution.FactExecutionError && fact.ExecutionFailure != nil {
			return fact.ExecutionFailure
		}
	}
	return nil
}

func (h *TurnHost) recordExecutionEvidence(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, facts ...execution.Fact) ([]outcome.EvidenceRecord, error) {
	return h.recordEvidence(ctx, contract, run, attempt, len(facts), func(id string, index int) (outcome.EvidenceRecord, error) {
		return h.dependencies.OutcomeGovernor.RecordExecutionFact(id, contract, run, attempt, facts[index])
	})
}

// Execution and inspection keep their typed records, but share ID allocation
// and one Store batch. A producer error still preserves the preceding facts.
func (h *TurnHost) recordEvidence(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, count int, create func(string, int) (outcome.EvidenceRecord, error)) ([]outcome.EvidenceRecord, error) {
	records := make([]outcome.EvidenceRecord, 0, count)
	var err error
	for index := range count {
		if err = ctx.Err(); err != nil {
			break
		}
		var id string
		id, err = h.nextID("evidence")
		if err != nil {
			break
		}
		if err = ctx.Err(); err != nil {
			break
		}
		var record outcome.EvidenceRecord
		record, err = create(id, index)
		if err != nil {
			break
		}
		records = append(records, record)
	}
	if len(records) == 0 {
		return records, errors.Join(err, ctx.Err())
	}
	productionErr := errors.Join(err, ctx.Err())
	// Cancellation stops production, but completed facts have a bounded journal
	// flush. Normal saves retain their original unlimited duration.
	finalize, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-finalize.Done():
		}
	})
	defer stop()
	saveErr := h.dependencies.Store.SaveEvidence(finalize, contract, run, attempt, records...)
	return records, errors.Join(productionErr, ctx.Err(), saveErr)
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
