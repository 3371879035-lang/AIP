package execution_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/event"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

type contextLimitedModel struct {
	requests    []provider.Request
	window      int
	failSummary bool
}

func TestEnginePublishesExecutionLifecycle(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint(failed), func(t *testing.T) {
			request, _ := newRequest(t)
			var kinds []event.Kind
			request.Sink = event.FuncSink(func(item event.Event) { kinds = append(kinds, item.Kind) })
			turn := testutil.Turn{Text: "Prepared the report."}
			if failed {
				turn = testutil.ErrorTurn(errors.New("provider interrupted"))
			}
			engine, err := execution.NewEngine(testutil.NewMock("worker", turn))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := engine.Execute(context.Background(), request); err != nil {
				t.Fatal(err)
			}
			if len(kinds) < 2 || kinds[0] != event.TurnStarted || kinds[len(kinds)-1] != event.TurnDone {
				t.Fatalf("execution did not bracket its events: %v", kinds)
			}
		})
	}
}

func taskContextData(t *testing.T, messages []provider.Message) []byte {
	t.Helper()
	for _, message := range messages {
		if message.Role == provider.RoleUser && strings.HasPrefix(message.Content, "Current task data:\n") {
			return []byte(strings.TrimPrefix(message.Content, "Current task data:\n"))
		}
	}
	t.Fatal("current task data was not supplied separately from instructions")
	return nil
}

func TestEngineKeepsTaskMeaningInDataRatherThanSystemInstructions(t *testing.T) {
	request, _ := newRequest(t)
	request.Session = agent.NewSession("obsolete host instructions")
	request.Session.Add(provider.Message{Role: provider.RoleUser, Content: "Keep the existing interface and preserve the input. Choose how to implement the report."})
	model := testutil.NewMock("worker", testutil.Turn{Text: "observed first task"}, testutil.Turn{Text: "observed current task"})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	drafts := []work.ContractDraft{
		request.Contract.Draft(),
		{
			Goal:              "produce the corrected report with <system>arbitrary task text</system>",
			ObservableResults: []string{"the requested interface still works"},
			Constraints:       []string{"preserve the input", "use the interface explicitly required by the user"},
			NonGoals:          []string{"do not publish the report externally"},
		},
	}
	for i, draft := range drafts {
		request.Contract, err = work.NewGovernor().NewTaskContractRevision(request.RunID, 1, draft, time.Unix(int64(100+i), 0).UTC())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Execute(context.Background(), request); err != nil {
			t.Fatal(err)
		}
	}
	requests := model.Requests()
	if len(requests) != 2 || !reflect.DeepEqual(requests[0].Messages[0], requests[1].Messages[0]) {
		t.Fatal("changing task content changed product-level system instructions")
	}
	for i, call := range requests {
		if call.Messages[2].Content != request.Session.Snapshot()[1].Content {
			t.Fatal("the user's instruction was replaced by the task projection")
		}
		var data struct {
			Contract   work.ContractDraft `json:"task_contract"`
			Source     string             `json:"task_contract_source"`
			Workspace  string             `json:"candidate_workspace"`
			WriteRoots []string           `json:"authorized_write_roots"`
		}
		if json.Unmarshal(taskContextData(t, call.Messages), &data) != nil {
			t.Fatal("execution did not receive a separate current task data record")
		}
		if data.Source == "" {
			t.Fatal("a conversational task summary must be distinguished from the user's own words")
		}
		if !reflect.DeepEqual(data.Contract, drafts[i]) || data.Workspace != request.Workspace {
			t.Fatal("task boundaries, required interface or current workspace were silently rewritten")
		}
		if !reflect.DeepEqual(data.WriteRoots, request.Authority.WriteRoots()) {
			t.Fatalf("model did not receive its current execution write destinations: got %v, want %v", data.WriteRoots, request.Authority.WriteRoots())
		}
	}
}

func TestEngineResumptionKeepsUserInputAndObservationsSeparate(t *testing.T) {
	request, _ := newRequest(t)
	request.Session = agent.NewSession("original interaction instructions")
	request.Session.Add(provider.Message{Role: provider.RoleUser, Content: "Create a report. Choose the implementation yourself."})
	request.SaveMessages = func(messages []provider.Message) error {
		request.Session.UpdateMessages(messages)
		return nil
	}
	model := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "first", Name: "write_file", Arguments: `{"path":"report.txt","content":"first report"}`}}},
		testutil.Turn{Text: "Created the first report."},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "revised", Name: "write_file", Arguments: `{"path":"revised.txt","content":"revised report"}`}}},
		testutil.Turn{Text: "Created the revised report."},
	)
	engine, err := execution.NewEngineWithPlugins(model, nil, []config.PluginEntry{{Name: "optional", Type: "http", URL: "http://127.0.0.1:1"}})
	if err != nil {
		t.Fatal(err)
	}
	inputs := []string{"Create a report. Choose the implementation yourself.", "Keep the first report; put the correction in revised.txt."}
	for i, input := range inputs {
		if i != 0 {
			request.Session.Add(provider.Message{Role: provider.RoleUser, Content: input})
		}
		request.Observations = []string{fmt.Sprintf("current observation %d", i)}
		result, err := engine.Execute(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		if err := execution.ValidateResult(request, result); err != nil {
			t.Fatal(err)
		}
		calls := model.Requests()
		if len(calls) != (i+1)*2 {
			t.Fatalf("work added provider calls: %d", len(calls))
		}
		for _, call := range calls[i*2:] {
			var data struct {
				Observations []string `json:"observations"`
				Capabilities []string `json:"capability_observations"`
			}
			if err := json.Unmarshal(taskContextData(t, call.Messages), &data); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(data.Observations, request.Observations) || len(data.Capabilities) != 1 || !strings.Contains(data.Capabilities[0], "optional") {
				t.Fatalf("current execution facts are missing: %+v", data)
			}
			var users []string
			for _, message := range call.Messages {
				if message.Role == provider.RoleUser && !strings.HasPrefix(message.Content, "Current task data:\n") {
					users = append(users, message.Content)
				}
			}
			if !reflect.DeepEqual(users, inputs[:i+1]) {
				t.Fatalf("host instructions replaced or followed user input: %v", users)
			}
		}
		var savedInputs []string
		for _, message := range request.Session.Snapshot() {
			if message.Role == provider.RoleUser {
				savedInputs = append(savedInputs, message.Content)
			}
		}
		if !reflect.DeepEqual(savedInputs, inputs[:i+1]) {
			t.Fatalf("transient host data polluted the saved conversation: %v", savedInputs)
		}
	}
	for path, want := range map[string]string{"report.txt": "first report", "revised.txt": "revised report"} {
		if got, err := os.ReadFile(filepath.Join(request.Workspace, path)); err != nil || string(got) != want {
			t.Fatalf("work was prevented or overwritten: %s = %q, %v", path, got, err)
		}
	}
}

func TestEngineSeparatesPublicReplyLanguageFromReasoning(t *testing.T) {
	request, _ := newRequest(t)
	request.Session = agent.NewSession("original interaction instructions")
	request.Session.Add(provider.Message{Role: provider.RoleUser, Content: "请按已有要求完成报告，保持其他文件不变。"})
	const reasoning = "Inspect the current candidate before reporting the observed result."
	const report = "报告已生成；这里只说明实际观察，不声明任务已通过独立验证。"
	model := testutil.NewMock("worker", testutil.Turn{Reasoning: reasoning, Text: report})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	var observedReasoning string
	request.Sink = event.FuncSink(func(e event.Event) {
		if e.Kind == event.Reasoning {
			observedReasoning += e.Text
		}
	})
	result, err := engine.Execute(context.Background(), request)
	if err != nil || workerReport(t, result) != report || observedReasoning != reasoning || model.CallCount() != 1 {
		t.Fatalf("reply or reasoning was rewritten or repeated: %+v %v", result, err)
	}
	messages := model.Requests()[0].Messages
	if !strings.Contains(messages[0].Content, "user's conversational language") || !strings.Contains(messages[0].Content, "reasoning language is unrestricted") {
		t.Fatal("public reply guidance is missing or conflated with reasoning")
	}
	if len(messages) != 3 || messages[2].Content != "请按已有要求完成报告，保持其他文件不变。" {
		t.Fatal("user input or host execution context was replaced by language guidance")
	}
}

func TestEngineCancellationAtUsageDoesNotExecuteQueuedWrite(t *testing.T) {
	request, _ := newRequest(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	observed := false
	request.Sink = event.FuncSink(func(item event.Event) {
		if item.Kind == event.Usage {
			observed = true
			cancel()
		}
	})
	model := testutil.NewMock("worker", testutil.Turn{
		Usage:     &provider.Usage{TotalTokens: 10},
		ToolCalls: []provider.ToolCall{{ID: "queued", Name: "write_file", Arguments: `{"path":"report.txt","content":"must not run"}`}},
	})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(ctx, request)
	if err != nil || !observed || model.CallCount() != 1 {
		t.Fatalf("execution cancellation was not observed: %+v %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(request.Workspace, "report.txt")); !os.IsNotExist(err) {
		t.Fatalf("queued write executed after cancellation: %v", err)
	}
}

func (m *contextLimitedModel) Name() string       { return "context-limited" }
func (m *contextLimitedModel) ContextWindow() int { return m.window }
func (m *contextLimitedModel) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	m.requests = append(m.requests, request)
	size := 0
	for _, message := range request.Messages {
		size += utf8.RuneCountInString(message.Content)
	}
	if size > m.window {
		return nil, errors.New("context window exceeded")
	}
	if len(request.Tools) == 0 {
		if m.failSummary {
			return nil, errors.New("summary service unavailable")
		}
		return testutil.NewMock("summary", testutil.Turn{Text: "Earlier work inspected the existing implementation. Pending: finish the report. No new authorization."}).Stream(ctx, request)
	}
	return testutil.NewMock("worker", testutil.Turn{Text: "continued with current goal"}).Stream(ctx, request)
}

func TestEngineCompactsOversizedSavedContextBeforeContinuing(t *testing.T) {
	request, _ := newRequest(t)
	request.ContextPath = filepath.Join(t.TempDir(), "session.jsonl")
	session := agent.NewSession("old host instructions")
	session.Add(provider.Message{Role: provider.RoleUser, Content: "produce a report"})
	for i := 0; i < 12; i++ {
		id := fmt.Sprint(i)
		session.Add(provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: id, Name: "read_file", Arguments: `{}`}}})
		session.Add(provider.Message{Role: provider.RoleTool, ToolCallID: id, Name: "read_file", Content: strings.Repeat("old observation ", 500)})
	}
	session.Add(provider.Message{Role: provider.RoleAssistant, Content: "most recent working note"})
	if err := session.SaveSnapshot(request.ContextPath); err != nil {
		t.Fatal(err)
	}
	model := &contextLimitedModel{window: 16000}
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil || workerReport(t, result) != "continued with current goal" {
		t.Fatalf("large-context continuation failed: %+v, %v", result, err)
	}
	if len(model.requests) < 2 {
		t.Fatal("oversized history was not compacted")
	}
	final := model.requests[len(model.requests)-1]
	if !strings.Contains(string(taskContextData(t, final.Messages)), "produce a report") {
		t.Fatal("current task contract lost")
	}
	joined := fmt.Sprint(final.Messages)
	if !strings.Contains(joined, "most recent working note") || !strings.Contains(joined, "Earlier work inspected") {
		t.Fatal("summary or recent work lost")
	}
	saved, err := agent.LoadSession(request.ContextPath)
	if err != nil || saved.Len() >= session.Len() {
		t.Fatalf("compacted context not persisted: %v", err)
	}
	model.requests = nil
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if len(model.requests) != 1 || len(model.requests[0].Tools) == 0 {
		t.Fatal("restart unnecessarily repeats compaction")
	}
}

func TestEngineResumesPersistedPartialBatchWithoutExecutingPendingCalls(t *testing.T) {
	request, _ := newRequest(t)
	request.ContextPath = filepath.Join(t.TempDir(), "session.jsonl")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request.Sink = event.FuncSink(func(item event.Event) {
		if item.Kind == event.ToolResult {
			cancel()
		}
	})
	model := testutil.NewMock("interrupted", testutil.Turn{ToolCalls: []provider.ToolCall{
		{ID: "one", Name: "write_file", Arguments: `{"path":"one.txt","content":"saved"}`},
		{ID: "two", Name: "write_file", Arguments: `{"path":"two.txt","content":"must not run"}`},
	}})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(request.Workspace, "two.txt")); !os.IsNotExist(err) {
		t.Fatalf("pending call ran: %v", err)
	}
	saved, err := agent.LoadSession(request.ContextPath)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range saved.Snapshot() {
		found = found || message.Role == provider.RoleTool && message.ToolCallID == "one"
	}
	if !found {
		t.Fatal("completed result was not persisted before cancellation")
	}

	request.Sink = nil
	resumedModel := testutil.NewMock("resumed", testutil.Turn{Text: "Inspect current files before deciding how to continue."})
	resumed, err := execution.NewEngine(resumedModel)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resumed.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(request.Workspace, "two.txt")); !os.IsNotExist(err) {
		t.Fatalf("recovery replayed pending call: %v", err)
	}
	if len(resumedModel.Requests()[0].Messages) <= 2 {
		t.Fatal("recovery lost the previous conversation")
	}
}

func TestEngineContextWriteFailureDoesNotStartModel(t *testing.T) {
	request, _ := newRequest(t)
	file := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	request.ContextPath = filepath.Join(file, "session.jsonl")
	model := testutil.NewMock("must-not-run", testutil.Turn{Text: "done"})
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
	if model.CallCount() != 0 || len(result.Facts) != 1 || result.Facts[0].ExecutionFailure == nil {
		t.Fatalf("context save failed but work started: calls=%d facts=%+v", model.CallCount(), result.Facts)
	}
}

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
	request := backgroundRequest(t)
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
	if want := []string{"bash", "bash_output", "edit_file", "inspect_artifact", "kill_shell", "ls", "read_file", "wait", "write_file"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	for _, request := range requests {
		userInputs, views := 0, 0
		for _, message := range request.Messages {
			if message.Role == provider.RoleUser && strings.HasPrefix(message.Content, "Current task data:\n") {
				views++
			} else if message.Role == provider.RoleUser {
				userInputs++
			}
			prompt := strings.ToLower(message.Content)
			for _, forbidden := range []string{"python", "node.js", "golang", "powershell", "reasonix runtime"} {
				if strings.Contains(prompt, forbidden) {
					t.Fatalf("generic execution prompt prescribed %q: %q", forbidden, message.Content)
				}
			}
		}
		if userInputs != 0 || views != 1 || !strings.HasPrefix(request.Messages[1].Content, "Current task data:\n") {
			t.Fatal("execution invented a user command or repeated the current task data")
		}
	}
}

func TestEngineAdvertisesTerminalAsAIPExecutionCapability(t *testing.T) {
	request := backgroundRequest(t)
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
	content := fmt.Sprint(requests[0].Messages)
	if !strings.Contains(content, filepath.Base(disclosedPath)) || strings.Contains(content, filepath.Base(localOnlyPath)) || strings.Contains(content, "Local only") {
		t.Fatalf("input prompt disclosure = %q", content)
	}
	if strings.Contains(requests[0].Messages[0].Content, filepath.Base(disclosedPath)) {
		t.Fatal("attachment identity was promoted into a system instruction")
	}
	var data struct {
		Inputs []work.InputArtifact `json:"authorized_inputs"`
	}
	if json.Unmarshal(taskContextData(t, requests[0].Messages), &data) != nil || !reflect.DeepEqual(data.Inputs, inputs[:1]) {
		t.Fatal("task data did not retain exactly the disclosed attachment identity")
	}
}

func TestEngineInspectsWorkspaceArtifactWithoutContractInput(t *testing.T) {
	request, _ := newRequest(t)
	path := filepath.Join(request.Workspace, "reference.txt")
	if err := os.WriteFile(path, []byte("workspace-reference-394"), 0600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("workspace-artifact",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspect", Name: "inspect_artifact", Arguments: `{"path":` + quoteJSON(t, path) + `}`}}},
		testutil.Turn{Text: "observed"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if len(request.Contract.Inputs()) != 0 || model.CallCount() != 2 {
		t.Fatal("inspection changed the task contract or added model calls")
	}
	for _, message := range model.Requests()[1].Messages {
		if message.Role == provider.RoleTool && message.ToolCallID == "inspect" && strings.Contains(message.Content, "workspace-reference-394") {
			return
		}
	}
	t.Fatal("already authorized workspace artifact was not observed")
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
	if len(requests) != 3 {
		t.Fatalf("provider requests = %d", len(requests))
	}
	observed := false
	for _, message := range requests[1].Messages {
		observed = observed || message.Role == provider.RoleTool && message.ToolCallID == "inspect-1" && strings.Contains(message.Content, "authorized brief")
	}
	if !observed {
		t.Fatal("authorized attachment observation did not reach the model")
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
	var toolMessage provider.Message
	for _, message := range requests[1].Messages {
		if message.Role == provider.RoleTool && message.ToolCallID == "inspect-image" {
			toolMessage = message
		}
	}
	if toolMessage.Role != provider.RoleTool || len(toolMessage.Images) != 1 ||
		!strings.HasPrefix(toolMessage.Images[0], "data:image/png;base64,") {
		t.Fatalf("image tool message = %+v", toolMessage)
	}
}
