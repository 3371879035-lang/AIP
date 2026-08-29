//go:build aipdev

package aipcli

import (
	"context"
	"errors"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/tool"
)

// pairedCorpusFactory fixes the semantic and acceptance support roles while
// retaining real Builder and Checker sessions. This isolates Worker behavior
// from alignment and verifier sampling variance in paired corpus experiments.
type pairedCorpusFactory struct {
	semantic adapter.ControllerFactory
	runtime  adapter.ControllerFactory
}

func (f pairedCorpusFactory) NewAIPExecutionRegistry(ctx context.Context, root string, policy control.AIPPolicySpec) (*tool.Registry, error) {
	factory, ok := f.runtime.(adapter.ParentExecutionRegistryFactory)
	if !ok {
		return nil, errors.New("paired corpus runtime does not provide an execution registry")
	}
	return factory.NewAIPExecutionRegistry(ctx, root, policy)
}

func (f pairedCorpusFactory) NewAIPParentRegistry(ctx context.Context, root string, role control.AIPRole, policy control.AIPPolicySpec) (*tool.Registry, error) {
	factory, ok := f.semantic.(adapter.ParentExecutionRegistryFactory)
	if !ok {
		return nil, errors.New("paired corpus semantic runtime does not provide a parent registry")
	}
	return factory.NewAIPParentRegistry(ctx, root, role, policy)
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
