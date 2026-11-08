package execution_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestSelectedToolsExecuteWithoutChangingTheAuthority(t *testing.T) {
	request, _ := newRequest(t)
	request.AdditionalInputs = func() ([]work.InputArtifact, error) { return nil, nil }
	if err := os.WriteFile(filepath.Join(request.Workspace, "visible.txt"), []byte("fact"), 0600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("selected-tools",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "list", Name: "ls", Arguments: `{"path":"."}`}}},
		testutil.Turn{Text: "listed"},
	)
	names := []string{"ls"}
	engine, err := execution.NewEngineWithTools(model, names)
	if err != nil {
		t.Fatal(err)
	}
	names[0] = "write_file"
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	requests := model.Requests()
	if len(requests) != 2 || len(requests[0].Tools) != 1 || requests[0].Tools[0].Name != "ls" {
		t.Fatal("selected tool catalog was not preserved")
	}
	found := false
	for _, message := range requests[1].Messages {
		if message.Role == provider.RoleTool && strings.Contains(message.Content, "visible.txt") {
			found = true
		}
	}
	if !found {
		t.Fatal("configured ls did not return the real workspace result")
	}
}

func TestSelectedToolStillCannotWriteOutsideGrant(t *testing.T) {
	request, grant := newRequest(t)
	outside := filepath.Join(t.TempDir(), "blocked.txt")
	model := testutil.NewMock("selected-writer",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":` + quoteJSON(t, outside) + `,"content":"forbidden"}`}}},
		testutil.Turn{Text: "blocked"},
	)
	engine, err := execution.NewEngineWithTools(model, []string{"write_file"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) || grant.AllowsWritePath(outside) {
		t.Fatal("tool selection widened authority")
	}
	denied := false
	for _, fact := range result.Facts {
		if fact.Kind == execution.FactCapabilityRequest {
			denied = true
		}
	}
	if !denied {
		t.Fatal("missing denied-action evidence")
	}
}

func TestEmptySelectionDisablesBuiltins(t *testing.T) {
	request, _ := newRequest(t)
	request.AdditionalInputs = func() ([]work.InputArtifact, error) { return nil, nil }
	model := testutil.NewMock("no-tools", testutil.Turn{Text: "no actions"})
	engine, err := execution.NewEngineWithTools(model, []string{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if len(model.Requests()[0].Tools) != 0 {
		t.Fatal("empty selection enabled tools")
	}
}

func TestToolSelectionRejectsUnavailableIntegrationBeforeModelCalls(t *testing.T) {
	for _, name := range []string{"unknown-tool", "todo_write", "connect_tool_source"} {
		model := testutil.NewMock("invalid")
		if _, err := execution.NewEngineWithTools(model, []string{name}); err == nil {
			t.Fatalf("accepted %q", name)
		}
		if len(model.Requests()) != 0 {
			t.Fatal("invalid catalog called the model")
		}
	}
}

func TestWorkerCannotInvokeDisabledBuiltin(t *testing.T) {
	request, _ := newRequest(t)
	target := filepath.Join(request.Workspace, "disabled.txt")
	model := testutil.NewMock("disabled-writer",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"disabled.txt","content":"forbidden"}`}}},
		testutil.Turn{Text: "stopped"},
	)
	engine, err := execution.NewEngineWithTools(model, []string{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("worker invoked a disabled tool")
	}
}
