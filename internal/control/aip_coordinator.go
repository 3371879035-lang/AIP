package control

import (
	"context"

	"reasonix/internal/aip/contract"
	"reasonix/internal/event"
)

// AIPRole identifies an internal AIP agent invocation. Internal roles bypass
// the native AIP router so aligner, builder, and checker sessions cannot start
// another programming loop recursively.
type AIPRole string

const (
	AIPRoleUser        AIPRole = ""
	AIPRoleAligner     AIPRole = "aligner"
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
}

// AIPCoordinator is the Controller-facing port for the native programming
// pipeline. The implementation is injected by boot, keeping control independent
// from the concrete AIP runtime and agent factory.
type AIPCoordinator interface {
	ShouldHandle(input string) bool
	Run(ctx context.Context, req AIPRunRequest) error
	Status() contract.AIPRunStatus
}

// AIPFeedbackObserver is an optional side-channel for a user's explicit reply
// to AIP's non-blocking delivery-feedback offer. It records typed local
// evidence, then leaves the normal user-facing Reasonix turn untouched.
type AIPFeedbackObserver interface {
	ObserveUserFeedback(context.Context, AIPRunRequest) (bool, error)
}

func (c *Controller) shouldRouteAIP(raw string) bool {
	return c != nil && c.aipRole == AIPRoleUser && c.aipCoordinator != nil && c.aipCoordinator.ShouldHandle(raw)
}

func (c *Controller) observeAIPFeedback(ctx context.Context, input, raw, display string, interactive bool) (bool, error) {
	if c == nil || c.aipRole != AIPRoleUser || c.aipCoordinator == nil {
		return false, nil
	}
	observer, ok := c.aipCoordinator.(AIPFeedbackObserver)
	if !ok {
		return false, nil
	}
	return observer.ObserveUserFeedback(ctx, AIPRunRequest{
		Input: input, RawInput: raw, Display: display, WorkspaceRoot: c.workspaceRoot,
		SessionPath: c.SessionPath(), Interactive: interactive, Ask: c.Ask,
	})
}

func (c *Controller) runAIPOr(ctx context.Context, input, raw, display string, interactive bool, fallback func() error) error {
	req := AIPRunRequest{
		Input: input, RawInput: raw, Display: display, WorkspaceRoot: c.workspaceRoot,
		SessionPath: c.SessionPath(), Interactive: interactive, Ask: c.Ask,
	}
	if !c.shouldRouteAIP(raw) {
		return fallback()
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
