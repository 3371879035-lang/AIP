package toolset_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/toolset"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

func TestAssemblyRejectsImplicitWorkspaceAndUnknownToolsAtomically(t *testing.T) {
	for _, tc := range []struct {
		workspace builtin.Workspace
		names     []string
	}{
		{builtin.Workspace{}, []string{"read_file"}},
		{builtin.Workspace{Dir: t.TempDir()}, []string{"read_file", "unknown-tool"}},
	} {
		reg := tool.NewRegistry()
		if err := toolset.AddBuiltins(reg, tc.workspace, tc.names); err == nil || len(reg.Names()) != 0 {
			t.Fatal("invalid assembly populated the registry")
		}
	}
}

func TestExplicitEmptySelectionDoesNotEnableAllTools(t *testing.T) {
	reg := tool.NewRegistry()
	if err := toolset.AddBuiltins(reg, builtin.Workspace{Dir: t.TempDir()}, []string{}); err != nil {
		t.Fatal(err)
	}
	if len(reg.Names()) != 0 {
		t.Fatal("empty selection enabled tools")
	}
}

func TestRelativeWorkspaceIsBoundAtComposition(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("project", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("project", "input.txt"), []byte("bound"), 0600); err != nil {
		t.Fatal(err)
	}
	reg := tool.NewRegistry()
	if err := toolset.AddBuiltins(reg, builtin.Workspace{Dir: "project"}, []string{"read_file"}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	reader, _ := reg.Get("read_file")
	result, err := reader.Execute(context.Background(), json.RawMessage(`{"path":"input.txt"}`))
	if err != nil || !strings.Contains(result, "bound") {
		t.Fatalf("relative workspace not bound: %s, %v", result, err)
	}
}

func TestWorkspaceRegistriesUseIndependentRoots(t *testing.T) {
	type bound struct {
		content  string
		registry *tool.Registry
	}
	var workspaces []bound
	for _, content := range []string{"first", "second"} {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "input.txt"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		reg := tool.NewRegistry()
		if err := toolset.AddBuiltins(reg, builtin.Workspace{Dir: root}, []string{"read_file"}); err != nil {
			t.Fatal(err)
		}
		workspaces = append(workspaces, bound{content, reg})
	}
	for _, workspace := range workspaces {
		t.Run(workspace.content, func(t *testing.T) {
			t.Parallel()
			reader, ok := workspace.registry.Get("read_file")
			if !ok {
				t.Fatal("read_file is missing")
			}
			result, err := reader.Execute(context.Background(), json.RawMessage(`{"path":"input.txt"}`))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(result, workspace.content) {
				t.Fatalf("wrong workspace result: %+v", result)
			}
		})
	}
}
