package control

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"reasonix/internal/agent"
	"reasonix/internal/aip/contract"
	"reasonix/internal/event"
	"reasonix/internal/jobs"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

// AIPRole identifies an internal AIP agent invocation. Internal roles bypass
// the native AIP router so aligner, builder, and checker sessions cannot start
// another programming loop recursively.
type AIPRole string

const (
	AIPRoleUser        AIPRole = ""
	AIPRoleAligner     AIPRole = "aligner"
	AIPRolePlanner     AIPRole = "planner"
	AIPRoleBuilder     AIPRole = "builder"
	AIPRoleChecker     AIPRole = "checker"
	AIPRoleVerifier    AIPRole = "verifier"
	AIPRoleCritic      AIPRole = "critic"
	AIPRoleSpecChecker AIPRole = "spec_checker"
	AIPRoleReflector   AIPRole = "reflector"
)

// AIPRunRequest contains only session facts and frontend capabilities needed by
// the native programming coordinator. It deliberately does not expose the
// Controller or its unrestricted tool registry.
type AIPRunRequest struct {
	Input            string
	RawInput         string
	Display          string
	Mode             AIPInteractionMode
	WorkspaceRoot    string
	SessionPath      string
	ResumeRunID      string
	AuthorityProfile contract.AuthorityProfile
	Inputs           []contract.AuthorityInput
	Authority        contract.AuthorityEnvelope
	Interactive      bool
	UserRecorded     bool
	AdmissionBrief   *contract.IdeaBrief
	// BindRunID lets the AIP Host publish the durable Run identity back to the
	// foreground-turn crash marker. The marker remains transport recovery data;
	// it does not become authoritative for Run state.
	BindRunID           func(string) error
	RequestPlanApproval func(context.Context, string) (bool, error)
	ExitPlanMode        func()
	Ask                 func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error)
	// PublishL1Message is the only path by which a native AIP run can add a
	// public L1 understanding or delivery message to the user-facing Reasonix
	// conversation. Child transcripts and hidden verification assets never
	// cross this boundary.
	PublishL1Message func(context.Context, string)
	// RecordUserSemanticReply preserves a typed answer to an L1 semantic
	// checkpoint in the parent conversation. It is intentionally narrower than
	// a general transcript bridge: internal role prompts and private reasoning
	// must never be appended as user messages.
	RecordUserSemanticReply func(context.Context, string)
	// Runtime is the one continuous model runtime for a programming task. It
	// shares the parent AIP session across understanding, execution and delivery,
	// while every call receives an isolated workspace and authority policy.
	Runtime RuntimePort
}

// TaskSpan identifies the responsibility of one bounded call into the model
// runtime. It is not a second agent identity.
type TaskSpan string

const (
	TaskSpanUnderstand TaskSpan = "understand"
	TaskSpanExecute    TaskSpan = "execute"
	TaskSpanDeliver    TaskSpan = "deliver"
)

// TaskSpanRequest is the host-assembled view for one bounded model call. The
// same parent session continues across spans, but only this isolated registry
// and policy apply while it acts.
type TaskSpanRequest struct {
	Prompt        string
	RawUserInput  string
	WorkspaceRoot string
	Registry      *tool.Registry
	Policy        AIPPolicySpec
}

// TaskSpanResult contains only the execution result that may enter the
// AIP runtime. Private reasoning is never projected to Checker or the user.
type TaskSpanResult struct {
	SessionID  string
	Response   string
	Transcript string
	Cost       contract.Money
}

// RuntimePort keeps the parent AIP task session in control of execution without
// exposing the Controller itself to AIP packages.
type RuntimePort interface {
	SessionID() string
	RunConversation(context.Context, ConversationRequest) (ConversationResult, error)
	RunTaskSpan(context.Context, TaskSpan, TaskSpanRequest) (TaskSpanResult, error)
}

type AIPInteractionMode string

const (
	AIPModeNormal AIPInteractionMode = "normal"
	AIPModePlan   AIPInteractionMode = "plan"
	AIPModeGoal   AIPInteractionMode = "goal"
)

type ConversationRequest struct {
	Prompt        string
	RawUserInput  string
	Display       string
	WorkspaceRoot string
	Authority     contract.AuthorityEnvelope
	PlanMode      bool
}

type ConversationResult struct {
	Response  string
	Explored  bool
	Admission *contract.IdeaBrief
}

// TurnDisposition records what the AIP host actually did with a top-level
// turn. It is an outcome, not a keyword-based prediction made before the model
// has had a chance to answer, inspect, or request execution.
type TurnDisposition string

const (
	TurnDispositionChat    TurnDisposition = "chat"
	TurnDispositionExplore TurnDisposition = "explore"
	TurnDispositionExecute TurnDisposition = "execute"
)

// TurnReceipt is the one public ownership receipt for a top-level AIP turn.
// GraphRunner remains authoritative for task state; this receipt only links
// the product turn to that run and records whether an interrupted execution
// requires an explicit user continuation.
type TurnReceipt struct {
	TurnID         string          `json:"turn_id"`
	Disposition    TurnDisposition `json:"disposition"`
	RunID          string          `json:"run_id,omitempty"`
	TerminalState  contract.State  `json:"terminal_state,omitempty"`
	ResumeRequired bool            `json:"resume_required,omitempty"`
}

// AIPTurnClaim is the Controller-local ownership token for one top-level turn.
// It is not a second task state machine: it only prevents an old continuation
// or internal callback from dispatching AIP task spans after ownership ended.
type AIPTurnClaim struct {
	TurnID      string
	Disposition TurnDisposition
	RunID       string
	Active      bool
}

// AIPTurnRequest is the only user-facing turn envelope accepted by the AIP
// host. AIP owns the decision between chat, exploration, and execution. The
// runtime callbacks are deliberately narrow so the host cannot reach an
// unrestricted Controller or manufacture a second session authority.
type AIPTurnRequest struct {
	TurnID          string
	Run             AIPRunRequest
	RunConversation func(context.Context) error
	RunExecution    func(context.Context, AIPRunRequest, func(context.Context, AIPRunRequest) error) error
}

// AIPTurnHost is the Controller-facing product boundary. Every top-level user
// turn enters this host once; internal roles have a non-user AIPRole and bypass
// it to prevent recursive orchestration.
type AIPTurnHost interface {
	HandleTurn(ctx context.Context, req AIPTurnRequest) (TurnReceipt, error)
	Status() contract.AIPRunStatus
}

// AIPWorkbenchProvider is deliberately optional so existing coordinator
// implementations and test doubles keep their small controller-facing port.
// Native AIP implements it to expose a redacted, read-only desktop projection.
type AIPWorkbenchProvider interface {
	Workbench() contract.AIPWorkbenchView
}

func (c *Controller) canEnterAIPHost() bool {
	return c != nil && c.aipRole == AIPRoleUser && c.aipHost != nil
}

var aipTurnSequence atomic.Uint64

const aipRuntimeVersion = "aip-turn-host/v2"

func nextAIPTurnID() string {
	return fmt.Sprintf("aip-turn-%d-%d", time.Now().UTC().UnixMilli(), aipTurnSequence.Add(1))
}

func (c *Controller) beginAIPTurnClaim() (AIPTurnClaim, error) {
	if c == nil {
		return AIPTurnClaim{}, errors.New("AIP turn owner is unavailable")
	}
	if path := c.SessionPath(); strings.TrimSpace(path) != "" && filepath.IsAbs(path) {
		if err := agent.SetSessionAIPRuntimeVersion(path, aipRuntimeVersion); err != nil {
			return AIPTurnClaim{}, fmt.Errorf("record AIP turn ownership: %w", err)
		}
	}
	claim := AIPTurnClaim{TurnID: nextAIPTurnID(), Active: true}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.aipTurnClaim != nil && c.aipTurnClaim.Active {
		return AIPTurnClaim{}, errors.New("an AIP turn already owns this controller")
	}
	c.aipTurnClaim = &claim
	return claim, nil
}

func (c *Controller) sessionUsesCurrentAIPRuntime(path string) bool {
	if c == nil || !c.canEnterAIPHost() || strings.TrimSpace(path) == "" || !filepath.IsAbs(path) {
		return true
	}
	meta, ok, err := agent.LoadBranchMeta(path)
	return err == nil && ok && meta.AIPRuntimeVersion == aipRuntimeVersion
}

// resetLegacySessionExecutionState keeps historical visible conversation but
// refuses to revive the old product runtime's Goal, recovery gate, delivery
// checkpoint, or tool authority.
func (c *Controller) resetLegacySessionExecutionState() {
	if c == nil {
		return
	}
	c.goals.restore(goalMachineSnapshot{})
	if c.executor != nil {
		c.executor.RestoreDeliveryCheckpoint(c.goals.deliveryState())
	}
	c.loadRecoveryState("")
}

func (c *Controller) setAIPTurnDisposition(turnID string, disposition TurnDisposition) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.aipTurnClaim == nil || !c.aipTurnClaim.Active || c.aipTurnClaim.TurnID != turnID {
		return errors.New("AIP turn ownership is no longer active")
	}
	c.aipTurnClaim.Disposition = disposition
	return nil
}

// bindAIPRunID records the Host-created durable Run identity on the active
// Turn and its crash marker. This is recovery linkage only: GraphRunner and the
// AIP Run store remain authoritative for all Run semantics.
func (c *Controller) bindAIPRunID(runID string) error {
	runID = strings.TrimSpace(runID)
	if c == nil || runID == "" {
		return errors.New("AIP Host returned an empty Run identity")
	}
	c.mu.Lock()
	if c.aipTurnClaim == nil || !c.aipTurnClaim.Active || c.aipTurnClaim.Disposition != TurnDispositionExecute {
		c.mu.Unlock()
		return errors.New("AIP Run identity arrived without an active Execute Turn")
	}
	c.aipTurnClaim.RunID = runID
	turnID := c.aipTurnClaim.TurnID
	c.mu.Unlock()

	path := c.SessionPath()
	if strings.TrimSpace(path) == "" {
		return nil
	}
	meta, ok, err := agent.LoadBranchMeta(path)
	if err != nil {
		return fmt.Errorf("load AIP crash marker: %w", err)
	}
	if !ok || meta.InFlightTurn == nil {
		return errors.New("active AIP Execute Turn has no crash marker")
	}
	marker := meta.InFlightTurn
	if marker.Owner != "aip" || marker.TurnID != turnID || marker.Disposition != string(TurnDispositionExecute) {
		return errors.New("AIP crash marker belongs to a different Turn")
	}
	marker.RunID = runID
	if err := agent.SetSessionInFlightTurn(path, *marker); err != nil {
		return fmt.Errorf("persist AIP Run identity: %w", err)
	}
	return nil
}

func (c *Controller) activeAIPTurnClaim() AIPTurnClaim {
	if c == nil {
		return AIPTurnClaim{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.aipTurnClaim == nil {
		return AIPTurnClaim{}
	}
	return *c.aipTurnClaim
}

// LastAIPTurnReceipt returns the completed product-turn outcome for audit and
// UI projection. GraphRunner remains the authority for Execute task state.
func (c *Controller) LastAIPTurnReceipt() TurnReceipt {
	if c == nil {
		return TurnReceipt{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastAIPTurnReceipt
}

func (c *Controller) endAIPTurnClaim(turnID string, receipt TurnReceipt) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.aipTurnClaim == nil || c.aipTurnClaim.TurnID != turnID {
		return
	}
	c.aipTurnClaim.RunID = receipt.RunID
	c.aipTurnClaim.Disposition = receipt.Disposition
	c.aipTurnClaim.Active = false
	c.lastAIPTurnReceipt = receipt
	c.aipTurnClaim = nil
}

func (c *Controller) hasActiveAIPExecutionClaim() bool {
	claim := c.activeAIPTurnClaim()
	return claim.Active && claim.Disposition == TurnDispositionExecute
}

func (c *Controller) aipCrashResumeMarker() (agent.InFlightTurnMeta, bool) {
	if c == nil {
		return agent.InFlightTurnMeta{}, false
	}
	path := c.SessionPath()
	if strings.TrimSpace(path) == "" {
		return agent.InFlightTurnMeta{}, false
	}
	meta, ok, err := agent.LoadBranchMeta(path)
	if err != nil || !ok || meta.InFlightTurn == nil {
		return agent.InFlightTurnMeta{}, false
	}
	marker := meta.InFlightTurn
	if marker.Owner != "aip" || marker.Disposition != string(TurnDispositionExecute) || !marker.ResumeRequired {
		return agent.InFlightTurnMeta{}, false
	}
	return *marker, true
}

// aipResumableRunID consults the AIP Run authority first. The foreground-turn
// marker is only a crash-recovery fallback for a process that died before its
// in-memory Host status could be projected again.
func (c *Controller) aipResumableRunID() string {
	status := c.AIPStatus()
	if status.RunState == contract.RunStateBlocked && strings.TrimSpace(status.RunID) != "" {
		return strings.TrimSpace(status.RunID)
	}
	if marker, ok := c.aipCrashResumeMarker(); ok {
		return strings.TrimSpace(marker.RunID)
	}
	return ""
}

// AIPResumeRequired reports whether the current AIP Run is blocked and can be
// continued by a new top-level Turn. The Turn is new; the durable Run is not.
func (c *Controller) AIPResumeRequired() bool {
	return c.aipResumableRunID() != ""
}

// runAIPHostedTurn makes AIP the sole top-level turn owner. The host chooses a
// mode explicitly; chat is a normal conversation activity, never a fallback
// caused by a classifier miss.
func (c *Controller) runAIPHostedTurn(ctx context.Context, input, raw, display string, interactive bool, conversation func() error) error {
	return c.runAIPHostedTurnPrepared(ctx, input, raw, display, interactive, conversation, nil)
}

func (c *Controller) runAIPHostedTurnPrepared(ctx context.Context, input, raw, display string, interactive bool, conversation func() error, prepare func(*AIPRunRequest)) error {
	if !c.canEnterAIPHost() {
		return conversation()
	}
	req := c.newAIPRunRequest(input, raw, display, interactive)
	if prepare != nil {
		prepare(&req)
	}
	if pausedRunID := c.aipResumableRunID(); pausedRunID != "" {
		if strings.TrimSpace(req.ResumeRunID) == "" {
			return errors.New("AIP execution is paused; use the explicit continue action to resume the same Run")
		}
		if !strings.EqualFold(strings.TrimSpace(req.ResumeRunID), pausedRunID) {
			return errors.New("AIP resume request does not match the blocked Run")
		}
	}
	claim, err := c.beginAIPTurnClaim()
	if err != nil {
		return err
	}
	receipt := TurnReceipt{TurnID: claim.TurnID}
	defer func() { c.endAIPTurnClaim(claim.TurnID, receipt) }()
	if err := c.setAIPTurnDisposition(claim.TurnID, TurnDispositionChat); err != nil {
		return err
	}
	receipt, err = c.aipHost.HandleTurn(ctx, AIPTurnRequest{
		TurnID: claim.TurnID,
		Run:    req,
		RunConversation: func(context.Context) error {
			if err := c.setAIPTurnDisposition(claim.TurnID, TurnDispositionChat); err != nil {
				return err
			}
			return conversation()
		},
		RunExecution: func(taskCtx context.Context, run AIPRunRequest, execute func(context.Context, AIPRunRequest) error) error {
			if err := c.setAIPTurnDisposition(claim.TurnID, TurnDispositionExecute); err != nil {
				return err
			}
			return c.runNativeAIPExecution(taskCtx, run, execute)
		},
	})
	if receipt.TurnID == "" {
		receipt.TurnID = claim.TurnID
	}
	if receipt.TurnID != claim.TurnID {
		return errors.New("AIP host returned a receipt for a different turn")
	}
	return err
}

// ResumeAIP starts a new top-level Execute Turn for the same durable AIP Run.
// RunIntake restores the confirmed meaning, Authority, budget, graph,
// Attempt ledger, checkpoint and evidence from AIP-owned state; the public
// workbench projection is never used to reconstruct them.
func (c *Controller) ResumeAIP() bool {
	if !c.canEnterAIPHost() || !c.AIPResumeRequired() {
		return false
	}
	result := c.runGuarded(func(ctx context.Context) error {
		if !c.AIPResumeRequired() {
			return errors.New("the paused AIP turn is no longer available")
		}
		pausedRunID := c.aipResumableRunID()
		if pausedRunID == "" {
			return errors.New("the blocked AIP Run has no durable identity")
		}
		const resumePrompt = "Continue the blocked AIP Run from its durable checkpoint."
		return c.runAIPHostedTurnPrepared(ctx, resumePrompt, resumePrompt, "继续暂停的 AIP 任务", true, func() error {
			return errors.New("AIP resume cannot fall back to the legacy conversation loop")
		}, func(req *AIPRunRequest) {
			req.Mode = AIPModeGoal
			req.ResumeRunID = pausedRunID
		})
	})
	return result == turnStarted
}

func (c *Controller) newAIPRunRequest(input, raw, display string, interactive bool) AIPRunRequest {
	c.mu.Lock()
	mode := c.aipMode
	if mode != AIPModePlan && mode != AIPModeGoal {
		mode = AIPModeNormal
	}
	c.mu.Unlock()
	return AIPRunRequest{
		Input: input, RawInput: raw, Display: display, Mode: mode, WorkspaceRoot: c.workspaceRoot,
		SessionPath: c.SessionPath(), AuthorityProfile: authorityProfileForToolApproval(c.ToolApprovalMode()),
		Interactive: interactive, Ask: c.Ask, BindRunID: c.bindAIPRunID,
		Runtime: controllerRuntimePort{controller: c},
		RequestPlanApproval: func(ctx context.Context, _ string) (bool, error) {
			allow, _, err := c.requestApproval(ctx, planApprovalTool, "", nil)
			return allow, err
		},
		ExitPlanMode: func() { c.SetPlanMode(false) },
		PublishL1Message: func(_ context.Context, message string) {
			message = strings.TrimSpace(message)
			if message == "" {
				return
			}
			if c.executor != nil {
				c.executor.Session().Add(provider.Message{Role: provider.RoleAssistant, Content: message, CreatedAt: time.Now().UnixMilli()})
			}
			c.sink.Emit(event.Event{Kind: event.Text, Text: message, Source: "aip-l1"})
			c.sink.Emit(event.Event{Kind: event.Message, Text: message, Source: "aip-l1"})
		},
		RecordUserSemanticReply: func(_ context.Context, reply string) {
			reply = strings.TrimSpace(reply)
			if reply == "" || c.executor == nil {
				return
			}
			c.executor.Session().Add(provider.Message{
				Role: provider.RoleUser, Content: "AIP 理解纠正：" + reply, CreatedAt: time.Now().UnixMilli(),
			})
		},
	}
}

func authorityProfileForToolApproval(mode string) contract.AuthorityProfile {
	switch normalizeToolApprovalMode(mode) {
	case ToolApprovalYolo:
		return contract.AuthorityProfileFull
	case ToolApprovalAuto:
		return contract.AuthorityProfileAutomatic
	case ToolApprovalDontAsk:
		return contract.AuthorityProfileCustom
	default:
		return contract.AuthorityProfileProtected
	}
}

// runNativeAIPExecution keeps execution inside the ordinary session lifecycle.
// GraphRunner remains the only AIP authority for workflow state, attempts, and
// readiness; the Controller owns transport, hooks, and TurnDone delivery.
func (c *Controller) runNativeAIPExecution(ctx context.Context, req AIPRunRequest, execute func(context.Context, AIPRunRequest) error) (err error) {
	raw := req.RawInput
	display := req.Display
	c.maybeSessionStart(ctx)
	c.EnsureSessionPath()
	parentSession := c.parentSessionID()
	ctx = agent.WithParentSession(ctx, parentSession)
	ctx = jobs.WithSession(ctx, parentSession)
	images := c.inputImages(raw)
	ctx = agent.WithUserImages(ctx, images)
	ctx = agent.WithRawUserInput(ctx, raw)

	startMessages := c.messageCount()
	defer c.snapshotActivityIfChanged(startMessages)
	defer c.recordDisplayForNewUser(startMessages, display)
	c.beginCheckpoint(raw)
	if c.guardianSess != nil {
		c.guardianSess.ResetTurn()
	}
	if c.hooks.Enabled() {
		c.mu.Lock()
		c.turn++
		turn := c.turn
		c.mu.Unlock()
		if block, _ := c.hooks.PromptSubmit(ctx, raw, turn); block {
			return nil
		}
		defer func() { c.hooks.StopResult(context.Background(), lastAssistantText(c.History()), turn, err) }()
	}
	c.markInFlightTurn(startMessages, true)
	defer c.clearInFlightTurn()
	if c.executor != nil && !req.UserRecorded {
		c.executor.Session().Add(provider.Message{
			Role:      provider.RoleUser,
			Content:   raw,
			Images:    images,
			CreatedAt: time.Now().UnixMilli(),
		})
	}

	return execute(ctx, req)
}

// AIPStatus exposes a read-only snapshot for TUI, desktop, ACP, and diagnostics.
// A zero status means no native AIP run has been associated with the session.
func (c *Controller) AIPStatus() contract.AIPRunStatus {
	if c == nil || c.aipHost == nil {
		return contract.AIPRunStatus{}
	}
	return c.aipHost.Status()
}

// AIPWorkbench exposes the active run's safe presentation projection. A zero
// view means this controller has no native AIP run; it does not imply a failed
// programming task.
func (c *Controller) AIPWorkbench() contract.AIPWorkbenchView {
	if c == nil || c.aipHost == nil {
		return contract.AIPWorkbenchView{}
	}
	if provider, ok := c.aipHost.(AIPWorkbenchProvider); ok {
		view := provider.Workbench()
		if _, crashPaused := c.aipCrashResumeMarker(); crashPaused && view.Status.RunState != string(contract.RunStateBlocked) {
			view.Available = true
			view.Status.RunState = string(contract.RunStateBlocked)
			view.Status.State = "paused"
			view.Status.Stage = "interrupted"
			view.Status.StopReason = "explicit-resume-required"
			view.Status.NeedsInput = true
			view.Status.ResumeRequired = true
		}
		return view
	}
	return contract.AIPWorkbenchView{}
}
