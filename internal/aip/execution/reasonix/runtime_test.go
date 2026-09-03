package reasonix_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	reasonixruntime "reasonix/internal/aip/execution/reasonix"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestRuntimeUsesReasonixAsFileWorkerOnly(t *testing.T) {
	request := newRequest(t)
	configPath := filepath.Join(request.Workspace, "config", "app.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	original := "{\n  \"name\": \"sample\",\n  \"export\": {\"enabled\": false, \"directory\": \"draft\"},\n  \"retention_days\": 14\n}\n"
	updated := "{\n  \"name\": \"sample\",\n  \"export\": {\"enabled\": true, \"directory\": \"output\"},\n  \"retention_days\": 14\n}\n"
	if err := os.WriteFile(configPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	model := testutil.NewMock("reasonix-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "read-1", Name: "read_file", Arguments: `{"path":"config/app.json"}`,
		}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-1", Name: "write_file", Arguments: `{"path":"config/app.json","content":"{\n  \"name\": \"sample\",\n  \"export\": {\"enabled\": true, \"directory\": \"output\"},\n  \"retention_days\": 14\n}\n"}`,
		}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	runtime := reasonixruntime.New(model)
	result, err := runtime.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := execution.ValidateResult(request, result); err != nil {
		t.Fatalf("ValidateResult: %v", err)
	}
	if result.CandidateRoot != request.Workspace || result.WorkerMessage != "candidate prepared" {
		t.Fatalf("result = %+v", result)
	}
	data, err := os.ReadFile(configPath)
	if err != nil || string(data) != updated {
		t.Fatalf("candidate config = %q, %v", data, err)
	}

	requests := model.Requests()
	if len(requests) != 3 {
		t.Fatalf("provider requests = %d, want 3", len(requests))
	}
	var toolNames []string
	for _, schema := range requests[0].Tools {
		toolNames = append(toolNames, schema.Name)
	}
	if want := []string{"edit_file", "read_file", "write_file"}; !reflect.DeepEqual(toolNames, want) {
		t.Fatalf("worker tools = %v, want %v", toolNames, want)
	}
	for _, forbidden := range []string{"bash", "web_fetch", "mcp__", "task", "complete_step", "todo_write"} {
		for _, name := range toolNames {
			if strings.Contains(name, forbidden) {
				t.Fatalf("worker received forbidden Reasonix surface %q", name)
			}
		}
	}

	var actions, results, changes, messages int
	for _, fact := range result.Facts {
		switch fact.Kind {
		case execution.FactToolAction:
			actions++
		case execution.FactToolResult:
			results++
		case execution.FactFileChange:
			changes++
		case execution.FactWorkerMessage:
			messages++
		}
	}
	if actions != 2 || results != 2 || changes != 1 || messages != 1 {
		t.Fatalf("fact counts: action=%d result=%d change=%d message=%d; facts=%+v", actions, results, changes, messages, result.Facts)
	}

	for _, request := range requests {
		for _, message := range request.Messages {
			prompt := strings.ToLower(message.Content)
			for _, forbidden := range []string{"python", "node.js", "golang", "powershell", "completed status", "declare completion"} {
				if strings.Contains(prompt, forbidden) {
					t.Fatalf("generic worker prompt prescribed %q: %q", forbidden, message.Content)
				}
			}
		}
	}
}

func TestRuntimeDeniedWriteReportsRequestWithoutWideningAuthority(t *testing.T) {
	request := newRequest(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	before, err := json.Marshal(request.Authority)
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("reasonix-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-1", Name: "write_file", Arguments: `{"path":"` + filepath.ToSlash(outside) + `","content":"forbidden"}`,
		}}},
		testutil.Turn{Text: "write was unavailable"},
	)
	result, err := reasonixruntime.New(model).Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := execution.ValidateResult(request, result); err != nil {
		t.Fatalf("ValidateResult: %v", err)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("outside path was written: %v", err)
	}
	after, err := json.Marshal(request.Authority)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("Worker capability request mutated Authority")
	}
	var requests, changes int
	for _, fact := range result.Facts {
		if fact.Kind == execution.FactCapabilityRequest {
			requests++
		}
		if fact.Kind == execution.FactFileChange {
			changes++
		}
	}
	if requests != 1 || changes != 0 {
		t.Fatalf("capability requests=%d file changes=%d; facts=%+v", requests, changes, result.Facts)
	}
}

func newRequest(t *testing.T) execution.Request {
	t.Helper()
	workGovernor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := workGovernor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
		Goal:              "enable export in the application configuration",
		ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	candidate := t.TempDir()
	run, err := workGovernor.NewRun(work.NewRunParams{
		ID: "run-1", ContractRevision: contract, AuthorityGrantID: "authority-1",
		CandidateWorkspaceRoot: candidate, CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := workGovernor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authority.NewGovernor().NewFirstSliceGrant("authority-1", run, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return execution.Request{
		RunID: run.ID(), AttemptID: attempt.ID(), Workspace: candidate,
		Contract: contract, Authority: grant,
	}
}
