package authority_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/authority"
	"reasonix/internal/permission"
)

func TestOpenProfileReadsDoNotRequireEvidenceRegistration(t *testing.T) {
	project, outside := t.TempDir(), t.TempDir()
	path := filepath.Join(outside, "ordinary-document.txt")
	if err := os.WriteFile(path, []byte("ordinary local input"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, profile := range []authority.Profile{authority.Protected, authority.Auto, authority.FullAccess} {
		t.Run(string(profile), func(t *testing.T) {
			selection := authority.Selection{Profile: profile}
			if profile == authority.FullAccess {
				selection.AccessRoots = []string{project}
			}
			scope, err := authority.CompileSelection(selection, project, nil)
			if err != nil {
				t.Fatal(err)
			}
			grant, err := authority.NewGovernor().NewInteractionGrant("grant", "conversation", "turn", scope)
			if err != nil {
				t.Fatal(err)
			}
			if !grant.AllowsReadPath(path) || !grant.AllowsDisclosurePath(path) {
				t.Fatal("ordinary local read still requires evidence registration")
			}
			if grant.AllowsWritePath(path) {
				t.Fatal("read permission expanded to writes")
			}
		})
	}
}

func TestOpenProfilePolicyRulesRemainImmutableAndAuthenticated(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "restricted.txt")
	if err := os.WriteFile(path, []byte("restricted content"), 0600); err != nil {
		t.Fatal(err)
	}
	policy := permission.New("allow", nil, nil, nil).WithAllowDynamicBashFallback(true)
	policy.Deny = []permission.Rule{{Tool: "read_file", Subject: path, Literal: true}}
	scope := authority.Scope{ToolPolicy: &policy, Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel}}
	compiled, err := authority.CompileSelection(authority.Selection{Profile: authority.Custom, Custom: &scope}, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	policy.Deny[0].Subject = "changed outside compiler"
	run := newRun(t, "authority-1", t.TempDir())
	owner := authority.NewGovernor()
	grant, err := owner.NewRunGrant("authority-1", run, compiled)
	if err != nil {
		t.Fatal(err)
	}
	compiled.ToolPolicy.Deny[0].Subject = "changed outside grant"
	data, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := owner.RestoreGrant(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, current := range []authority.Grant{grant, restored} {
		gate, err := authority.NewGate(current, fileRegistry("read_file"), root, nil)
		if err != nil {
			t.Fatal(err)
		}
		if allowed, _, err := gate.Check(context.Background(), "read_file", json.RawMessage(`{"path":"restricted.txt"}`), true); err != nil || allowed {
			t.Fatalf("relative path bypassed immutable/persisted absolute deny: %v %v", allowed, err)
		}
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	delete(wire, "tool_policy")
	tampered, _ := json.Marshal(wire)
	if _, err := owner.RestoreGrant(tampered); err == nil {
		t.Fatal("policy removal bypassed authentication")
	}
}

func TestOpenProfileRetainsToolSpecificRulesAndRelativeAllows(t *testing.T) {
	root := t.TempDir()
	policy := permission.New("deny", []string{"write_file=allowed.txt"}, nil, []string{"read_file"})
	run := newRun(t, "authority-1", root)
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{ToolPolicy: &policy, Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete}})
	if err != nil {
		t.Fatal(err)
	}
	gate, err := authority.NewGate(grant, fileRegistry("read_file", "ls", "write_file"), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool, path     string
		readOnly, want bool
	}{
		{"read_file", "allowed.txt", true, false},
		{"ls", ".", true, true},
		{"write_file", "allowed.txt", false, true},
		{"write_file", "other.txt", false, false},
	} {
		args, _ := json.Marshal(map[string]string{"path": tc.path})
		allowed, _, err := gate.Check(context.Background(), tc.tool, args, tc.readOnly)
		if err != nil || allowed != tc.want {
			t.Errorf("%s(%s): allowed=%v err=%v", tc.tool, tc.path, allowed, err)
		}
	}
}

func TestOpenProfileDoesNotPersistProcessLocalApproval(t *testing.T) {
	policy := permission.New("allow", nil, nil, nil).WithSessionAllow([]string{"Bash"})
	scope := authority.Scope{ToolPolicy: &policy}
	if _, err := authority.CompileSelection(authority.Selection{Profile: authority.Custom, Custom: &scope}, t.TempDir(), nil); err == nil {
		t.Fatal("process-local approval was promoted to persistent Run consent")
	}
}

func TestOpenProfileFileOnlyCustomScopeCannotAuthorizeWholeWorkspace(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "only-this-file.txt")
	if err := os.WriteFile(path, []byte("permitted"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, restricted := range []authority.Capability{authority.ReadLocal, authority.DiscloseToModel} {
		policy := permission.New("allow", nil, nil, nil)
		scope := authority.Scope{ToolPolicy: &policy, Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel}}
		if restricted == authority.ReadLocal {
			scope.ReadFiles = []string{path}
		} else {
			scope.DisclosureFiles = []string{path}
		}
		if err := authority.ValidateScopeForWorkspace(scope, root); err == nil {
			t.Errorf("%s exact-file scope authorized a directory", restricted)
		}
	}
}

func TestOpenProfileUsesExistingToolPolicyWithoutGrantingCapabilities(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name   string
		policy permission.Policy
		want   bool
	}{
		{"trusted dynamic", permission.New("allow", nil, nil, nil).WithAllowDynamicBashFallback(true), true},
		{"explicit deny", permission.New("allow", nil, nil, []string{"Bash"}).WithAllowDynamicBashFallback(true), false},
		{"explicit ask", permission.New("allow", nil, []string{"Bash"}, nil).WithAllowDynamicBashFallback(true), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := newRun(t, "authority-1", t.TempDir())
			scope := authority.Scope{ToolPolicy: &tc.policy, Capabilities: []authority.Capability{authority.ExecuteLocalProcess, authority.UnconfinedHostProcess}}
			grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, scope)
			if err != nil {
				t.Fatal(err)
			}
			gate, err := authority.NewGate(grant, fileRegistry("bash", "write_file"), root, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, command := range []string{"python -c 'print(1)'", "node -e 'console.log(1)'", "go test ./...", "echo local"} {
				args, _ := json.Marshal(map[string]string{"command": command})
				allowed, _, err := gate.Check(context.Background(), "bash", args, false)
				if err != nil || allowed != tc.want {
					t.Fatalf("%s: %v %v", command, allowed, err)
				}
			}
			allowed, _, err := gate.Check(context.Background(), "write_file", json.RawMessage(`{"path":"no-write.txt"}`), false)
			if err != nil || allowed {
				t.Fatalf("tool policy created missing write capability: %v %v", allowed, err)
			}
		})
	}
}

func TestOpenProfileFullAccessNeedsNoExtraWriteRoots(t *testing.T) {
	scope, err := authority.CompileSelection(authority.Selection{Profile: authority.FullAccess}, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, scope)
	if err != nil {
		t.Fatal(err)
	}
	if !grant.AllowsWritePath(run.CandidateWorkspaceRoot()) || grant.AllowsWritePath(t.TempDir()) {
		t.Fatal("FullAccess did not preserve explicit task write scope")
	}
}

func TestOpenProfileCustomPolicyDoesNotReplaceExplicitReadScope(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	policy := permission.New("allow", nil, nil, nil)
	scope := authority.Scope{ToolPolicy: &policy, Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel}, ReadRoots: []string{root}, DisclosureRoots: []string{root}}
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, scope)
	if err != nil {
		t.Fatal(err)
	}
	if !grant.AllowsReadPath(root) || !grant.AllowsReadPath(run.CandidateWorkspaceRoot()) {
		t.Fatal("explicit read scope lost")
	}
	if grant.AllowsReadPath(outside) || grant.AllowsDisclosurePath(outside) {
		t.Fatal("shared evaluator replaced an explicit custom read scope")
	}
}

func TestOpenProfileOfflineDoesNotDisableTrustedLocalExecution(t *testing.T) {
	root := t.TempDir()
	scope, err := authority.CompileSelection(authority.Selection{Profile: authority.FullAccess, AccessRoots: []string{root}}, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, scope)
	if err != nil {
		t.Fatal(err)
	}
	if !grant.Allows(authority.UnconfinedHostProcess) || grant.Allows(authority.SendToNetwork) {
		t.Fatalf("local execution and network consent are coupled: %v", grant.Capabilities())
	}
}
