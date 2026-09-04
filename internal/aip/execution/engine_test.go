package execution_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestEngineReturnsProviderFailureAsExecutionFact(t *testing.T) {
	request, _ := newRequest(t)
	engine, err := execution.NewEngine(testutil.NewMock("aip-execution",
		testutil.ErrorTurn(errors.New("provider unavailable")),
	))
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatalf("Execute returned product-level error: %v", err)
	}
	if err := execution.ValidateResult(request, result); err != nil {
		t.Fatalf("ValidateResult: %v", err)
	}
	if len(result.Facts) != 1 || result.Facts[0].Kind != execution.FactExecutionError ||
		result.Facts[0].ExecutionFailure == nil || result.Facts[0].ExecutionFailure.Message != "provider unavailable" {
		t.Fatalf("execution facts = %+v", result.Facts)
	}
}

func TestNewEngineRejectsMissingProvider(t *testing.T) {
	if _, err := execution.NewEngine(nil); err == nil {
		t.Fatal("NewEngine accepted a missing provider")
	}
}

func TestEngineDeniedWriteReportsRequestWithoutWideningAuthority(t *testing.T) {
	request, grant := newRequest(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	model := testutil.NewMock("aip-execution",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-1", Name: "write_file",
			Arguments: `{"path":` + quoteJSON(t, outside) + `,"content":"forbidden"}`,
		}}},
		testutil.Turn{Text: "write unavailable"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("outside path was written: %v", err)
	}
	if grant.AllowsWritePath(outside) || request.Authority.AllowsWritePath(outside) {
		t.Fatal("execution widened Authority")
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
		t.Fatalf("capability requests=%d changes=%d facts=%+v", requests, changes, result.Facts)
	}
}

func newRequest(t *testing.T) (execution.Request, authority.Grant) {
	t.Helper()
	workGovernor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := workGovernor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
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
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:       []string{candidate},
		DisclosureRoots: []string{candidate},
	})
	if err != nil {
		t.Fatal(err)
	}
	return execution.Request{
		RunID: run.ID(), AttemptID: attempt.ID(), Workspace: candidate,
		Contract: contract, Authority: grant,
	}, grant
}

func quoteJSON(t *testing.T, value string) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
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

func TestExecutionPromptExposesOnlyModelDisclosableInputs(t *testing.T) {
	root := t.TempDir()
	disclosedPath := filepath.Join(root, "disclosed.txt")
	localOnlyPath := filepath.Join(root, "local-only.txt")
	for _, path := range []string{disclosedPath, localOnlyPath} {
		if err := os.WriteFile(path, []byte(filepath.Base(path)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{
		{Path: disclosedPath, DisplayName: "Disclosed"},
		{Path: localOnlyPath, DisplayName: "Local only"},
	})
	if err != nil {
		t.Fatal(err)
	}
	workGovernor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := workGovernor.NewTaskContractRevisionWithInputs("run-1", 1, work.ContractDraft{
		Goal: "use supplied inputs", ObservableResults: []string{"result exists"},
	}, inputs, createdAt)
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
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:       []string{candidate},
		ReadFiles:       []string{disclosedPath, localOnlyPath},
		DisclosureRoots: []string{candidate},
		DisclosureFiles: []string{disclosedPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("input-prompt", testutil.Turn{Text: "done"})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	_, err = engine.Execute(context.Background(), execution.Request{
		RunID: run.ID(), AttemptID: attempt.ID(), Workspace: candidate, Contract: contract, Authority: grant,
	})
	if err != nil {
		t.Fatal(err)
	}
	requests := model.Requests()
	if len(requests) != 1 {
		t.Fatalf("provider requests = %d", len(requests))
	}
	content := requests[0].Messages[0].Content
	if !strings.Contains(content, filepath.Base(disclosedPath)) || strings.Contains(content, filepath.Base(localOnlyPath)) || strings.Contains(content, "Local only") {
		t.Fatalf("input prompt disclosure = %q", content)
	}
}
