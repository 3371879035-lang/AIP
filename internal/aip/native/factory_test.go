package native

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/adapter"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/provider"
)

func TestWorkspaceRegistryUsesExactRootedWriteScope(t *testing.T) {
	root := t.TempDir()
	allowed := filepath.Join(root, "allowed.txt")
	if err := os.WriteFile(allowed, []byte("before"), 0o644); err != nil {
		t.Fatal(err)
	}

	factory := &Factory{ToolNames: []string{"write_file"}}
	policy := control.AIPPolicySpec{
		ReadPaths:  []string{"allowed.txt"},
		WritePaths: []string{"allowed.txt"},
	}
	if err := validateFactoryPolicy(root, control.AIPRoleBuilder, policy); err != nil {
		t.Fatal(err)
	}
	registry := factory.workspaceRegistry(root, policy, control.AIPRoleBuilder)
	writer, ok := registry.Get("write_file")
	if !ok {
		t.Fatal("write_file was not registered for builder")
	}

	args, _ := json.Marshal(map[string]string{"path": "allowed.txt", "content": "after"})
	if _, err := writer.Execute(context.Background(), args); err != nil {
		t.Fatalf("approved file write failed: %v", err)
	}
	if data, err := os.ReadFile(allowed); err != nil || string(data) != "after" {
		t.Fatalf("approved file content = %q, err = %v", data, err)
	}

	args, _ = json.Marshal(map[string]string{"path": "other.txt", "content": "denied"})
	if _, err := writer.Execute(context.Background(), args); err == nil {
		t.Fatal("out-of-scope file write was accepted")
	}
}

func TestFactoryPolicyRejectsBroadOrMismatchedAuthority(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		name   string
		role   control.AIPRole
		policy control.AIPPolicySpec
	}{
		{name: "builder without exact write scope", role: control.AIPRoleBuilder, policy: control.AIPPolicySpec{ReadPaths: []string{"a.go"}}},
		{name: "builder broad root", role: control.AIPRoleBuilder, policy: control.AIPPolicySpec{WritePaths: []string{"."}}},
		{name: "builder absolute root", role: control.AIPRoleBuilder, policy: control.AIPPolicySpec{WritePaths: []string{root}}},
		{name: "checker with write authority", role: control.AIPRoleChecker, policy: control.AIPPolicySpec{ReadPaths: []string{"a.go"}}},
		{name: "path escape", role: control.AIPRoleChecker, policy: control.AIPPolicySpec{ReadPaths: []string{"../secret"}, ReadOnly: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := validateFactoryPolicy(root, test.role, test.policy); err == nil {
				t.Fatal("unsafe factory policy was accepted")
			}
		})
	}
}

func TestFactoryPolicyAcceptsAuthorityRootsOnlyInRootFields(t *testing.T) {
	root := t.TempDir()
	policy := control.AIPPolicySpec{ReadRoots: []string{"."}, WriteRoots: []string{"src"}, CreateRoots: []string{"src"}}
	if err := validateFactoryPolicy(root, control.AIPRoleBuilder, policy); err != nil {
		t.Fatalf("directory authority root should be valid: %v", err)
	}
	if got := rootedPolicyRoots(root, []string{"."}); len(got) != 1 || got[0] != filepath.Clean(root) {
		t.Fatalf("rooted root = %#v, want workspace root", got)
	}
}

func TestSpecCheckerIsAnInternalReadOnlyRole(t *testing.T) {
	if !isInternalAIPRole(control.AIPRoleSpecChecker) {
		t.Fatal("spec checker was omitted from the native internal-role boundary")
	}
	root := t.TempDir()
	path := filepath.Join(root, "source.go")
	if err := os.WriteFile(path, []byte("package source\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	factory := &Factory{ToolNames: []string{"read_file", "write_file"}}
	policy := control.AIPPolicySpec{ReadPaths: []string{"source.go"}, ReadOnly: true}
	if err := validateFactoryPolicy(root, control.AIPRoleSpecChecker, policy); err != nil {
		t.Fatal(err)
	}
	registry := factory.workspaceRegistry(root, policy, control.AIPRoleSpecChecker)
	if _, ok := registry.Get("read_file"); !ok {
		t.Fatal("spec checker lost approved read evidence")
	}
	if _, ok := registry.Get("write_file"); ok {
		t.Fatal("spec checker received a write tool")
	}
}

func TestPlannerAndReflectorAreTheOnlyResearchEnabledInternalRoles(t *testing.T) {
	if !isInternalAIPRole(control.AIPRoleReflector) {
		t.Fatal("reflector was omitted from the native internal-role boundary")
	}
	root := t.TempDir()
	factory := &Factory{ToolNames: []string{"read_file", "web_fetch", "write_file"}}
	policy := control.AIPPolicySpec{ReadPaths: []string{"source.go"}, ReadOnly: true, AllowResearch: true}
	if err := validateFactoryPolicy(root, control.AIPRoleReflector, policy); err != nil {
		t.Fatal(err)
	}
	registry := factory.workspaceRegistry(root, policy, control.AIPRoleReflector)
	for _, name := range []string{"read_file", "web_fetch"} {
		if _, ok := registry.Get(name); !ok {
			t.Fatalf("reflector lost %q", name)
		}
	}
	if _, ok := registry.Get("write_file"); ok {
		t.Fatal("reflector received a write tool")
	}
	if err := validateFactoryPolicy(root, control.AIPRolePlanner, policy); err != nil {
		t.Fatalf("L2 planner lost read-only research authority: %v", err)
	}
	planner := factory.workspaceRegistry(root, policy, control.AIPRolePlanner)
	for _, name := range []string{"read_file", "web_fetch"} {
		if _, ok := planner.Get(name); !ok {
			t.Fatalf("planner lost %q", name)
		}
	}
	if _, ok := planner.Get("write_file"); ok {
		t.Fatal("planner received a write tool")
	}
	if err := validateFactoryPolicy(root, control.AIPRoleVerifier, policy); err == nil {
		t.Fatal("verifier received research authority")
	}
}

func TestAIPBuilderRegistryContainsOnlyFocusedWorkspaceTools(t *testing.T) {
	root := t.TempDir()
	factory := &Factory{ToolNames: []string{
		"read_file", "grep", "glob", "ls", "code_index",
		"edit_file", "multi_edit", "write_file",
		"todo_write", "complete_step", "bash", "delete_range",
	}}
	policy := control.AIPPolicySpec{
		ReadPaths:  []string{"source.go"},
		WritePaths: []string{"source.go"},
	}
	registry := factory.workspaceRegistry(root, policy, control.AIPRoleBuilder)

	for _, name := range []string{"read_file", "edit_file", "multi_edit", "write_file"} {
		if _, ok := registry.Get(name); !ok {
			t.Fatalf("builder lost focused tool %q", name)
		}
	}
	for _, name := range []string{"todo_write", "complete_step", "bash", "delete_range"} {
		if _, ok := registry.Get(name); ok {
			t.Fatalf("builder received interactive or broad tool %q", name)
		}
	}
}

func TestParentExecutionRegistryRetainsSandboxedExecutionWithoutMetaTools(t *testing.T) {
	root := t.TempDir()
	factory := &Factory{ToolNames: []string{
		"read_file", "grep", "glob", "ls", "code_index", "edit_file", "multi_edit", "write_file", "bash",
		"task", "web_search", "install_source", "remember", "ask",
	}}
	registry, err := factory.NewAIPExecutionRegistry(context.Background(), root, control.AIPPolicySpec{
		ReadPaths: []string{"app.go"}, WritePaths: []string{"app.go"}, AllowDynamicCommands: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"read_file", "edit_file", "multi_edit", "write_file", "bash"} {
		if _, ok := registry.Get(name); !ok {
			t.Fatalf("parent execution registry lost %q", name)
		}
	}
	for _, name := range []string{"task", "web_search", "install_source", "remember", "ask"} {
		if _, ok := registry.Get(name); ok {
			t.Fatalf("parent execution registry exposed meta capability %q", name)
		}
	}
}

func TestAIPReadOnlyRegistryExcludesWorkflowAndWriteTools(t *testing.T) {
	root := t.TempDir()
	factory := &Factory{ToolNames: []string{
		"read_file", "grep", "glob", "ls", "code_index",
		"write_file", "todo_write", "complete_step", "bash",
	}}
	policy := control.AIPPolicySpec{ReadPaths: []string{"source.go"}, ReadOnly: true}
	registry := factory.workspaceRegistry(root, policy, control.AIPRoleVerifier)

	if _, ok := registry.Get("read_file"); !ok {
		t.Fatal("read-only AIP role lost read_file")
	}
	for _, name := range []string{"write_file", "todo_write", "complete_step", "bash"} {
		if _, ok := registry.Get(name); ok {
			t.Fatalf("read-only AIP role received disallowed tool %q", name)
		}
	}
}

func TestCheckerRegistryHasNoWorkspaceTools(t *testing.T) {
	root := t.TempDir()
	factory := &Factory{ToolNames: []string{"read_file", "grep", "glob", "ls", "code_index", "write_file"}}
	policy := control.AIPPolicySpec{ReadPaths: []string{"source.go"}, ReadOnly: true}
	registry := factory.workspaceRegistry(root, policy, control.AIPRoleChecker)
	if registry.Len() != 0 {
		t.Fatalf("checker received workspace tools: %v", registry.Names())
	}
}

func TestNoToolsPolicyRemovesToolsFromStructuredRole(t *testing.T) {
	factory := &Factory{ToolNames: []string{"read_file", "grep", "write_file"}}
	registry := factory.workspaceRegistry(t.TempDir(), control.AIPPolicySpec{ReadOnly: true, NoTools: true}, control.AIPRoleAligner)
	if registry.Len() != 0 {
		t.Fatalf("no-tools structured role received tools: %v", registry.Names())
	}
}

func TestInternalAIPSystemPromptIsFocusedAndStable(t *testing.T) {
	for _, forbidden := range []string{"todo_write", "complete_step", "skills", "memory"} {
		if strings.Contains(strings.ToLower(internalAIPSystemPrompt), forbidden) {
			t.Fatalf("internal AIP prompt contains generic workflow instruction %q", forbidden)
		}
	}
	for _, required := range []string{"frozen role contract", "single final result", "do not claim verification"} {
		if !strings.Contains(strings.ToLower(internalAIPSystemPrompt), required) {
			t.Fatalf("internal AIP prompt is missing %q", required)
		}
	}
}

func TestFactoryInternalRoleDoesNotInjectParentTurnPreferences(t *testing.T) {
	root := t.TempDir()
	prov := testutil.NewMock("test", testutil.Turn{Text: `{"ok":true}`})
	factory := &Factory{Provider: prov}
	ctrl, err := factory.NewAIPController(context.Background(), root, adapter.ReasonixOptions{}, control.AIPRoleVerifier, control.AIPPolicySpec{ReadOnly: true}, event.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()

	const prompt = `Return one JSON object only. 请不要显示推理过程。`
	if err := ctrl.RunAIPReadOnlyTurn(context.Background(), prompt); err != nil {
		t.Fatal(err)
	}
	request := prov.LastRequest()
	if request == nil {
		t.Fatal("internal role did not call provider")
	}
	got := ""
	for i := len(request.Messages) - 1; i >= 0; i-- {
		if request.Messages[i].Role == provider.RoleUser {
			got = request.Messages[i].Content
			break
		}
	}
	if got != prompt {
		t.Fatalf("internal role prompt = %q, want exact contract %q", got, prompt)
	}
}

func TestAIPRoleMaxStepsGivesBuilderBoundedEditingRoom(t *testing.T) {
	if got := aipRoleMaxSteps(control.AIPRoleBuilder, 16, 12); got != 48 {
		t.Fatalf("builder max steps = %d, want 48", got)
	}
	if got := aipRoleMaxSteps(control.AIPRoleBuilder, 64, 12); got != 64 {
		t.Fatalf("explicit larger builder max steps = %d, want 64", got)
	}
	if got := aipRoleMaxSteps(control.AIPRoleVerifier, 16, 12); got != 16 {
		t.Fatalf("verifier max steps = %d, want 16", got)
	}
}

func TestAIPRoleReasoningByteLimitOnlyExpandsComplexCritic(t *testing.T) {
	if got := AIPRoleReasoningByteLimit(control.AIPRoleCritic); got != aipComplexCriticReasoningByteLimit {
		t.Fatalf("critic reasoning byte limit = %d, want %d", got, aipComplexCriticReasoningByteLimit)
	}
	for _, role := range []control.AIPRole{control.AIPRoleAligner, control.AIPRolePlanner, control.AIPRoleVerifier, control.AIPRoleBuilder, control.AIPRoleChecker, control.AIPRoleReflector} {
		if got := AIPRoleReasoningByteLimit(role); got != 0 {
			t.Fatalf("%s reasoning byte limit = %d, want default guard", role, got)
		}
	}
}
