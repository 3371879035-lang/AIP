package authority_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/aip/authority"
	"reasonix/internal/permission"
	"reasonix/internal/sandbox"
	"reasonix/internal/tool"
)

var _ agent.Gate = (*authority.Gate)(nil)

type fakeTool struct {
	name     string
	readOnly bool
}

type recordingActionApprover struct {
	calls   int
	request authority.Request
	allow   bool
}

func (approver *recordingActionApprover) ApproveAction(_ context.Context, request authority.Request, _ json.RawMessage) (bool, string, error) {
	approver.calls++
	approver.request = request
	return approver.allow, "declined for test", nil
}

func (f fakeTool) Name() string                                             { return f.name }
func (f fakeTool) Description() string                                      { return "test tool" }
func (f fakeTool) Schema() json.RawMessage                                  { return json.RawMessage(`{"type":"object"}`) }
func (f fakeTool) Execute(context.Context, json.RawMessage) (string, error) { return "unused", nil }
func (f fakeTool) ReadOnly() bool                                           { return f.readOnly }

func fileRegistry(names ...string) *tool.Registry {
	registry := tool.NewRegistry()
	for _, name := range names {
		registry.Add(fakeTool{name: name, readOnly: name == "read_file" || name == "inspect_artifact" || name == "ls"})
	}
	return registry
}

func TestGateResolvesListDefaultInsideAuthorizedWorkspace(t *testing.T) {
	root := t.TempDir()
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:       []string{root},
		DisclosureRoots: []string{root},
	})
	if err != nil {
		t.Fatal(err)
	}
	gate, err := authority.NewGate(grant, fileRegistry("ls"), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	allowed, _, err := gate.Check(context.Background(), "ls", json.RawMessage(`{}`), true)
	if err != nil || !allowed {
		t.Fatalf("default workspace list allowed = %v, %v", allowed, err)
	}
}

func TestBackgroundManagementUsesExistingAuthority(t *testing.T) {
	for _, granted := range []bool{false, true} {
		root := t.TempDir()
		run := newRun(t, "authority-1", root)
		capabilities := []authority.Capability{authority.ReadLocal}
		if granted {
			capabilities = append(capabilities, authority.DiscloseToModel, authority.ExecuteLocalProcess)
		}
		scope := authority.Scope{Capabilities: capabilities, ReadRoots: []string{root}}
		if granted {
			scope.DisclosureRoots = []string{root}
		}
		grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, scope)
		if err != nil {
			t.Fatal(err)
		}
		registry := tool.NewRegistry()
		for _, name := range []string{"wait", "bash_output", "kill_shell"} {
			registry.Add(fakeTool{name: name, readOnly: name != "kill_shell"})
		}
		gate, err := authority.NewGate(grant, registry, root, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"wait", "bash_output", "kill_shell"} {
			allowed, _, err := gate.Check(context.Background(), name, json.RawMessage(`{"job_id":"bash-1"}`), name != "kill_shell")
			if err != nil || allowed != granted {
				t.Fatalf("%s with capabilities %v: allowed=%t err=%v", name, capabilities, allowed, err)
			}
		}
	}
}

func TestGateRequiresReadAndDisclosureForReadFile(t *testing.T) {
	root := t.TempDir()
	run := newRun(t, "authority-1", t.TempDir())
	path := filepath.Join(root, "input.txt")
	if err := os.WriteFile(path, []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	grant, err := authority.NewGovernor().NewGrant(authority.GrantSpec{
		ID: "authority-1", RunID: run.ID(), RunLineageID: run.LineageID(),
		Capabilities: []authority.Capability{authority.ReadLocal}, ReadRoots: []string{root},
	})
	if err != nil {
		t.Fatal(err)
	}
	var requests []authority.Request
	gate, err := authority.NewGate(grant, fileRegistry("read_file"), root, func(request authority.Request) {
		requests = append(requests, request)
	})
	if err != nil {
		t.Fatal(err)
	}
	allowed, _, err := gate.Check(context.Background(), "read_file", json.RawMessage(`{"path":"input.txt"}`), true)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if allowed {
		t.Fatal("READ_LOCAL without DISCLOSE_TO_MODEL allowed read_file output into model context")
	}
	if len(requests) != 1 || requests[0].ToolName != "read_file" {
		t.Fatalf("capability requests = %+v", requests)
	}
	if requests[0].GrantID != grant.ID() || requests[0].RunID != run.ID() ||
		requests[0].RunLineageID != run.LineageID() {
		t.Fatalf("denial lost Authority lineage: %+v", requests[0])
	}
	if len(requests[0].RequiredCapabilities) != 2 ||
		requests[0].RequiredCapabilities[1] != authority.DiscloseToModel {
		t.Fatalf("denial lost required capabilities: %+v", requests[0])
	}
	if grant.Allows(authority.DiscloseToModel) {
		t.Fatal("denial callback mutated the grant")
	}
}

func TestGateAllowsOnlyRegisteredFileActionsInsideGrantRoots(t *testing.T) {
	readRoot := t.TempDir()
	writeRoot := t.TempDir()
	outside := t.TempDir()
	input := filepath.Join(readRoot, "input.txt")
	if err := os.WriteFile(input, []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := newRun(t, "authority-1", writeRoot)
	grant, err := newRunGrant(t, authority.NewGovernor(), run, readRoot)
	if err != nil {
		t.Fatal(err)
	}
	registry := fileRegistry("read_file", "write_file", "edit_file", "bash", "mcp__server__upload")
	gate, err := authority.NewGate(grant, registry, writeRoot, nil)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		tool     string
		args     string
		readOnly bool
		want     bool
	}{
		{name: "authorized read", tool: "read_file", args: `{"path":"` + filepath.ToSlash(input) + `"}`, readOnly: true, want: true},
		{name: "authorized write", tool: "write_file", args: `{"path":"result.txt"}`, want: true},
		{name: "authorized edit", tool: "edit_file", args: `{"path":"result.txt"}`, want: true},
		{name: "outside write", tool: "write_file", args: `{"path":"` + filepath.ToSlash(filepath.Join(outside, "x")) + `"}`},
		{name: "relative escape", tool: "write_file", args: `{"path":"../escape.txt"}`},
		{name: "registered shell unavailable", tool: "bash", args: `{"command":"echo hi"}`},
		{name: "registered plugin unavailable", tool: "mcp__server__upload", args: `{}`},
		{name: "unregistered unavailable", tool: "unknown", args: `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			allowed, _, err := gate.Check(context.Background(), tc.tool, json.RawMessage(tc.args), tc.readOnly)
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if allowed != tc.want {
				t.Fatalf("allowed = %v, want %v", allowed, tc.want)
			}
		})
	}
}

func TestGateReportsGenericProcessAuthorityForRegisteredShell(t *testing.T) {
	root := t.TempDir()
	run := newRun(t, "authority-1", root)
	grant, err := newRunGrant(t, authority.NewGovernor(), run, root)
	if err != nil {
		t.Fatal(err)
	}
	var requests []authority.Request
	gate, err := authority.NewGate(grant, fileRegistry("bash"), root, func(request authority.Request) {
		requests = append(requests, request)
	})
	if err != nil {
		t.Fatal(err)
	}
	allowed, _, err := gate.Check(context.Background(), "bash", json.RawMessage(`{"command":"echo ok"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if allowed {
		t.Fatal("shell ran without AIP process Authority")
	}
	if len(requests) != 1 || len(requests[0].RequiredCapabilities) == 0 ||
		requests[0].RequiredCapabilities[0] != authority.Capability("EXECUTE_LOCAL_PROCESS") {
		t.Fatalf("shell denial did not request generic process Authority: %+v", requests)
	}
	if requests[0].Path != "" {
		t.Fatalf("shell Authority was incorrectly reduced to a file path: %+v", requests[0])
	}
}

func TestGateRequiresExplicitUnconfinedAuthorityWhenOSSandboxIsUnavailable(t *testing.T) {
	if sandbox.Available() {
		t.Skip("host has an enforceable OS sandbox")
	}
	root := t.TempDir()
	run := newRun(t, "authority-1", root)
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities: []authority.Capability{
			authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete, authority.ExecuteLocalProcess,
		},
		ReadRoots: []string{root}, DisclosureRoots: []string{root},
	})
	if err != nil {
		t.Fatal(err)
	}
	var requests []authority.Request
	gate, err := authority.NewGate(grant, fileRegistry("bash"), root, func(request authority.Request) {
		requests = append(requests, request)
	})
	if err != nil {
		t.Fatal(err)
	}
	allowed, _, err := gate.Check(context.Background(), "bash", json.RawMessage(`{"command":"echo ok"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if allowed || len(requests) != 1 {
		t.Fatalf("unconfined shell allowed=%v requests=%+v", allowed, requests)
	}
	want := []authority.Capability{authority.ExecuteLocalProcess, authority.UnconfinedHostProcess}
	if len(requests[0].RequiredCapabilities) != len(want) {
		t.Fatalf("required capabilities = %v", requests[0].RequiredCapabilities)
	}
	for index := range want {
		if requests[0].RequiredCapabilities[index] != want[index] {
			t.Fatalf("required capabilities = %v, want %v", requests[0].RequiredCapabilities, want)
		}
	}
}

func TestGateAllowsOnlyTheExactInputFile(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input.txt")
	sibling := filepath.Join(root, "sibling.txt")
	for _, path := range []string{input, sibling} {
		if err := os.WriteFile(path, []byte("input"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadFiles:       []string{input},
		DisclosureFiles: []string{input},
	})
	if err != nil {
		t.Fatal(err)
	}
	gate, err := authority.NewGate(grant, fileRegistry("read_file"), run.CandidateWorkspaceRoot(), nil)
	if err != nil {
		t.Fatal(err)
	}
	allowed, _, err := gate.Check(context.Background(), "read_file", json.RawMessage(`{"path":"`+filepath.ToSlash(input)+`"}`), true)
	if err != nil || !allowed {
		t.Fatalf("exact input allowed = %v, %v", allowed, err)
	}
	allowed, _, err = gate.Check(context.Background(), "read_file", json.RawMessage(`{"path":"`+filepath.ToSlash(sibling)+`"}`), true)
	if err != nil || allowed {
		t.Fatalf("sibling allowed = %v, %v", allowed, err)
	}
}

func TestGateRejectsExistingSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symbolic links are unavailable on this host: %v", err)
	}
	run := newRun(t, "authority-1", root)
	grant, err := newRunGrant(t, authority.NewGovernor(), run, root)
	if err != nil {
		t.Fatal(err)
	}
	gate, err := authority.NewGate(grant, fileRegistry("write_file"), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	allowed, _, err := gate.Check(context.Background(), "write_file", json.RawMessage(`{"path":"link/escape.txt"}`), false)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if allowed {
		t.Fatal("gate followed a symlink outside the write root")
	}
}

func TestNewGateRejectsMissingWorkspace(t *testing.T) {
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := newRunGrant(t, authority.NewGovernor(), run, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authority.NewGate(grant, fileRegistry("read_file"), filepath.Join(t.TempDir(), "missing"), nil); err == nil {
		t.Fatal("NewGate accepted a missing execution workspace")
	}
}

func TestGateAsksOnlyAfterAuthorityAllowsTheExactAction(t *testing.T) {
	root := t.TempDir()
	run := newRun(t, "authority-1", root)
	policy := permission.New("ask", nil, nil, nil)
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities: []authority.Capability{
			authority.WriteOrDelete, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess,
		},
		ToolPolicy: &policy,
	})
	if err != nil {
		t.Fatal(err)
	}
	approver := &recordingActionApprover{allow: true}
	gate, err := authority.NewGate(grant, fileRegistry("write_file"), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	gate.SetApprover(approver)
	allowed, reason, err := gate.Check(context.Background(), "write_file", json.RawMessage(`{"path":"result.txt"}`), false)
	if err != nil || !allowed || reason != "" {
		t.Fatalf("approved action = %v, %q, %v", allowed, reason, err)
	}
	if approver.calls != 1 || approver.request.ToolName != "write_file" || approver.request.Path != filepath.Join(root, "result.txt") {
		t.Fatalf("approval request = calls %d, %+v", approver.calls, approver.request)
	}
}

func TestGateNeverAsksUserToOverrideDenyOrMissingCapability(t *testing.T) {
	for _, test := range []struct {
		name   string
		policy permission.Policy
		caps   []authority.Capability
	}{
		{name: "explicit deny", policy: permission.New("ask", nil, nil, []string{"write_file"}), caps: []authority.Capability{authority.WriteOrDelete}},
		{name: "missing capability", policy: permission.New("ask", nil, nil, nil)},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			run := newRun(t, "authority-1", root)
			grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
				Capabilities: test.caps, ToolPolicy: &test.policy,
			})
			if err != nil {
				t.Fatal(err)
			}
			approver := &recordingActionApprover{allow: true}
			gate, err := authority.NewGate(grant, fileRegistry("write_file"), root, nil)
			if err != nil {
				t.Fatal(err)
			}
			gate.SetApprover(approver)
			allowed, _, err := gate.Check(context.Background(), "write_file", json.RawMessage(`{"path":"result.txt"}`), false)
			if err != nil || allowed {
				t.Fatalf("protected action allowed=%v err=%v", allowed, err)
			}
			if approver.calls != 0 {
				t.Fatalf("protected action asked the user %d times", approver.calls)
			}
		})
	}
}
