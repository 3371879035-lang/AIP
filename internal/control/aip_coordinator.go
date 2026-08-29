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
	RunTaskSpan(context.Context, TaskSpan, TaskSpanRequest) (TaskSpanResult, error)
}

// AIPTurnRequest is the only user-facing turn envelope accepted by the AIP
// host. AIP owns the decision between chat, exploration, and execution. The
// runtime callbacks are deliberately narrow so the host cannot reach an
// unrestricted Controller or manufacture a second session authority.
type AIPTurnRequest struct {
	Run             AIPRunRequest
	RunConversation func(context.Context) error
	RunExecution    func(context.Context, func(context.Context, AIPRunRequest) error) error
}

// AIPTurnHost is the Controller-facing product boundary. Every top-level user
// turn enters this host once; internal roles have a non-user AIPRole and bypass
// it to prevent recursive orchestration.
type AIPTurnHost interface {
	HandleTurn(ctx context.Context, req AIPTurnRequest) error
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

// runAIPHostedTurn makes AIP the sole top-level turn owner. The host chooses a
// mode explicitly; chat is a normal conversation activity, never a fallback
// caused by a classifier miss.
func (c *Controller) runAIPHostedTurn(ctx context.Context, input, raw, display string, interactive bool, conversation func() error) error {
	if !c.canEnterAIPHost() {
		return conversation()
	}
	req := c.newAIPRunRequest(input, raw, display, interactive)
	return c.aipHost.HandleTurn(ctx, AIPTurnRequest{
		Run:             req,
		RunConversation: func(context.Context) error { return conversation() },
		RunExecution: func(taskCtx context.Context, execute func(context.Context, AIPRunRequest) error) error {
			return c.runNativeAIPExecution(taskCtx, req, execute)
		},
	})
}

func (c *Controller) newAIPRunRequest(input, raw, display string, interactive bool) AIPRunRequest {
	return AIPRunRequest{
		Input: input, RawInput: raw, Display: display, WorkspaceRoot: c.workspaceRoot,
		SessionPath: c.SessionPath(), Interactive: interactive, Ask: c.Ask,
		Runtime: controllerRuntimePort{controller: c},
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
	if c.executor != nil {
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
		return provider.Workbench()
	}
	return contract.AIPWorkbenchView{}
}
