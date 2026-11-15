package execution

import (
	"context"
	"fmt"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/toolset"
	"reasonix/internal/config"
	"reasonix/internal/plugin"
	"reasonix/internal/tool"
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

func (e *Engine) connectPlugins(ctx context.Context, host *plugin.Host, gate *authority.Gate, sink *eventFacts, connect func(context.Context, plugin.Spec) ([]tool.Tool, error)) []string {
	// Unavailable optional capabilities must not veto unrelated authorized work.
	var unavailable []string
	prepared := make([]plugin.Spec, 0, len(e.plugins))
	for _, spec := range e.plugins {
		approved, ok := gate.PreparePlugin(spec)
		if !ok {
			unavailable = append(unavailable, fmt.Sprintf("Optional plugin %q is unavailable under the current permissions.", spec.Name))
			continue
		}
		approved.Sandbox.AccessToken = e.AccessToken
		prepared = append(prepared, approved)
	}
	for _, spec := range prepared {
		if spec.Type == "" || spec.Type == "stdio" {
			// Entering this transport can run host-side launch probes even when
			// initialization fails. Child confinement is only defense in depth.
			boundary := "host"
			if e.AccessToken != 0 || e.ToolBoundary != nil {
				boundary = "native-identity"
			}
			sink.facts = append(sink.facts, NewProcessBoundaryFact(
				"MCP stdio launch attempt", sink.workspace, boundary, nil, "uncontrolled",
			))
		}
		callCtx, cancel := context.WithTimeout(ctx, spec.ResolvedStartupTimeout())
		var tools []tool.Tool
		var err error
		if connect != nil {
			tools, err = connect(callCtx, spec)
		} else if e.ToolBoundary != nil {
			err = fmt.Errorf("selected execution boundary does not bind plugins")
		} else {
			tools, err = host.EnsureConnectedWithLifecycle(ctx, callCtx, spec, 0)
		}
		cancel()
		if err != nil {
			message := fmt.Sprintf("Optional plugin %q is unavailable: startup failed.", spec.Name)
			sink.facts = append(sink.facts, NewToolResultFact("plugin_startup", "", fmt.Errorf("%s", message)))
			unavailable = append(unavailable, message)
			continue
		}
		if err := gate.BindPluginTools(spec, tools); err != nil {
			message := fmt.Sprintf("Optional plugin %q is unavailable: tool catalog rejected.", spec.Name)
			sink.facts = append(sink.facts, NewToolResultFact("plugin_startup", "", fmt.Errorf("%s", message)))
			unavailable = append(unavailable, message)
		}
	}
	return unavailable
}
