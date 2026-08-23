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
	// PublishL1Report is the only path by which a native AIP run can add its
	// public L1 delivery back to the user-facing Reasonix conversation. It
	// accepts rendered, evidence-bound text only: child role transcripts and
	// hidden verification assets never cross this boundary.
	PublishL1Report func(context.Context, string)
}

// AIPCoordinator is the Controller-facing port for the native programming
// pipeline. The implementation is injected by boot, keeping control independent
// from the concrete AIP runtime and agent factory.
type AIPCoordinator interface {
	ShouldHandle(input string) bool
	Run(ctx context.Context, req AIPRunRequest) error
	Status() contract.AIPRunStatus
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
		PublishL1Report: func(_ context.Context, report string) {
			report = strings.TrimSpace(report)
			if report == "" {
				return
			}
			if c.executor != nil {
				c.executor.Session().Add(provider.Message{Role: provider.RoleAssistant, Content: report, CreatedAt: time.Now().UnixMilli()})
			}
			c.sink.Emit(event.Event{Kind: event.Text, Text: report, Source: "aip-l1"})
			c.sink.Emit(event.Event{Kind: event.Message, Text: report, Source: "aip-l1"})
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
