package aipcli

import (
	"context"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/control"
	"reasonix/internal/event"
)

// pairedCorpusFactory fixes the semantic and acceptance support roles while
// retaining real Builder and Checker sessions. This isolates Worker behavior
// from alignment and verifier sampling variance in paired corpus experiments.
type pairedCorpusFactory struct {
	semantic adapter.ControllerFactory
	runtime  adapter.ControllerFactory
}

func (f pairedCorpusFactory) NewAIPController(ctx context.Context, root string, options adapter.ReasonixOptions, role control.AIPRole, policy control.AIPPolicySpec, sink event.Sink) (*control.Controller, error) {
	switch role {
	case control.AIPRoleReflector, control.AIPRoleAligner, control.AIPRolePlanner, control.AIPRoleSpecChecker,
		control.AIPRoleVerifier, control.AIPRoleCritic:
		return f.semantic.NewAIPController(ctx, root, options, role, policy, sink)
	default:
		return f.runtime.NewAIPController(ctx, root, options, role, policy, sink)
	}
}

func corpusSupportRoleMode(options corpusSmokeOptions) string {
	if options.worker == "mock" {
		return "synthetic-all-roles"
	}
	if options.frozenSupport {
		return "frozen-semantic-support-real-builder-checker"
	}
	return "real-all-roles"
}
