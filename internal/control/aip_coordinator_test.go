package control

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"reasonix/internal/agent"
	"reasonix/internal/aip/contract"
	"reasonix/internal/event"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

type aipTestRunner struct {
	calls atomic.Int32
	input string
}

func (r *aipTestRunner) Run(_ context.Context, input string) error {
	r.calls.Add(1)
	r.input = input
	return nil
}

type aipTestCoordinator struct {
	calls   atomic.Int32
	status  contract.AIPRunStatus
	request AIPRunRequest
	run     func(context.Context) error
}

func (c *aipTestCoordinator) HandleTurn(ctx context.Context, turn AIPTurnRequest) error {
	c.calls.Add(1)
	c.request = turn.Run
	if turn.Run.RawInput != "fix the parser" {
		if turn.RunConversation == nil {
			return errors.New("missing conversation runtime")
		}
		return turn.RunConversation(ctx)
	}
	if turn.RunExecution == nil {
		return errors.New("missing execution runtime")
	}
	return turn.RunExecution(ctx, func(ctx context.Context, _ AIPRunRequest) error {
		if c.run != nil {
			return c.run(ctx)
		}
		return nil
	})
}

func (c *aipTestCoordinator) Status() contract.AIPRunStatus { return c.status }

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
