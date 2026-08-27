package control

import (
	"context"
	"strings"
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
	Input         string
	RawInput      string
	Display       string
	WorkspaceRoot string
	SessionPath   string
	Interactive   bool
	Ask           func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error)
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
	// ParentTaskAgent is the one continuous execution loop for a programming
	// task. It shares the parent Reasonix session with L1, while the Host swaps
	// in an isolated AIP workspace, tool registry, and authority gate for each
	// bounded Builder attempt.
	ParentTaskAgent ParentTaskAgentPort
}

// ParentTaskAgentRequest is the host-assembled view for one bounded L1 or
// execution span. The model receives the same task session throughout, but
// only this isolated registry and policy apply while it acts.
type ParentTaskAgentRequest struct {
	Prompt        string
	RawUserInput  string
	WorkspaceRoot string
	Registry      *tool.Registry
	Policy        AIPPolicySpec
}

// ParentTaskAgentResult contains only the execution result that may enter the
// AIP runtime. Private reasoning is never projected to Checker or the user.
type ParentTaskAgentResult struct {
	SessionID  string
	Response   string
	Transcript string
	Cost       contract.Money
}

// ParentTaskAgentPort keeps the parent Reasonix task session in control of
// execution without exposing the Controller itself to AIP packages.
type ParentTaskAgentPort interface {
	SessionID() string
	Understand(context.Context, ParentTaskAgentRequest) (ParentTaskAgentResult, error)
	Execute(context.Context, ParentTaskAgentRequest) (ParentTaskAgentResult, error)
	Deliver(context.Context, ParentTaskAgentRequest) (ParentTaskAgentResult, error)
}

// AIPCoordinator is the Controller-facing port for the native programming
// pipeline. The implementation is injected by boot, keeping control independent
// from the concrete AIP runtime and agent factory.
type AIPCoordinator interface {
	ShouldHandle(input string) bool
	Run(ctx context.Context, req AIPRunRequest) error
	Status() contract.AIPRunStatus
}

// AIPWorkbenchProvider is deliberately optional so existing coordinator
// implementations and test doubles keep their small controller-facing port.
// Native AIP implements it to expose a redacted, read-only desktop projection.
type AIPWorkbenchProvider interface {
	Workbench() contract.AIPWorkbenchView
}

func (c *Controller) shouldRouteAIP(raw string) bool {
	return c != nil && c.aipRole == AIPRoleUser && c.aipCoordinator != nil && c.aipCoordinator.ShouldHandle(raw)
}

func (c *Controller) runAIPOr(ctx context.Context, input, raw, display string, interactive bool, fallback func() error) error {
	if !c.shouldRouteAIP(raw) {
		return fallback()
	}
	return c.runNativeAIPTurn(ctx, input, raw, display, interactive)
}

// runNativeAIPTurn keeps programming work inside Reasonix's ordinary turn
// lifecycle. GraphRunner remains the only AIP authority for workflow state,
// attempts, and readiness; the parent Controller owns the user conversation,
// hooks, checkpoints, Ask channel, and TurnDone lifecycle.
func (c *Controller) runNativeAIPTurn(ctx context.Context, input, raw, display string, interactive bool) (err error) {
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
	if c.executor != nil {
		c.executor.Session().Add(provider.Message{
			Role:      provider.RoleUser,
			Content:   raw,
			Images:    images,
			CreatedAt: time.Now().UnixMilli(),
		})
	}

	req := AIPRunRequest{
		Input: input, RawInput: raw, Display: display, WorkspaceRoot: c.workspaceRoot,
		SessionPath: c.SessionPath(), Interactive: interactive, Ask: c.Ask,
		ParentTaskAgent: parentTaskAgentPort{controller: c},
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
	return c.aipCoordinator.Run(ctx, req)
}

// AIPStatus exposes a read-only snapshot for TUI, desktop, ACP, and diagnostics.
// A zero status means no native AIP run has been associated with the session.
func (c *Controller) AIPStatus() contract.AIPRunStatus {
	if c == nil || c.aipCoordinator == nil {
		return contract.AIPRunStatus{}
	}
	return c.aipCoordinator.Status()
}

// AIPWorkbench exposes the active run's safe presentation projection. A zero
// view means this controller has no native AIP run; it does not imply a failed
// programming task.
func (c *Controller) AIPWorkbench() contract.AIPWorkbenchView {
	if c == nil || c.aipCoordinator == nil {
		return contract.AIPWorkbenchView{}
	}
	if provider, ok := c.aipCoordinator.(AIPWorkbenchProvider); ok {
		return provider.Workbench()
	}
	return contract.AIPWorkbenchView{}
}
