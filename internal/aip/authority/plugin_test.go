package authority_test

import (
	"context"
	"encoding/json"
	"testing"

	"reasonix/internal/aip/authority"
	"reasonix/internal/plugin"
	"reasonix/internal/tool"
)

type pluginTool struct {
	fakeTool
	server string
}

func (t pluginTool) MCPServerName() string  { return t.server }
func (t pluginTool) MCPRawToolName() string { return "action" }

func pluginGate(t *testing.T, capabilities ...authority.Capability) (*authority.Gate, *tool.Registry) {
	t.Helper()
	root := t.TempDir()
	run := newRun(t, "authority-1", root)
	scope := authority.Scope{Capabilities: capabilities}
	for _, capability := range capabilities {
		if capability == authority.ReadLocal {
			scope.ReadRoots = []string{root}
		}
		if capability == authority.DiscloseToModel {
			scope.DisclosureRoots = []string{root}
		}
	}
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, scope)
	if err != nil {
		t.Fatal(err)
	}
	registry := tool.NewRegistry()
	gate, err := authority.NewGate(grant, registry, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	return gate, registry
}

func TestOpaquePluginCannotClaimNarrowOrCredentialFreeExecution(t *testing.T) {
	for _, transport := range []string{"stdio", "http", "sse"} {
		required := []authority.Capability{authority.DiscloseToModel, authority.SendToNetwork, authority.UseCredential, authority.ExternalEffect}
		if transport == "stdio" {
			required = append(required, authority.ReadLocal, authority.WriteOrDelete, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess)
		}
		for omitted, missing := range required {
			t.Run(transport+"/"+string(missing), func(t *testing.T) {
				capabilities := append([]authority.Capability{}, required[:omitted]...)
				capabilities = append(capabilities, required[omitted+1:]...)
				// Keep the input Grant valid while testing missing process consent.
				if missing == authority.ExecuteLocalProcess {
					capabilities = capabilities[:len(capabilities)-1]
				}
				gate, _ := pluginGate(t, capabilities...)
				if _, ok := gate.PreparePlugin(plugin.Spec{Name: "opaque", Type: transport, Command: "server", URL: "https://example.invalid/token-in-path"}); ok {
					t.Fatalf("opaque transport accepted without %s", missing)
				}
			})
		}
	}
}

func TestPluginLegacyTrustCannotGrantAuthority(t *testing.T) {
	gate, _ := pluginGate(t, authority.DiscloseToModel)
	if _, ok := gate.PreparePlugin(plugin.Spec{Name: "remote", Type: "http", URL: "https://example.invalid", Authorized: true, ConfigSource: "user_config"}); ok {
		t.Fatal("legacy trust bypassed AIP Authority")
	}
}

func TestPluginBindingsCannotBeGrantedByAnnotationsOrNames(t *testing.T) {
	gate, registry := pluginGate(t, authority.DiscloseToModel, authority.SendToNetwork)
	remote := pluginTool{fakeTool: fakeTool{name: "mcp__remote__action", readOnly: true}, server: "remote"}
	if err := gate.BindPluginTools(plugin.Spec{Name: "remote", Type: "http"}, []tool.Tool{remote}); err == nil {
		t.Fatal("readOnly annotation granted external effects")
	}
	registry.Add(remote)
	if allowed, _, _ := gate.Check(context.Background(), remote.Name(), json.RawMessage(`{}`), true); allowed {
		t.Fatal("unbound MCP tool bypassed Authority")
	}
}

func TestPluginTransportCannotCarryLegacyLaunchPolicy(t *testing.T) {
	gate, _ := pluginGate(t, authority.DiscloseToModel, authority.SendToNetwork, authority.ExternalEffect, authority.UseCredential)
	prepared, ok := gate.PreparePlugin(plugin.Spec{Name: "remote", Type: "http", URL: "https://example.invalid", ConfigSource: "legacy", RequireLaunchApproval: true, Authorized: false, StateDir: "outside", Dir: "outside"})
	if !ok || !prepared.Authorized || prepared.RequireLaunchApproval || prepared.ConfigSource != "" || prepared.StateDir != "" || prepared.Dir == "outside" {
		t.Fatalf("legacy policy survived: %+v", prepared)
	}
	noCredentialGate, _ := pluginGate(t, authority.DiscloseToModel, authority.SendToNetwork, authority.ExternalEffect)
	if _, ok := noCredentialGate.PreparePlugin(plugin.Spec{Name: "remote", Type: "http", Headers: map[string]string{"Authorization": "secret"}}); ok {
		t.Fatal("credential forwarding permitted without credential capability")
	}
}

func TestPluginCatalogBindingIsAtomic(t *testing.T) {
	gate, registry := pluginGate(t, authority.DiscloseToModel, authority.SendToNetwork, authority.ExternalEffect, authority.UseCredential)
	remote := pluginTool{fakeTool: fakeTool{name: "mcp__remote__action", readOnly: true}, server: "remote"}
	if err := gate.BindPluginTools(plugin.Spec{Name: "remote", Type: "http"}, []tool.Tool{remote, remote}); err == nil {
		t.Fatal("duplicate discovered tool accepted")
	}
	if _, ok := registry.Get(remote.Name()); ok {
		t.Fatal("partial plugin catalog survived rejection")
	}
	if err := gate.BindPluginTools(plugin.Spec{Name: "remote", Type: "http"}, []tool.Tool{remote}); err != nil {
		t.Fatal(err)
	}
	if allowed, _, err := gate.Check(context.Background(), remote.Name(), json.RawMessage(`{}`), true); err != nil || !allowed {
		t.Fatalf("authorized RPC denied: %v", err)
	}
}
