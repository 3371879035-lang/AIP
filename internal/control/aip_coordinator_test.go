package control

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"reasonix/internal/aip/contract"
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

type aipFeedbackTestCoordinator struct {
	aipTestCoordinator
	feedbackCalls atomic.Int32
	capture       bool
}

func (c *aipFeedbackTestCoordinator) ObserveUserFeedback(_ context.Context, _ AIPRunRequest) (bool, error) {
	c.feedbackCalls.Add(1)
	return c.capture, nil
}

func (c *aipTestCoordinator) ShouldHandle(input string) bool {
	return input == "fix the parser"
}

func (c *aipTestCoordinator) Run(ctx context.Context, req AIPRunRequest) error {
	c.calls.Add(1)
	c.request = req
	if c.run != nil {
		return c.run(ctx)
	}
	return nil
}

func (c *aipTestCoordinator) Status() contract.AIPRunStatus { return c.status }

func TestControllerRoutesCodeActionToAIPOnce(t *testing.T) {
	runner := &aipTestRunner{}
	coord := &aipTestCoordinator{status: contract.AIPRunStatus{RunID: "run-1", State: contract.StateAligning}}
	c := New(Options{Runner: runner, AIPCoordinator: coord, WorkspaceRoot: t.TempDir(), SessionPath: "session.jsonl"})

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
	if got := c.AIPStatus(); got.RunID != "run-1" || got.State != contract.StateAligning {
		t.Fatalf("AIPStatus() = %+v", got)
	}
}

func TestControllerRoutesHTTPCodeActionToAIP(t *testing.T) {
	runner := &aipTestRunner{}
	done := make(chan struct{})
	coord := &aipTestCoordinator{run: func(context.Context) error {
		close(done)
		return nil
	}}
	c := New(Options{Runner: runner, AIPCoordinator: coord, WorkspaceRoot: t.TempDir(), SessionPath: "session.jsonl"})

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
	c := New(Options{Runner: runner, AIPCoordinator: coord})

	if err := c.RunTurn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if got := runner.calls.Load(); got != 1 {
		t.Fatalf("runner calls = %d, want 1", got)
	}
	if got := coord.calls.Load(); got != 0 {
		t.Fatalf("coordinator calls = %d, want 0", got)
	}
}

func TestControllerRecordsFeedbackThenKeepsNormalL1Conversation(t *testing.T) {
	runner := &aipTestRunner{}
	coord := &aipFeedbackTestCoordinator{capture: true}
	c := New(Options{Runner: runner, AIPCoordinator: coord, WorkspaceRoot: t.TempDir()})

	if err := c.RunTurn(context.Background(), "这次结果不满意，需要调整"); err != nil {
		t.Fatal(err)
	}
	if got := coord.feedbackCalls.Load(); got != 1 {
		t.Fatalf("feedback capture calls = %d, want 1", got)
	}
	if got := coord.calls.Load(); got != 0 {
		t.Fatalf("AIP graph calls = %d, want 0", got)
	}
	if got := runner.calls.Load(); got != 1 {
		t.Fatalf("normal L1 runner calls = %d, want 1", got)
	}
}

func TestControllerInternalAIPRoleCannotReenterAIP(t *testing.T) {
	runner := &aipTestRunner{}
	coord := &aipTestCoordinator{}
	c := New(Options{Runner: runner, AIPCoordinator: coord, AIPRole: AIPRoleBuilder})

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
	c := New(Options{Runner: runner, AIPCoordinator: coord, AIPRole: AIPRoleSpecChecker})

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

func TestControllerPassesCancellationToAIP(t *testing.T) {
	want := errors.New("cancel observed")
	coord := &aipTestCoordinator{run: func(ctx context.Context) error {
		<-ctx.Done()
		return want
	}}
	c := New(Options{AIPCoordinator: coord})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := c.RunTurn(ctx, "fix the parser")
	if !errors.Is(err, want) {
		t.Fatalf("RunTurn error = %v, want %v", err, want)
	}
}

func TestControllerHeadlessAIPRequestIsNonInteractive(t *testing.T) {
	coord := &aipTestCoordinator{}
	c := New(Options{AIPCoordinator: coord})

	if err := c.Run(context.Background(), "fix the parser"); err != nil {
		t.Fatal(err)
	}
	if coord.request.Interactive {
		t.Fatal("headless Run unexpectedly marked request interactive")
	}
}
