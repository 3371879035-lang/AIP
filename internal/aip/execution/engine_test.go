package execution_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/execution"
	"reasonix/internal/provider"
)

func TestNewEngineRejectsMissingProvider(t *testing.T) {
	if _, err := execution.NewEngine(nil); err == nil {
		t.Fatal("NewEngine accepted a missing provider")
	}
}

func TestEngineDirectlyComposesFileCapabilities(t *testing.T) {
	request, _ := newRequest(t)
	path := filepath.Join(request.Workspace, "config.json")
	if err := os.WriteFile(path, []byte(`{"enabled":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("aip-execution",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "read-1", Name: "read_file", Arguments: `{"path":"config.json"}`,
		}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-1", Name: "write_file",
			Arguments: `{"path":"config.json","content":"{\"enabled\":true}"}`,
		}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := execution.ValidateResult(request, result); err != nil {
		t.Fatalf("ValidateResult: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != `{"enabled":true}` {
		t.Fatalf("candidate = %q, %v", data, err)
	}
	requests := model.Requests()
	if len(requests) != 3 {
		t.Fatalf("provider requests = %d, want 3", len(requests))
	}
	var names []string
	for _, schema := range requests[0].Tools {
		names = append(names, schema.Name)
	}
	if want := []string{"edit_file", "read_file", "write_file"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	for _, request := range requests {
		for _, message := range request.Messages {
			prompt := strings.ToLower(message.Content)
			for _, forbidden := range []string{"python", "node.js", "golang", "powershell", "reasonix runtime"} {
				if strings.Contains(prompt, forbidden) {
					t.Fatalf("generic execution prompt prescribed %q: %q", forbidden, message.Content)
				}
			}
		}
	}
}
