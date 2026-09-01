package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"reasonix/internal/agent"
	"reasonix/internal/aip/contract"
	"reasonix/internal/event"
	"reasonix/internal/memory"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

type aipTestRunner struct {
	calls atomic.Int32
	input string
}

type postAdmissionProbe struct{ calls atomic.Int32 }

func (*postAdmissionProbe) Name() string            { return "post_admission_probe" }
func (*postAdmissionProbe) Description() string     { return "test-only read probe" }
func (*postAdmissionProbe) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (p *postAdmissionProbe) Execute(context.Context, json.RawMessage) (string, error) {
	p.calls.Add(1)
	return "unexpected", nil
}
func (*postAdmissionProbe) ReadOnly() bool { return true }

func (r *aipTestRunner) Run(_ context.Context, input string) error {
	r.calls.Add(1)
	r.input = input
	return nil
}

type aipTestCoordinator struct {
	calls     atomic.Int32
	status    contract.AIPRunStatus
	workbench contract.AIPWorkbenchView
	request   AIPRunRequest
	run       func(context.Context) error
}

func (c *aipTestCoordinator) HandleTurn(ctx context.Context, turn AIPTurnRequest) (TurnReceipt, error) {
	c.calls.Add(1)
	c.request = turn.Run
	if turn.Run.RawInput != "fix the parser" && turn.Run.Mode != AIPModeGoal {
		if turn.RunConversation == nil {
			return TurnReceipt{TurnID: turn.TurnID, Disposition: TurnDispositionChat}, errors.New("missing conversation runtime")
		}
		err := turn.RunConversation(ctx)
		return TurnReceipt{TurnID: turn.TurnID, Disposition: TurnDispositionChat}, err
	}
	if turn.RunExecution == nil {
		return TurnReceipt{TurnID: turn.TurnID, Disposition: TurnDispositionExecute}, errors.New("missing execution runtime")
	}
	err := turn.RunExecution(ctx, turn.Run, func(ctx context.Context, _ AIPRunRequest) error {
		if c.run != nil {
			return c.run(ctx)
		}
		return nil
	})
	return TurnReceipt{TurnID: turn.TurnID, Disposition: TurnDispositionExecute, RunID: c.status.RunID, TerminalState: c.status.State}, err
}

func (c *aipTestCoordinator) Status() contract.AIPRunStatus { return c.status }

func (c *aipTestCoordinator) Workbench() contract.AIPWorkbenchView { return c.workbench }

func TestControllerRetainsCompletedAIPTurnReceiptForAudit(t *testing.T) {
	controller := &Controller{}
	claim, err := controller.beginAIPTurnClaim()
	if err != nil {
		t.Fatal(err)
	}
	want := TurnReceipt{TurnID: claim.TurnID, Disposition: TurnDispositionExplore}
	controller.endAIPTurnClaim(claim.TurnID, want)
	if got := controller.LastAIPTurnReceipt(); got != want {
		t.Fatalf("last AIP turn receipt = %+v, want %+v", got, want)
	}
}

func TestControllerBindsDurableRunIdentityToCrashMarker(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "parent.jsonl")
	session := agent.NewSession("system")
	if err := session.Save(path); err != nil {
		t.Fatal(err)
	}
	c := New(Options{SessionDir: dir, SessionPath: path, AIPHost: &aipTestCoordinator{}})
	claim, err := c.beginAIPTurnClaim()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.setAIPTurnDisposition(claim.TurnID, TurnDispositionExecute); err != nil {
		t.Fatal(err)
	}
	c.markInFlightTurn(0, true)
	if err := c.bindAIPRunID("run-durable-1"); err != nil {
		t.Fatal(err)
	}
	meta, ok, err := agent.LoadBranchMeta(path)
	if err != nil || !ok || meta.InFlightTurn == nil {
		t.Fatalf("load bound marker ok=%v err=%v meta=%+v", ok, err, meta)
	}
	if meta.InFlightTurn.RunID != "run-durable-1" {
		t.Fatalf("bound RunID = %q", meta.InFlightTurn.RunID)
	}
	if got := c.activeAIPTurnClaim().RunID; got != "run-durable-1" {
		t.Fatalf("active claim RunID = %q", got)
	}
}

func TestControllerUsesBlockedAIPRunAsResumeAuthority(t *testing.T) {
	coord := &aipTestCoordinator{
		status: contract.AIPRunStatus{RunID: "run-blocked-1", RunState: contract.RunStateBlocked},
		workbench: contract.AIPWorkbenchView{Available: true, Status: contract.AIPWorkbenchStatus{
			RunID: "run-blocked-1", RunState: string(contract.RunStateBlocked), ResumeRequired: true,
		}},
	}
	c := New(Options{AIPHost: coord, WorkspaceRoot: t.TempDir()})
	if !c.AIPResumeRequired() {
		t.Fatal("blocked AIP Run was not offered for explicit continuation")
	}
	if !c.ResumeAIP() {
		t.Fatal("blocked AIP Run was not admitted for continuation")
	}
	deadline := time.Now().Add(3 * time.Second)
	for coord.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if coord.request.ResumeRunID != "run-blocked-1" {
		t.Fatalf("resumed RunID = %q", coord.request.ResumeRunID)
	}
}

func TestProductGoalIsInteractionIntentNotLegacyExecutionAuthority(t *testing.T) {
	c := New(Options{AIPHost: &aipTestCoordinator{}})
	c.SetGoal("continue the research task")

	if got := c.goals.goalText(); got != "" {
		t.Fatalf("legacy Goal FSM received product intent %q", got)
	}
	if got := c.Goal(); got != "continue the research task" || c.GoalStatus() != GoalStatusRunning {
		t.Fatalf("product Goal profile = (%q,%q)", got, c.GoalStatus())
	}
	if got := c.newAIPRunRequest("continue", "continue", "", true).Mode; got != AIPModeGoal {
		t.Fatalf("AIP interaction mode = %q, want goal", got)
	}
	if c.ResumeGoal() {
		t.Fatal("Goal profile resumed without a paused AIP run")
	}
}

func TestControllerRoutesCodeActionToAIPOnce(t *testing.T) {
	runner := &aipTestRunner{}
	coord := &aipTestCoordinator{status: contract.AIPRunStatus{RunID: "run-1", State: contract.StateAligning}}
	c := New(Options{Runner: runner, AIPHost: coord, WorkspaceRoot: t.TempDir(), SessionPath: "session.jsonl"})

	if err := c.RunTurn(context.Background(), "fix the parser"); err != nil {
		t.Fatal(err)
	}
	if got := coord.calls.Load(); got != 1 {
		t.Fatalf("coordinator calls = %d, want 1", got)
	}
	if got := runner.calls.Load(); got != 0 {
		t.Fatalf("ordinary runner calls = %d, want 0", got)
	}
	if !coord.request.Interactive || coord.request.WorkspaceRoot == "" || coord.request.Ask == nil {
		t.Fatalf("incomplete AIP request: %+v", coord.request)
	}
	if coord.request.Runtime == nil {
		t.Fatal("AIP request omitted the task runtime port")
	}
	if got := c.AIPStatus(); got.RunID != "run-1" || got.State != contract.StateAligning {
		t.Fatalf("AIPStatus() = %+v", got)
	}
}

func TestControllerAIPTurnKeepsUserUnderstandingAndDeliveryInParentSession(t *testing.T) {
	coord := &aipTestCoordinator{}
	coord.run = func(ctx context.Context) error {
		if coord.request.PublishL1Message == nil {
			t.Fatal("AIP request omitted parent L1 message publisher")
		}
		coord.request.PublishL1Message(ctx, "我的理解：修复解析器且保持现有接口")
		coord.request.PublishL1Message(ctx, "已完成 L1 证据化交付")
		return nil
	}
	exec := agent.New(nil, nil, agent.NewSession("system"), agent.Options{}, event.Discard)
	dir := t.TempDir()
	c := New(Options{
		Runner:        &aipTestRunner{},
		Executor:      exec,
		AIPHost:       coord,
		WorkspaceRoot: dir,
		SessionDir:    dir,
		SessionPath:   filepath.Join(dir, "parent.jsonl"),
		Sink:          event.Discard,
	})
	if err := c.RunTurn(context.Background(), "fix the parser"); err != nil {
		t.Fatal(err)
	}
	if got := coord.request.SessionPath; got != filepath.Join(dir, "parent.jsonl") {
		t.Fatalf("AIP parent session = %q", got)
	}
	history := c.History()
	if len(history) < 3 {
		t.Fatalf("parent history = %#v, want user request, L1 understanding and delivery", history)
	}
	if history[len(history)-3].Role != provider.RoleUser || history[len(history)-3].Content != "fix the parser" {
		t.Fatalf("parent request = %#v", history[len(history)-3])
	}
	if history[len(history)-2].Role != provider.RoleAssistant || history[len(history)-2].Content != "我的理解：修复解析器且保持现有接口" {
		t.Fatalf("parent understanding = %#v", history[len(history)-2])
	}
	if history[len(history)-1].Role != provider.RoleAssistant || history[len(history)-1].Content != "已完成 L1 证据化交付" {
		t.Fatalf("parent delivery = %#v", history[len(history)-1])
	}
}

func TestTaskRuntimeKeepsExecutionInParentSessionWithoutStreamingPrivateReply(t *testing.T) {
	provider := &scriptedTurns{turns: [][]provider.Chunk{textTurn("private execution completion")}}
	executor := agent.New(provider, tool.NewRegistry(), agent.NewSession("system"), agent.Options{}, event.Discard)
	var published []event.Event
	dir := t.TempDir()
	c := New(Options{
		Runner:        executor,
		Executor:      executor,
		Sink:          event.FuncSink(func(value event.Event) { published = append(published, value) }),
		WorkspaceRoot: dir,
		SessionDir:    dir,
		SessionPath:   filepath.Join(dir, "parent.jsonl"),
	})

	result, err := (controllerRuntimePort{controller: c}).RunTaskSpan(context.Background(), TaskSpanExecute, TaskSpanRequest{
		Prompt:        "Continue the approved implementation.",
		RawUserInput:  "fix the parser",
		WorkspaceRoot: dir,
		Registry:      tool.NewRegistry(),
		Policy:        AIPPolicySpec{ReadOnly: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.SessionID != c.SessionPath() || result.Response != "private execution completion" {
		t.Fatalf("parent execution result = %+v", result)
	}
	history := c.History()
	if len(history) == 0 || !strings.Contains(history[len(history)-1].Content, "private execution completion") {
		t.Fatalf("parent session did not retain execution continuity: %#v", history)
	}
	for _, value := range published {
		if value.Kind == event.Text || value.Kind == event.Message || value.Kind == event.Reasoning {
			t.Fatalf("private execution event leaked to user sink: %+v", value)
		}
	}
}

func TestAIPParentConversationAdmitsExecutionByModelAction(t *testing.T) {
	prov := &scriptedTurns{turns: [][]provider.Chunk{
		toolCallTurn("admit-1", aipTaskAdmissionToolName, `{"intent_summary":"repair the parser","state_change_required":true,"requirements":["the parser accepts the documented syntax"],"non_goals":["do not change the public API"],"unknowns":[],"evidence_refs":["README.md"]}`),
		textTurn("this parent turn must stop immediately after admission"),
	}}
	registry := tool.NewRegistry()
	executor := agent.New(prov, registry, agent.NewSession("system"), agent.Options{}, event.Discard)
	dir := t.TempDir()
	c := New(Options{
		Runner: executor, Executor: executor, Registry: registry, Sink: event.Discard,
		WorkspaceRoot: dir, SessionDir: dir, SessionPath: filepath.Join(dir, "parent.jsonl"),
	})

	result, err := (controllerRuntimePort{controller: c}).RunConversation(context.Background(), ConversationRequest{
		Prompt: "repair the parser", RawUserInput: "repair the parser", WorkspaceRoot: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Admission == nil || result.Admission.IntentSummary != "repair the parser" {
		t.Fatalf("admission = %+v", result.Admission)
	}
	if result.Admission.RunRequired == nil || !*result.Admission.RunRequired || result.Admission.StateChangeRequired == nil || !*result.Admission.StateChangeRequired {
		t.Fatalf("state-changing admission did not preserve independent Run and mutation facts: %+v", result.Admission)
	}
	if prov.call != 1 {
		t.Fatalf("provider calls = %d, want 1; admission must hand control back to AIP Host", prov.call)
	}
	if result.Explored {
		t.Fatal("internal task admission must not be reported as a read-only exploration tool")
	}
	history := c.History()
	preserved := false
	for _, message := range history {
		if message.Role == "user" && message.RawContent == "repair the parser" {
			preserved = true
			break
		}
	}
	if !preserved {
		t.Fatalf("parent conversation did not preserve the user-authored prompt: %+v", history)
	}
}

func TestAIPParentConversationAdmitsDurableReadOnlyRun(t *testing.T) {
	prov := &scriptedTurns{turns: [][]provider.Chunk{
		toolCallTurn("admit-read-only", aipTaskAdmissionToolName, `{"intent_summary":"audit the repository and deliver an evidence-backed report","state_change_required":false,"requirements":["inspect the repository across multiple steps","preserve progress and deliver cited findings"],"non_goals":["do not modify the project"],"unknowns":[],"evidence_refs":["source:user-request"]}`),
	}}
	registry := tool.NewRegistry()
	executor := agent.New(prov, registry, agent.NewSession("system"), agent.Options{}, event.Discard)
	dir := t.TempDir()
	c := New(Options{
		Runner: executor, Executor: executor, Registry: registry, Sink: event.Discard,
		WorkspaceRoot: dir, SessionDir: dir, SessionPath: filepath.Join(dir, "parent.jsonl"),
	})

	result, err := (controllerRuntimePort{controller: c}).RunConversation(context.Background(), ConversationRequest{
		Prompt: "audit the repository and deliver an evidence-backed report", RawUserInput: "audit the repository and deliver an evidence-backed report", WorkspaceRoot: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Admission == nil || result.Admission.RunRequired == nil || !*result.Admission.RunRequired {
		t.Fatalf("durable read-only work did not become an AIP Run: %+v", result.Admission)
	}
	if result.Admission.StateChangeRequired == nil || *result.Admission.StateChangeRequired {
		t.Fatalf("durable read-only Run acquired mutation intent: %+v", result.Admission)
	}
}

func TestAIPParentConversationPersistsModelDeclaredInteractionPreference(t *testing.T) {
	prov := &scriptedTurns{turns: [][]provider.Chunk{
		toolCallTurn("preference-1", aipInteractionPreferenceToolName, `{"preference":"交付时先说明完成内容，再给技术细节；每次最多问一个问题","delivery":"detailed","explanation":"unchanged","question_pacing":"one-at-a-time"}`),
		textTurn("已保存为这个项目的交流偏好。"),
	}}
	registry := tool.NewRegistry()
	executor := agent.New(prov, registry, agent.NewSession("system"), agent.Options{}, event.Discard)
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	userDir := filepath.Join(root, "user")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	c := New(Options{
		Runner: executor, Executor: executor, Registry: registry, Sink: event.Discard,
		WorkspaceRoot: dir, SessionDir: dir, SessionPath: filepath.Join(dir, "parent.jsonl"),
		Memory: memory.Load(memory.Options{CWD: dir, UserDir: userDir}),
	})

	result, err := (controllerRuntimePort{controller: c}).RunConversation(context.Background(), ConversationRequest{
		Prompt: "以后交付先告诉我完成了什么，再讲技术细节；不要一次问太多", RawUserInput: "以后交付先告诉我完成了什么，再讲技术细节；不要一次问太多", WorkspaceRoot: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Admission != nil || result.Explored {
		t.Fatalf("preference turn was misclassified: %+v", result)
	}
	if prov.call != 2 {
		t.Fatalf("provider calls = %d, want normal tool continuation", prov.call)
	}
	memories := c.Memory().Store.ListAll()
	if len(memories) != 1 || memories[0].Type != memory.TypeFeedback || memories[0].Name != "aip-interaction-preference" || !memories[0].Locked {
		t.Fatalf("saved interaction preference = %#v", memories)
	}
	var saved map[string]string
	if err := json.Unmarshal([]byte(memories[0].Body), &saved); err != nil {
		t.Fatalf("saved preference is not structured JSON: %v; body=%q", err, memories[0].Body)
	}
	if saved["version"] != "aip.interaction-preference/v1" || saved["delivery"] != "detailed" || saved["explanation"] != "unchanged" || saved["question_pacing"] != "one-at-a-time" || !strings.Contains(saved["statement"], "每次最多问一个问题") {
		t.Fatalf("saved preference payload = %#v", saved)
	}
}

func TestAIPParentAdmissionSkipsLaterToolsInSameModelBatch(t *testing.T) {
	prov := &scriptedTurns{turns: [][]provider.Chunk{{
		{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "admit-1", Name: aipTaskAdmissionToolName, Arguments: `{"intent_summary":"repair the parser","state_change_required":true,"requirements":["documented syntax works"]}`}},
		{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "probe-1", Name: "post_admission_probe", Arguments: `{}`}},
		{Type: provider.ChunkDone},
	}}}
	probe := &postAdmissionProbe{}
	registry := tool.NewRegistry()
	registry.Add(probe)
	executor := agent.New(prov, registry, agent.NewSession("system"), agent.Options{}, event.Discard)
	dir := t.TempDir()
	c := New(Options{
		Runner: executor, Executor: executor, Registry: registry, Sink: event.Discard,
		WorkspaceRoot: dir, SessionDir: dir, SessionPath: filepath.Join(dir, "parent.jsonl"),
	})

	result, err := (controllerRuntimePort{controller: c}).RunConversation(context.Background(), ConversationRequest{
		Prompt: "repair the parser", RawUserInput: "repair the parser", WorkspaceRoot: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Admission == nil {
		t.Fatal("missing admission")
	}
	if got := probe.calls.Load(); got != 0 {
		t.Fatalf("post-admission tool ran %d times, want 0", got)
	}
}

func TestAIPParentConversationAsksAtMostOneUserQuestion(t *testing.T) {
	prov := &scriptedTurns{turns: [][]provider.Chunk{
		toolCallTurn("ask-1", "ask", `{"questions":[{"header":"Goal","question":"Which result matters most?","options":[{"label":"Working prototype"},{"label":"Research note"}]},{"header":"Scope","question":"How broad should it be?","options":[{"label":"Minimal"},{"label":"Complete"}]},{"header":"Format","question":"Which format?","options":[{"label":"Code"},{"label":"Document"}]}]}`),
		toolCallTurn("ask-2", "ask", `{"questions":[{"header":"Scope","question":"How broad should it be?","options":[{"label":"Minimal"},{"label":"Complete"}]}]}`),
		textTurn("I will prepare the working prototype."),
	}}
	registry := tool.NewRegistry()
	registry.Add(agent.NewAskTool())
	executor := agent.New(prov, registry, agent.NewSession("system"), agent.Options{}, event.Discard)
	askRequests := make(chan event.Ask, 1)
	dir := t.TempDir()
	c := New(Options{
		Runner: executor, Executor: executor, Registry: registry,
		Sink: event.FuncSink(func(value event.Event) {
			if value.Kind == event.AskRequest {
				askRequests <- value.Ask
			}
		}),
		WorkspaceRoot: dir, SessionDir: dir, SessionPath: filepath.Join(dir, "parent.jsonl"),
	})

	done := make(chan error, 1)
	go func() {
		_, err := (controllerRuntimePort{controller: c}).RunConversation(context.Background(), ConversationRequest{
			Prompt: "help me decide what to build", RawUserInput: "help me decide what to build", WorkspaceRoot: dir,
		})
		done <- err
	}()

	var request event.Ask
	select {
	case request = <-askRequests:
	case err := <-done:
		t.Fatalf("AIP parent completed without asking the user: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("AIP parent did not publish its question")
	}
	if len(request.Questions) != 1 || request.Questions[0].Prompt != "Which result matters most?" {
		t.Fatalf("AIP parent questions = %#v, want only the first unresolved decision", request.Questions)
	}
	c.AnswerQuestion(request.ID, []event.AskAnswer{{QuestionID: request.Questions[0].ID, Selected: []string{"Working prototype"}}})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("AIP parent did not continue after the answer")
	}
	select {
	case extra := <-askRequests:
		t.Fatalf("AIP parent asked a second question in one turn: %#v", extra.Questions)
	default:
	}
}

func TestTaskRuntimeRejectsWorkAfterAIPOwnershipEnds(t *testing.T) {
	coord := &aipTestCoordinator{}
	executor := agent.New(nil, tool.NewRegistry(), agent.NewSession("system"), agent.Options{}, event.Discard)
	c := New(Options{Executor: executor, AIPHost: coord, WorkspaceRoot: t.TempDir()})
	_, err := (controllerRuntimePort{controller: c}).RunTaskSpan(context.Background(), TaskSpanExecute, TaskSpanRequest{
		Prompt: "continue", WorkspaceRoot: t.TempDir(), Registry: tool.NewRegistry(), Policy: AIPPolicySpec{ReadOnly: true},
	})
	if err == nil || !strings.Contains(err.Error(), "ownership is no longer active") {
		t.Fatalf("RunTaskSpan error = %v, want revoked ownership", err)
	}
}

func TestLegacySessionKeepsVisibleHistoryButDropsOldExecutionAuthority(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.jsonl")
	session := agent.NewSession("system")
	session.Add(provider.Message{Role: provider.RoleUser, Content: "old visible request"})
	session.Add(provider.Message{Role: provider.RoleAssistant, Content: "old visible answer"})
	if err := session.Save(path); err != nil {
		t.Fatal(err)
	}
	legacy := New(Options{Executor: agent.New(nil, nil, session, agent.Options{}, event.Discard), SessionDir: dir, SessionPath: path})
	legacy.SetGoal("old runtime goal")

	loaded, err := agent.LoadSession(path)
	if err != nil {
		t.Fatal(err)
	}
	coord := &aipTestCoordinator{}
	runner := &aipTestRunner{}
	c := New(Options{
		Runner: runner, Executor: agent.New(nil, nil, loaded, agent.Options{}, event.Discard), AIPHost: coord,
		SessionDir: dir, SessionPath: path, WorkspaceRoot: dir, Sink: event.Discard,
	})
	c.Resume(loaded, path)
	if c.Goal() != "" {
		t.Fatalf("legacy Goal authority was restored: %q", c.Goal())
	}
	if history := c.History(); len(history) != 3 || history[1].Content != "old visible request" || history[2].Content != "old visible answer" {
		t.Fatalf("legacy visible context changed: %+v", history)
	}
	if err := c.RunTurn(context.Background(), "hello from AIP"); err != nil {
		t.Fatal(err)
	}
	meta, ok, err := agent.LoadBranchMeta(path)
	if err != nil || !ok || meta.AIPRuntimeVersion != aipRuntimeVersion {
		t.Fatalf("AIP runtime version was not stamped: ok=%v err=%v meta=%+v", ok, err, meta)
	}
}

func TestControllerRoutesHTTPCodeActionToAIP(t *testing.T) {
	runner := &aipTestRunner{}
	done := make(chan struct{})
	coord := &aipTestCoordinator{run: func(context.Context) error {
		close(done)
		return nil
	}}
	c := New(Options{Runner: runner, AIPHost: coord, WorkspaceRoot: t.TempDir(), SessionPath: "session.jsonl"})

	c.SubmitHTTP("fix the parser")
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("HTTP submission did not reach the AIP coordinator")
	}
	if got := coord.calls.Load(); got != 1 {
		t.Fatalf("coordinator calls = %d, want 1", got)
	}
	if got := runner.calls.Load(); got != 0 {
		t.Fatalf("ordinary runner calls = %d, want 0", got)
	}
	if !coord.request.Interactive || coord.request.RawInput != "fix the parser" {
		t.Fatalf("unexpected HTTP AIP request: %+v", coord.request)
	}
}

func TestControllerLeavesOrdinaryChatOnOriginalRunner(t *testing.T) {
	runner := &aipTestRunner{}
	coord := &aipTestCoordinator{}
	c := New(Options{Runner: runner, AIPHost: coord})

	if err := c.RunTurn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if got := runner.calls.Load(); got != 1 {
		t.Fatalf("runner calls = %d, want 1", got)
	}
	if got := coord.calls.Load(); got != 1 {
		t.Fatalf("AIP host calls = %d, want 1", got)
	}
}

func TestControllerDoesNotRunFeedbackStateMachineBeforeNormalConversation(t *testing.T) {
	runner := &aipTestRunner{}
	coord := &aipTestCoordinator{}
	c := New(Options{Runner: runner, AIPHost: coord, WorkspaceRoot: t.TempDir()})

	if err := c.RunTurn(context.Background(), "这次结果不满意，需要调整"); err != nil {
		t.Fatal(err)
	}
	if got := coord.calls.Load(); got != 1 {
		t.Fatalf("AIP host calls = %d, want 1", got)
	}
	if got := runner.calls.Load(); got != 1 {
		t.Fatalf("normal L1 runner calls = %d, want 1", got)
	}
}

func TestControllerInternalAIPRoleCannotReenterAIP(t *testing.T) {
	runner := &aipTestRunner{}
	coord := &aipTestCoordinator{}
	c := New(Options{Runner: runner, AIPHost: coord, AIPRole: AIPRoleBuilder})

	if err := c.RunTurn(context.Background(), "fix the parser"); err != nil {
		t.Fatal(err)
	}
	if got := runner.calls.Load(); got != 1 {
		t.Fatalf("runner calls = %d, want 1", got)
	}
	if got := coord.calls.Load(); got != 0 {
		t.Fatalf("coordinator calls = %d, want 0", got)
	}
}

func TestControllerSpecCheckerCannotReenterAIP(t *testing.T) {
	runner := &aipTestRunner{}
	coord := &aipTestCoordinator{}
	c := New(Options{Runner: runner, AIPHost: coord, AIPRole: AIPRoleSpecChecker})

	if err := c.RunTurn(context.Background(), "修改登录按钮"); err != nil {
		t.Fatal(err)
	}
	if got := runner.calls.Load(); got != 1 {
		t.Fatalf("runner calls = %d, want 1", got)
	}
	if got := coord.calls.Load(); got != 0 {
		t.Fatalf("coordinator calls = %d, want 0", got)
	}
}

func TestControllerAIPReadOnlyTurnDoesNotInjectInteractivePlanContract(t *testing.T) {
	runner := &aipTestRunner{}
	c := New(Options{Runner: runner, AIPRole: AIPRoleAligner})

	const prompt = `Return JSON only with key "intent_summary".`
	if err := c.RunAIPReadOnlyTurn(context.Background(), prompt); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(runner.input, PlanModeMarker) {
		t.Fatalf("AIP structured turn contains interactive plan contract:\n%s", runner.input)
	}
	if !strings.Contains(runner.input, prompt) {
		t.Fatalf("AIP structured prompt was lost:\n%s", runner.input)
	}
}

func TestControllerAIPReadOnlyTurnKeepsStructuredPromptFreeOfUserPreferences(t *testing.T) {
	runner := &aipTestRunner{}
	c := New(Options{
		Runner:            runner,
		AIPRole:           AIPRoleVerifier,
		ReasoningLanguage: "zh",
		ResponseLanguage:  "zh",
	})

	const prompt = `Return one JSON object only. 请不要显示推理过程。`
	if err := c.RunAIPReadOnlyTurn(context.Background(), prompt); err != nil {
		t.Fatal(err)
	}
	if runner.input != prompt {
		t.Fatalf("AIP structured role prompt = %q, want exact contract %q", runner.input, prompt)
	}
}

func TestControllerPassesCancellationToAIP(t *testing.T) {
	want := errors.New("cancel observed")
	coord := &aipTestCoordinator{run: func(ctx context.Context) error {
		<-ctx.Done()
		return want
	}}
	c := New(Options{AIPHost: coord})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := c.RunTurn(ctx, "fix the parser")
	if !errors.Is(err, want) {
		t.Fatalf("RunTurn error = %v, want %v", err, want)
	}
}

func TestControllerHeadlessAIPRequestIsNonInteractive(t *testing.T) {
	coord := &aipTestCoordinator{}
	c := New(Options{AIPHost: coord})

	if err := c.Run(context.Background(), "fix the parser"); err != nil {
		t.Fatal(err)
	}
	if coord.request.Interactive {
		t.Fatal("headless Run unexpectedly marked request interactive")
	}
}
