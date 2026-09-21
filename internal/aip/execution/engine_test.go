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
	"reasonix/internal/event"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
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
		result.Facts[0].ExecutionFailure == nil || result.Facts[0].ExecutionFailure.Message != "provider unavailable" ||
		!result.Facts[0].ExecutionFailure.BeforeWork {
		t.Fatalf("execution facts = %+v", result.Facts)
	}
}

func TestEngineStreamsLowLevelFactsToHostSuppliedSink(t *testing.T) {
	request, _ := newRequest(t)
	model := testutil.NewMock("aip-execution",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-1", Name: "write_file", Arguments: `{"path":"result.txt","content":"done"}`,
		}}},
		testutil.Turn{Text: "candidate ready"},
	)
	var events []event.Event
	request.Sink = event.FuncSink(func(item event.Event) {
		events = append(events, item)
	})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	var dispatch, result bool
	for _, item := range events {
		dispatch = dispatch || item.Kind == event.ToolDispatch
		result = result || item.Kind == event.ToolResult
	}
	if !dispatch || !result {
		t.Fatalf("streamed events = %+v", events)
	}
}

func TestNewEngineRejectsMissingProvider(t *testing.T) {
	if _, err := execution.NewEngine(nil); err == nil {
		t.Fatal("NewEngine accepted a missing provider")
	}
}

func TestDefaultEngineIncludesMatureReadDiscoveryCapability(t *testing.T) {
	request, _ := newRequest(t)
	model := testutil.NewMock("aip-execution", testutil.Turn{Text: "inspected"})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	last := model.LastRequest()
	if last == nil {
		t.Fatal("provider received no request")
	}
	got := make(map[string]bool, len(last.Tools))
	for _, schema := range last.Tools {
		got[schema.Name] = true
	}
	for _, name := range []string{"read_file", "ls"} {
		if !got[name] {
			t.Fatalf("default tools omit %q: %+v", name, got)
		}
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
	return newRequestWithCapabilities(t)
}

func newRequestWithCapabilities(t *testing.T, extra ...authority.Capability) (execution.Request, authority.Grant) {
	return newRequestWithPolicy(t, nil, extra...)
}

func newRequestWithPolicy(t *testing.T, policy *permission.Policy, extra ...authority.Capability) (execution.Request, authority.Grant) {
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
	capabilities := []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete}
	capabilities = append(capabilities, extra...)
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		ToolPolicy:      policy,
		Capabilities:    capabilities,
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
	if want := []string{"bash", "edit_file", "ls", "read_file", "write_file"}; !reflect.DeepEqual(names, want) {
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

func TestEngineAdvertisesTerminalAsAIPExecutionCapability(t *testing.T) {
	request, _ := newRequest(t)
	model := testutil.NewMock("aip-terminal-advertisement", testutil.Turn{Text: "no command requested"})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	requests := model.Requests()
	if len(requests) != 1 {
		t.Fatalf("provider requests = %d, want 1", len(requests))
	}
	var terminalCount int
	for _, schema := range requests[0].Tools {
		if schema.Name == "bash" {
			terminalCount++
		}
	}
	if terminalCount != 1 {
		t.Fatalf("AIP Execution Engine terminal count = %d, tools = %+v", terminalCount, requests[0].Tools)
	}
}

func TestEngineRunsForegroundTerminalUnderExplicitAIPAuthority(t *testing.T) {
	extra := []authority.Capability{authority.ExecuteLocalProcess}
	wantEnforcement := "sandbox"
	wantNetwork := "blocked"
	if !sandbox.Available() {
		extra = append(extra, authority.UnconfinedHostProcess)
		wantEnforcement = "host"
		wantNetwork = "uncontrolled"
	}
	request, _ := newRequestWithCapabilities(t, extra...)
	model := testutil.NewMock("aip-terminal",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "shell-1", Name: "bash", Arguments: `{"command":"echo terminal-ok"}`}}},
		testutil.Turn{Text: "terminal observed"},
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
		t.Fatal(err)
	}
	var boundary *execution.ProcessBoundary
	var output string
	for _, fact := range result.Facts {
		if fact.ProcessBoundary != nil {
			boundary = fact.ProcessBoundary
		}
		if fact.ToolResult != nil && fact.ToolResult.ToolName == "bash" {
			output = fact.ToolResult.Output
		}
	}
	if !strings.Contains(output, "terminal-ok") {
		t.Fatalf("terminal output = %q, facts = %+v", output, result.Facts)
	}
	if boundary == nil || boundary.Command != "echo terminal-ok" ||
		boundary.Enforcement != wantEnforcement || boundary.Network != wantNetwork {
		t.Fatalf("process boundary = %+v", boundary)
	}
	if wantEnforcement == "host" && len(boundary.WriteRoots) != 0 {
		t.Fatalf("unconfined process claimed write-root enforcement: %+v", boundary)
	}
}

func TestEngineRedactsCredentialsAtAIPFactBoundary(t *testing.T) {
	const secret = "sk-real-secret-value-123456"
	extra := []authority.Capability{authority.ExecuteLocalProcess}
	if !sandbox.Available() {
		extra = append(extra, authority.UnconfinedHostProcess)
	}
	request, _ := newRequestWithCapabilities(t, extra...)
	model := testutil.NewMock("aip-terminal-redaction",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "shell-1", Name: "bash",
			Arguments: `{"command":"echo DEEPSEEK_API_KEY=` + secret + `"}`,
		}}},
		testutil.Turn{Text: "observed DEEPSEEK_API_KEY=" + secret},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), secret) {
		t.Fatalf("AIP execution result leaked a credential: %s", encoded)
	}
	if !strings.Contains(string(encoded), "DEEPSEEK_API_KEY=") || !strings.Contains(string(encoded), "****") {
		t.Fatalf("AIP execution result did not retain masked diagnostic context: %s", encoded)
	}
	requests := model.Requests()
	if len(requests) < 2 || !strings.Contains(requests[1].Messages[len(requests[1].Messages)-1].Content, secret) {
		t.Fatal("execution context did not receive the original tool result")
	}
}

func TestEngineDeniedTerminalDoesNotClaimAProcessStarted(t *testing.T) {
	request, _ := newRequest(t)
	model := testutil.NewMock("aip-terminal-denied",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "shell-1", Name: "bash", Arguments: `{"command":"echo must-not-run"}`}}},
		testutil.Turn{Text: "process unavailable"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	var requests, boundaries int
	for _, fact := range result.Facts {
		if fact.CapabilityRequest != nil && fact.CapabilityRequest.ToolName == "bash" {
			requests++
		}
		if fact.ProcessBoundary != nil {
			boundaries++
		}
	}
	if requests != 1 || boundaries != 0 {
		t.Fatalf("capability requests=%d process boundaries=%d facts=%+v", requests, boundaries, result.Facts)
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

func TestEngineComposesArtifactInspectionBehindExactAuthority(t *testing.T) {
	root := t.TempDir()
	inputPath := filepath.Join(root, "brief.txt")
	siblingPath := filepath.Join(root, "private.txt")
	for path, content := range map[string]string{inputPath: "authorized brief", siblingPath: "private sibling"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: inputPath, MediaType: "text/plain"}})
	if err != nil {
		t.Fatal(err)
	}
	governor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := governor.NewTaskContractRevisionWithInputs("run-1", 1, work.ContractDraft{
		Goal: "use the brief", ObservableResults: []string{"result exists"},
	}, inputs, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	candidate := t.TempDir()
	run, err := governor.NewRun(work.NewRunParams{ID: "run-1", ContractRevision: contract,
		AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: candidate, CreatedAt: createdAt})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := governor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:    []string{candidate}, ReadFiles: []string{inputPath},
		DisclosureRoots: []string{candidate}, DisclosureFiles: []string{inputPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("artifact-execution",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspect-1", Name: "inspect_artifact", Arguments: `{"path":` + quoteJSON(t, inputPath) + `}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspect-2", Name: "inspect_artifact", Arguments: `{"path":` + quoteJSON(t, siblingPath) + `}`}}},
		testutil.Turn{Text: "done"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), execution.Request{RunID: run.ID(), AttemptID: attempt.ID(),
		Workspace: candidate, Contract: contract, Authority: grant})
	if err != nil {
		t.Fatal(err)
	}
	requests := model.Requests()
	if len(requests) != 3 || !strings.Contains(requests[1].Messages[len(requests[1].Messages)-1].Content, "authorized brief") {
		t.Fatalf("provider requests=%+v", requests)
	}
	var denied bool
	for _, fact := range result.Facts {
		if fact.CapabilityRequest != nil && fact.CapabilityRequest.ToolName == "inspect_artifact" && fact.CapabilityRequest.Path == siblingPath {
			denied = true
		}
	}
	if !denied {
		t.Fatalf("sibling inspection was not denied: %+v", result.Facts)
	}
}

func TestEngineCarriesArtifactImagesInTheExistingProviderChannel(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "diagram.png")
	if err := os.WriteFile(imagePath, []byte("\x89PNG\r\n\x1a\nfixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: imagePath, MediaType: "image/png"}})
	if err != nil {
		t.Fatal(err)
	}
	governor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := governor.NewTaskContractRevisionWithInputs("run-1", 1, work.ContractDraft{
		Goal: "inspect the diagram", ObservableResults: []string{"diagram is considered"},
	}, inputs, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	candidate := t.TempDir()
	run, err := governor.NewRun(work.NewRunParams{ID: "run-1", ContractRevision: contract,
		AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: candidate, CreatedAt: createdAt})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := governor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:    []string{candidate}, ReadFiles: []string{imagePath},
		DisclosureRoots: []string{candidate}, DisclosureFiles: []string{imagePath},
	})
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("image-input",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspect-image", Name: "inspect_artifact", Arguments: `{"path":` + quoteJSON(t, imagePath) + `}`}}},
		testutil.Turn{Text: "image considered"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(context.Background(), execution.Request{RunID: run.ID(), AttemptID: attempt.ID(),
		Workspace: candidate, Contract: contract, Authority: grant}); err != nil {
		t.Fatal(err)
	}
	requests := model.Requests()
	if len(requests) != 2 {
		t.Fatalf("provider requests = %d", len(requests))
	}
	toolMessage := requests[1].Messages[len(requests[1].Messages)-1]
	if toolMessage.Role != provider.RoleTool || len(toolMessage.Images) != 1 ||
		!strings.HasPrefix(toolMessage.Images[0], "data:image/png;base64,") {
		t.Fatalf("image tool message = %+v", toolMessage)
	}
}
