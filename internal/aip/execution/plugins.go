package execution

import (
	"context"
	"fmt"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/toolset"
	"reasonix/internal/config"
	"reasonix/internal/plugin"
)

func configuredPlugins(entries []config.PluginEntry) ([]plugin.Spec, error) {
	var specs []plugin.Spec
	names := map[string]bool{}
	for _, entry := range entries {
		if strings.TrimSpace(entry.Name) == "" || names[entry.Name] {
			return nil, fmt.Errorf("plugin names must be nonempty and unique")
		}
		names[entry.Name] = true
		spec := toolset.PluginSpec(entry, "", 0, 0)
		spec.Type = strings.ToLower(strings.TrimSpace(spec.Type))
		switch spec.Type {
		case "", "stdio":
			if strings.TrimSpace(spec.Command) == "" {
				return nil, fmt.Errorf("plugin %q requires a command", spec.Name)
			}
		case "http", "streamable-http", "streamable_http", "sse":
			if strings.TrimSpace(spec.URL) == "" {
				return nil, fmt.Errorf("plugin %q requires a URL", spec.Name)
			}
		default:
			return nil, fmt.Errorf("plugin %q has an unsupported transport", spec.Name)
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

func (e *Engine) connectPlugins(ctx context.Context, host *plugin.Host, gate *authority.Gate, sink *eventFacts) bool {
	// Validate all launches before the first connection. A later denied entry
	// cannot leave an earlier server running while waiting for user authority.
	prepared := make([]plugin.Spec, 0, len(e.plugins))
	for _, spec := range e.plugins {
		approved, ok := gate.PreparePlugin(spec)
		if !ok {
			sink.facts = append(sink.facts, NewSetupErrorFact(fmt.Errorf("plugin %q requires authorization before work can start", spec.Name)))
			return false
		}
		prepared = append(prepared, approved)
	}
	for _, spec := range prepared {
		if spec.Type == "" || spec.Type == "stdio" {
			// Entering this transport can run host-side launch probes even when
			// initialization fails. Child confinement is only defense in depth.
			sink.facts = append(sink.facts, NewProcessBoundaryFact(
				"MCP stdio launch attempt", sink.workspace, "host", nil, "uncontrolled",
			))
		}
		callCtx, cancel := context.WithTimeout(ctx, spec.ResolvedStartupTimeout())
		tools, err := host.EnsureConnectedWithLifecycle(ctx, callCtx, spec, 0)
		cancel()
		if err != nil {
			sink.facts = append(sink.facts, NewSetupErrorFact(fmt.Errorf("plugin %q startup: %w", spec.Name, err)))
			return false
		}
		if err := gate.BindPluginTools(spec, tools); err != nil {
			sink.facts = append(sink.facts, NewSetupErrorFact(err))
			return false
		}
	}
	return true
}
