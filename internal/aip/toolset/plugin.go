package toolset

import (
	"maps"
	"strings"
	"time"

	"reasonix/internal/config"
	"reasonix/internal/plugin"
)

// PluginSpec maps transport configuration only. Callers must supply current
// authorization, isolation and lifetime before opening a connection.
func PluginSpec(entry config.PluginEntry, workspace string, startup, call time.Duration) plugin.Spec {
	e := entry.ExpandedPlugin()
	return plugin.Spec{
		Name: e.Name, Type: e.Type, Command: e.Command, Args: e.Args, Env: maps.Clone(e.Env),
		URL: e.URL, Headers: maps.Clone(e.Headers), WorkspaceRoot: strings.TrimSpace(workspace),
		DefaultStartupTimeout: startup, DefaultCallTimeout: call,
		StartupTimeout: secondsDuration(e.StartupTimeoutSeconds),
		CallTimeout:    secondsDuration(e.CallTimeoutSeconds), ToolTimeouts: toolTimeoutDurations(e.ToolTimeoutSeconds),
	}
}

func secondsDuration(seconds int) time.Duration {
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func toolTimeoutDurations(seconds map[string]int) map[string]time.Duration {
	var out map[string]time.Duration
	for name, seconds := range seconds {
		name = strings.TrimSpace(name)
		if name == "" || seconds <= 0 {
			continue
		}
		if out == nil {
			out = make(map[string]time.Duration)
		}
		out[name] = time.Duration(seconds) * time.Second
	}
	return out
}
