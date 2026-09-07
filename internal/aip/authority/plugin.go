package authority

import (
	"fmt"
	"strings"

	"reasonix/internal/plugin"
	"reasonix/internal/sandbox"
	"reasonix/internal/tool"
)

// PreparePlugin consumes the current Grant. No config provenance, stored
// legacy launch consent, or server-declared safety hint can issue authority.
func (g *Gate) PreparePlugin(spec plugin.Spec) (plugin.Spec, bool) {
	required := pluginCapabilities(spec)
	for _, capability := range required {
		if !g.grant.Allows(capability) {
			g.deny("mcp:"+spec.Name, "", required, fmt.Sprintf("current Authority does not grant %s for this plugin", capability))
			return plugin.Spec{}, false
		}
	}
	// Only transport fields survive; legacy grants and process defaults do not.
	prepared := plugin.Spec{
		Name: spec.Name, Type: spec.Type, Command: spec.Command, Args: spec.Args, Env: spec.Env,
		URL: spec.URL, Headers: spec.Headers, WorkspaceRoot: g.workDir, Dir: g.workDir,
		DefaultStartupTimeout: spec.DefaultStartupTimeout, StartupTimeout: spec.StartupTimeout,
		DefaultCallTimeout: spec.DefaultCallTimeout, CallTimeout: spec.CallTimeout, ToolTimeouts: spec.ToolTimeouts,
		Authorized: true, ProcessMode: plugin.MCPProcessConfined,
		Sandbox: sandbox.Spec{Mode: "enforce", ReadRoots: g.grant.ReadRoots(), WriteRoots: g.grant.WriteRoots(),
			AppContainerWriteRoots: g.grant.WriteRoots(), Network: g.grant.Allows(SendToNetwork), MinimalWrites: true},
	}
	if !sandbox.Available() {
		prepared.ProcessMode = plugin.MCPProcessHost
	}
	return prepared, true
}

func pluginCapabilities(spec plugin.Spec) []Capability {
	// Opaque transport configuration and process environment are not proven
	// credential-free. MCP annotations do not constrain server behavior.
	required := []Capability{DiscloseToModel, ExternalEffect, SendToNetwork, UseCredential}
	transport := strings.ToLower(strings.TrimSpace(spec.Type))
	if transport == "" || transport == "stdio" {
		// The existing launcher may probe a login shell before confinement;
		// Unix child sandboxes also do not enforce a read-root allowlist.
		// Host-process consent acknowledges that limit, never expands roots.
		required = append(required, ReadLocal, WriteOrDelete, ExecuteLocalProcess, UnconfinedHostProcess)
	}
	return required
}

// BindPluginTools binds only the actually discovered catalog to this Gate.
// Names or MCP annotations supplied by a Worker cannot create a binding.
func (g *Gate) BindPluginTools(spec plugin.Spec, candidates []tool.Tool) error {
	if _, ok := g.PreparePlugin(spec); !ok {
		return fmt.Errorf("plugin is not authorized")
	}
	seen := map[string]bool{}
	for _, candidate := range candidates {
		metadata, ok := candidate.(tool.MCPMetadata)
		if !ok || metadata.MCPServerName() != spec.Name || metadata.MCPRawToolName() == "" {
			return fmt.Errorf("plugin tool has a different server identity")
		}
		if _, exists := g.tools.Get(candidate.Name()); exists || seen[candidate.Name()] {
			return fmt.Errorf("duplicate plugin tool %q", candidate.Name())
		}
		seen[candidate.Name()] = true
	}
	if g.plugins == nil {
		g.plugins = make(map[string]actionPolicy)
	}
	for _, candidate := range candidates {
		g.plugins[candidate.Name()] = actionPolicy{readOnly: candidate.ReadOnly(), required: pluginCapabilities(spec)}
		g.tools.Add(candidate)
	}
	return nil
}
