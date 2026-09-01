package control

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/contract"
)

func TestAIPPermissionGateEnforcesRuntimeScope(t *testing.T) {
	root := t.TempDir()
	gate := newAIPPermissionGate(root, AIPPolicySpec{
		ReadPaths: []string{"src/a.go", "src/a_test.go"}, WritePaths: []string{"src/a.go"}, Commands: []string{"go test ./..."},
	})
	tests := []struct {
		name     string
		tool     string
		args     string
		readOnly bool
		want     bool
	}{
		{"approved read", "read_file", `{"path":"src/a.go"}`, true, true},
		{"unapproved read", "read_file", `{"path":"secrets.txt"}`, true, false},
		{"approved write", "edit_file", `{"path":"src/a.go"}`, false, true},
		{"unapproved write", "write_file", `{"path":"src/other.go"}`, false, false},
		{"trusted command", "bash", `{"command":"go test ./..."}`, false, true},
		{"untrusted command", "bash", `{"command":"git push"}`, false, false},
		{"network", "web_fetch", `{"url":"https://example.com"}`, true, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			allow, _, err := gate.Check(context.Background(), test.tool, json.RawMessage(test.args), test.readOnly)
			if err != nil {
				t.Fatal(err)
			}
			if allow != test.want {
				t.Fatalf("allow = %t, want %t", allow, test.want)
			}
		})
	}
	abs := filepath.Join(root, "src", "a.go")
	allow, _, err := gate.Check(context.Background(), "read_file", json.RawMessage(`{"path":"`+filepath.ToSlash(abs)+`"}`), true)
	if err != nil || !allow {
		t.Fatalf("absolute approved path allow=%t err=%v", allow, err)
	}
}

func TestAIPPermissionGateDoesNotListParentDirectoryOfPublishedFiles(t *testing.T) {
	root := t.TempDir()
	gate := newAIPPermissionGate(root, AIPPolicySpec{ReadPaths: []string{"README.md", "docs/guide.md"}, ReadOnly: true})
	for _, request := range []struct {
		tool string
		args string
	}{
		{tool: "ls", args: `{"path":"."}`},
		{tool: "directory_tree", args: `{"path":"."}`},
		{tool: "glob", args: `{"pattern":"**/*"}`},
	} {
		allow, _, err := gate.Check(context.Background(), request.tool, json.RawMessage(request.args), true)
		if err != nil {
			t.Fatal(err)
		}
		if allow {
			t.Fatalf("%s unexpectedly listed a parent directory", request.tool)
		}
	}
	allow, _, err := gate.Check(context.Background(), "read_file", json.RawMessage(`{"path":"README.md"}`), true)
	if err != nil || !allow {
		t.Fatalf("published file read allow=%t err=%v", allow, err)
	}
}

func TestAIPCheckerGateHasNoWriteOrShellAuthority(t *testing.T) {
	gate := newAIPPermissionGate(t.TempDir(), AIPPolicySpec{ReadPaths: []string{"a.go"}, WritePaths: []string{"a.go"}, Commands: []string{"go test"}, ReadOnly: true})
	for _, call := range []struct{ tool, args string }{
		{"edit_file", `{"path":"a.go"}`},
		{"bash", `{"command":"go test"}`},
	} {
		allow, _, err := gate.Check(context.Background(), call.tool, json.RawMessage(call.args), false)
		if err != nil || allow {
			t.Fatalf("checker call %s allow=%t err=%v", call.tool, allow, err)
		}
	}
}

func TestAIPResearchGateAllowsOnlyReadOnlyWebTools(t *testing.T) {
	gate := newAIPPermissionGate(t.TempDir(), AIPPolicySpec{ReadOnly: true, AllowResearch: true})
	for _, toolName := range []string{"web_search", "web_fetch"} {
		allow, _, err := gate.Check(context.Background(), toolName, json.RawMessage(`{"query":"official docs"}`), true)
		if err != nil || !allow {
			t.Fatalf("research tool %s allow=%t err=%v", toolName, allow, err)
		}
	}
	for _, toolName := range []string{"install_source", "write_file"} {
		allow, _, err := gate.Check(context.Background(), toolName, json.RawMessage(`{"path":"x"}`), false)
		if err != nil || allow {
			t.Fatalf("research gate allowed %s: allow=%t err=%v", toolName, allow, err)
		}
	}
}

func TestAIPQuestionCapabilityIsLimitedToExplicitParentPolicy(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		name string
		spec AIPPolicySpec
		want bool
	}{
		{name: "ordinary role", spec: AIPPolicySpec{ReadOnly: true}, want: false},
		{name: "user-facing parent", spec: AIPPolicySpec{ReadOnly: true, AllowUserQuestions: true}, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			allow, _, err := newAIPPermissionGate(root, test.spec).Check(context.Background(), "ask", json.RawMessage(`{"questions":[]}`), true)
			if err != nil || allow != test.want {
				t.Fatalf("ask allow=%t err=%v, want %t", allow, err, test.want)
			}
		})
	}
}

func TestAIPNoToolsGateBlocksEvenReadOnlyTools(t *testing.T) {
	gate := newAIPPermissionGate(t.TempDir(), AIPPolicySpec{ReadPaths: []string{"source.go"}, ReadOnly: true, NoTools: true})
	allow, reason, err := gate.Check(context.Background(), "read_file", json.RawMessage(`{"path":"source.go"}`), true)
	if err != nil || allow {
		t.Fatalf("no-tools gate allowed read_file: allow=%t reason=%q err=%v", allow, reason, err)
	}
	if reason != "blocked by AIP authority: this role has no tool capability" {
		t.Fatalf("unexpected no-tools reason %q", reason)
	}
}

func TestAIPDynamicCommandGateDelegatesLanguageAndSyntaxToWorkerAndSandbox(t *testing.T) {
	gate := newAIPPermissionGate(t.TempDir(), AIPPolicySpec{
		Authority: contract.AuthorityEnvelope{Capabilities: []contract.AuthorityCapability{contract.AuthorityExecuteProcess}},
		ReadPaths: []string{"app.go"}, WritePaths: []string{"app.go"}, AllowDynamicCommands: true,
	})
	for _, command := range []string{
		"go test ./...", "python -m unittest discover", "node verify.js", "custom-runtime verify", "tool-a | tool-b",
	} {
		encoded, err := json.Marshal(map[string]string{"command": command})
		if err != nil {
			t.Fatal(err)
		}
		allow, _, err := gate.Check(context.Background(), "bash", encoded, false)
		if err != nil {
			t.Fatalf("%q: %v", command, err)
		}
		if !allow {
			t.Fatalf("dynamic command %q was rejected by an AIP language/syntax policy", command)
		}
	}
	denied := newAIPPermissionGate(t.TempDir(), AIPPolicySpec{
		Authority:            contract.AuthorityEnvelope{Capabilities: []contract.AuthorityCapability{contract.AuthorityReadLocal}},
		AllowDynamicCommands: true,
	})
	allow, _, err := denied.Check(context.Background(), "bash", json.RawMessage(`{"command":"any-runtime test"}`), false)
	if err != nil || allow {
		t.Fatalf("process execution without Authority allow=%t err=%v", allow, err)
	}
}

func TestAIPReadOnlyRunConsumesReasonixCommandClassification(t *testing.T) {
	gate := newAIPPermissionGate(t.TempDir(), AIPPolicySpec{
		Authority: contract.AuthorityEnvelope{Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal, contract.AuthorityDiscloseModel, contract.AuthorityExecuteProcess,
		}},
		ReadOnly: true, AllowDynamicCommands: true,
	})
	args := json.RawMessage(`{"command":"project-tool inspect"}`)
	allow, reason, err := gate.Check(context.Background(), "bash", args, true)
	if err != nil || !allow {
		t.Fatalf("Reasonix-classified read-only command allow=%t reason=%q err=%v", allow, reason, err)
	}
	allow, _, err = gate.Check(context.Background(), "bash", args, false)
	if err != nil || allow {
		t.Fatalf("mutating command crossed a read-only AIP Run boundary: allow=%t err=%v", allow, err)
	}
}

func TestAIPPermissionGateAllowsOnlyAuthorizedRoots(t *testing.T) {
	root := t.TempDir()
	gate := newAIPPermissionGate(root, AIPPolicySpec{
		ReadRoots: []string{"src"}, WriteRoots: []string{"src"}, CreateRoots: []string{"src"}, DeniedRoots: []string{"src/private"},
		AllowDynamicCommands: true,
	})
	for _, test := range []struct {
		name, tool, args string
		want             bool
	}{
		{"read allowed root", "read_file", `{"path":"src/app.go"}`, true},
		{"list allowed root", "ls", `{"path":"src"}`, true},
		{"write allowed root", "write_file", `{"path":"src/new.go","content":"package src"}`, true},
		{"read denied child", "read_file", `{"path":"src/private/key.txt"}`, false},
		{"write outside root", "write_file", `{"path":"other.go","content":"x"}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			allow, _, err := gate.Check(context.Background(), test.tool, json.RawMessage(test.args), false)
			if err != nil || allow != test.want {
				t.Fatalf("allow=%t want=%t err=%v", allow, test.want, err)
			}
		})
	}
}
