package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

type runDecider struct{}

func (runDecider) Decide(_ context.Context, request interaction.Request) (interaction.Result, error) {
	input := request.UserInput
	draft := work.ContractDraft{
		Goal:              strings.TrimSpace(input),
		ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
	}
	return interaction.Result{Disposition: interaction.Run, Message: "The work is ready to run.", Contract: &draft}, nil
}

func (runDecider) CommittedRequest(string, string) (string, string, bool, error) {
	return "", "", false, nil
}

// detectingResources stays race-free itself but records when Host calls an
// injected identity or clock dependency concurrently. Product entries should
// not each need their own wrapper around these Host resources.
type detectingResources struct {
	busy       atomic.Int32
	overlapped atomic.Bool
	mu         sync.Mutex
	counts     map[string]int
	nextTime   time.Time
}

func newDetectingResources() *detectingResources {
	return &detectingResources{counts: map[string]int{}, nextTime: time.Unix(100, 0).UTC()}
}

func (r *detectingResources) enter() {
	if !r.busy.CompareAndSwap(0, 1) {
		r.overlapped.Store(true)
		return
	}
	time.Sleep(2 * time.Millisecond)
}

func (r *detectingResources) leave() {
	r.busy.Store(0)
}

func (r *detectingResources) Next(kind string) (string, error) {
	r.enter()
	defer r.leave()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counts[kind]++
	return fmt.Sprintf("%s-%d", kind, r.counts[kind]), nil
}

func (r *detectingResources) Now() time.Time {
	r.enter()
	defer r.leave()
	r.mu.Lock()
	defer r.mu.Unlock()
	result := r.nextTime
	r.nextTime = r.nextTime.Add(time.Second)
	return result
}

type parallelProvider struct {
	mu           sync.Mutex
	active       int
	maxActive    int
	initialCalls int
	release      chan struct{}
	releaseOnce  sync.Once
}

func newParallelProvider() *parallelProvider {
	return &parallelProvider{release: make(chan struct{})}
}

func (p *parallelProvider) Name() string { return "parallel-engine" }

func (p *parallelProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	if requestContainsToolResult(request) {
		return chunkStream(ctx, provider.Chunk{Type: provider.ChunkText, Text: "candidate prepared"}), nil
	}
	p.mu.Lock()
	p.active++
	if p.active > p.maxActive {
		p.maxActive = p.active
	}
	p.initialCalls++
	if p.initialCalls == 2 {
		p.releaseOnce.Do(func() { close(p.release) })
	}
	p.mu.Unlock()

	select {
	case <-ctx.Done():
		p.leaveInitialCall()
		return nil, ctx.Err()
	case <-p.release:
		p.leaveInitialCall()
	}
	return chunkStream(ctx, provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
		ID: "write-config", Name: "write_file",
		Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`,
	}}), nil
}

func (p *parallelProvider) leaveInitialCall() {
	p.mu.Lock()
	p.active--
	p.mu.Unlock()
}

func (p *parallelProvider) maximumActive() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.maxActive
}

type continuationProvider struct {
	mu      sync.Mutex
	calls   int
	entered chan struct{}
	release chan struct{}
}

type cancellableProvider struct {
	entered chan struct{}
	once    sync.Once
}

type managedCommandProvider struct {
	command string
}

type countingWriteProvider struct {
	initial atomic.Int32
}

func (p *countingWriteProvider) Name() string { return "counting-write-engine" }

func (p *countingWriteProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	if requestContainsToolResult(request) {
		return chunkStream(ctx, provider.Chunk{Type: provider.ChunkText, Text: "candidate prepared"}), nil
	}
	p.initial.Add(1)
	return chunkStream(ctx, provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
		ID: "write-config", Name: "write_file",
		Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`,
	}}), nil
}

func (p *managedCommandProvider) Name() string { return "managed-command-engine" }

func (p *managedCommandProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	if requestContainsToolResult(request) {
		return chunkStream(ctx, provider.Chunk{Type: provider.ChunkText, Text: "command finished"}), nil
	}
	arguments, err := json.Marshal(map[string]string{"command": p.command})
	if err != nil {
		return nil, err
	}
	return chunkStream(ctx, provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
		ID: "long-command", Name: "bash", Arguments: string(arguments),
	}}), nil
}

func newCancellableProvider() *cancellableProvider {
	return &cancellableProvider{entered: make(chan struct{})}
}

func (p *cancellableProvider) Name() string { return "cancellable-engine" }

func (p *cancellableProvider) Stream(ctx context.Context, _ provider.Request) (<-chan provider.Chunk, error) {
	p.once.Do(func() { close(p.entered) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func newContinuationProvider() *continuationProvider {
	return &continuationProvider{entered: make(chan struct{}), release: make(chan struct{})}
}

func (p *continuationProvider) Name() string { return "continuation-engine" }

func (p *continuationProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()
	switch call {
	case 1:
		return nil, errors.New("first Attempt failed")
	case 2:
		close(p.entered)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.release:
		}
		return chunkStream(ctx, provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
			ID: "write-config", Name: "write_file",
			Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`,
		}}), nil
	case 3:
		if !requestContainsToolResult(request) {
			return nil, fmt.Errorf("third provider call did not continue the owning Attempt")
		}
		return chunkStream(ctx, provider.Chunk{Type: provider.ChunkText, Text: "candidate prepared"}), nil
	default:
		return nil, fmt.Errorf("unexpected duplicate continuation provider call %d", call)
	}
}

func (p *continuationProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func chunkStream(ctx context.Context, chunks ...provider.Chunk) <-chan provider.Chunk {
	stream := make(chan provider.Chunk)
	go func() {
		defer close(stream)
		for _, chunk := range chunks {
			select {
			case <-ctx.Done():
				return
			case stream <- chunk:
			}
		}
		select {
		case <-ctx.Done():
		case stream <- provider.Chunk{Type: provider.ChunkDone}:
		}
	}()
	return stream
}

func requestContainsToolResult(request provider.Request) bool {
	for _, message := range request.Messages {
		if message.Role == provider.RoleTool {
			return true
		}
	}
	return false
}

func newParallelRunHost(t *testing.T, model provider.Provider, resources *detectingResources, source string) (*host.TurnHost, string) {
	t.Helper()
	turnHost, candidateRoot, _, _, _ := newParallelRunHostWithState(t, model, resources, source)
	return turnHost, candidateRoot
}

func newParallelRunHostWithState(t *testing.T, model provider.Provider, resources *detectingResources, source string) (*host.TurnHost, string, *state.Store, *work.Governor, *outcome.Governor) {
	t.Helper()
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	candidateRoot := t.TempDir()
	store := state.NewStore(t.TempDir())
	workGovernor := work.NewGovernor()
	outcomeGovernor := outcome.NewGovernor()
	turnHost, err := host.New(host.Dependencies{
		Decider: runDecider{}, Engine: engine, Diagnoser: rejectingDiagnoser{},
		Harness: newAppConfigHarness(t, source), Store: store,
		WorkGovernor: workGovernor, AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcomeGovernor,
		CandidateRoot: candidateRoot, Clock: resources, IDs: resources,
	})
	if err != nil {
		t.Fatal(err)
	}
	return turnHost, candidateRoot, store, workGovernor, outcomeGovernor
}

func TestParallelRunsExecuteConcurrentlyAndIsolateSameSource(t *testing.T) {
	source := copyFixture(t)
	sourceHash, err := treeHash(source)
	if err != nil {
		t.Fatal(err)
	}
	resources := newDetectingResources()
	model := newParallelProvider()
	turnHost, candidateRoot := newParallelRunHost(t, model, resources, source)

	type result struct {
		receipt host.Receipt
		err     error
	}
	results := make(chan result, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, goal := range []string{"prepare alpha export", "prepare beta export"} {
		goal := goal
		go func() {
			receipt, runErr := turnHost.HandleTurn(ctx, host.TurnRequest{
				UserInput: goal, Workspace: source, Authority: runScope(source),
			})
			results <- result{receipt: receipt, err: runErr}
		}()
	}

	receipts := make([]host.Receipt, 0, 2)
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatalf("parallel HandleTurn: %v", result.err)
		}
		if result.receipt.RunStatus != work.RunCompleted || result.receipt.Verification != outcome.Verified {
			t.Fatalf("parallel receipt = %+v", result.receipt)
		}
		receipts = append(receipts, result.receipt)
	}
	if model.maximumActive() != 2 {
		t.Fatalf("maximum concurrent Engine calls = %d, want 2", model.maximumActive())
	}
	if resources.overlapped.Load() {
		t.Fatal("TurnHost invoked its injected ID/Clock resources concurrently")
	}
	if receipts[0].RunID == receipts[1].RunID {
		t.Fatalf("independent Runs share identity %q", receipts[0].RunID)
	}
	for _, receipt := range receipts {
		candidateFile := filepath.Join(candidateRoot, receipt.RunID, "candidates", receipt.RunID, receipt.AttemptID, "workspace", "config", "app.json")
		data, readErr := os.ReadFile(candidateFile)
		if readErr != nil || string(data) != correctConfig {
			t.Fatalf("candidate %q = %q, %v", candidateFile, data, readErr)
		}
	}
	currentSourceHash, err := treeHash(source)
	if err != nil || currentSourceHash != sourceHash {
		t.Fatalf("shared source changed: %q, %v", currentSourceHash, err)
	}
}

func TestConcurrentRetryOfSameRequestCreatesAndExecutesOneRun(t *testing.T) {
	source := copyFixture(t)
	resources := newDetectingResources()
	model := &countingWriteProvider{}
	turnHost, _ := newParallelRunHost(t, model, resources, source)
	type result struct {
		receipt host.Receipt
		err     error
	}
	results := make(chan result, 2)
	request := host.TurnRequest{
		ConversationID: "conversation-one", RequestID: "request-one",
		UserInput: "prepare export", Workspace: source, Authority: runScope(source),
	}
	for range 2 {
		go func() {
			receipt, err := turnHost.HandleTurn(context.Background(), request)
			results <- result{receipt: receipt, err: err}
		}()
	}
	var runID string
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Fatalf("concurrent retry: %v", got.err)
		}
		if runID == "" {
			runID = got.receipt.RunID
		} else if got.receipt.RunID != runID {
			t.Fatalf("same request created Runs %q and %q", runID, got.receipt.RunID)
		}
	}
	if calls := model.initial.Load(); calls != 1 {
		t.Fatalf("same request executed %d times, want one", calls)
	}
}

func TestCommittedRequestIDRejectsDifferentInputWithoutCallingModel(t *testing.T) {
	source := copyFixture(t)
	resources := newDetectingResources()
	model := &countingWriteProvider{}
	turnHost, _ := newParallelRunHost(t, model, resources, source)
	request := host.TurnRequest{
		ConversationID: "conversation-one", RequestID: "request-one",
		UserInput: "prepare export", Workspace: source, Authority: runScope(source),
	}
	first, err := turnHost.HandleTurn(context.Background(), request)
	if err != nil || first.RunID == "" {
		t.Fatalf("first request = %+v, %v", first, err)
	}
	request.UserInput = "delete the project instead"
	if _, err := turnHost.HandleTurn(context.Background(), request); err == nil || !strings.Contains(err.Error(), "different input") {
		t.Fatalf("modified request replay = %v", err)
	}
	if calls := model.initial.Load(); calls != 1 {
		t.Fatalf("modified replay called model; calls=%d", calls)
	}
}

func TestCommittedRequestIDRejectsDifferentAuthorityWithoutCallingModel(t *testing.T) {
	source := copyFixture(t)
	resources := newDetectingResources()
	model := &countingWriteProvider{}
	turnHost, _ := newParallelRunHost(t, model, resources, source)
	request := host.TurnRequest{
		ConversationID: "conversation-one", RequestID: "request-one",
		UserInput: "prepare export", Workspace: source, Authority: runScope(source),
	}
	first, err := turnHost.HandleTurn(context.Background(), request)
	if err != nil || first.RunID == "" {
		t.Fatalf("first request = %+v, %v", first, err)
	}
	request.Authority = authority.Selection{Profile: authority.Protected}
	if _, err := turnHost.HandleTurn(context.Background(), request); err == nil || !strings.Contains(err.Error(), "different input") {
		t.Fatalf("modified Authority replay = %v", err)
	}
	if calls := model.initial.Load(); calls != 1 {
		t.Fatalf("modified Authority replay called model; calls=%d", calls)
	}
}

func TestOneRunSerializesConcurrentContinuations(t *testing.T) {
	source := copyFixture(t)
	resources := newDetectingResources()
	model := newContinuationProvider()
	turnHost, _ := newParallelRunHost(t, model, resources, source)
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "prepare export", Workspace: source, Authority: runScope(source),
	})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first Attempt = %+v, %v", first, err)
	}

	type result struct {
		receipt host.Receipt
		err     error
	}
	results := make(chan result, 2)
	go func() {
		receipt, continueErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
		results <- result{receipt: receipt, err: continueErr}
	}()
	select {
	case <-model.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first continuation did not reach Engine")
	}
	go func() {
		receipt, continueErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
		results <- result{receipt: receipt, err: continueErr}
	}()
	time.Sleep(100 * time.Millisecond)
	if calls := model.callCount(); calls != 2 {
		t.Fatalf("same Run entered Engine %d times before release, want one continuation", calls-1)
	}
	close(model.release)

	var completed, rejected int
	for range 2 {
		result := <-results
		if result.err == nil && result.receipt.RunStatus == work.RunCompleted {
			completed++
			continue
		}
		if result.err != nil && (errors.Is(result.err, host.ErrRunActive) || strings.Contains(result.err.Error(), "not blocked")) {
			rejected++
			continue
		}
		t.Fatalf("unexpected continuation result = %+v, %v", result.receipt, result.err)
	}
	if completed != 1 || rejected != 1 || model.callCount() != 3 {
		t.Fatalf("completed=%d rejected=%d provider calls=%d", completed, rejected, model.callCount())
	}
}

func TestRecoverySkipsRunHeldByLiveExecutionLease(t *testing.T) {
	source := copyFixture(t)
	resources := newDetectingResources()
	model := newContinuationProvider()
	turnHost, _ := newParallelRunHost(t, model, resources, source)
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: "conversation-1", UserInput: "prepare export", Workspace: source, Authority: runScope(source),
	})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first Attempt = %+v, %v", first, err)
	}
	result := make(chan error, 1)
	go func() {
		_, continueErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
		result <- continueErr
	}()
	select {
	case <-model.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("continuation did not reach Engine")
	}
	recovered, err := turnHost.RecoverInterruptedRuns(context.Background())
	if err != nil || len(recovered) != 0 {
		t.Fatalf("live Run recovery = %+v, %v", recovered, err)
	}
	close(model.release)
	if err := <-result; err != nil {
		t.Fatalf("live continuation: %v", err)
	}
}

func TestStopExecutionInterruptsAttemptAndLeavesRunContinuable(t *testing.T) {
	source := copyFixture(t)
	resources := newDetectingResources()
	model := newCancellableProvider()
	turnHost, _ := newParallelRunHost(t, model, resources, source)
	type result struct {
		receipt host.Receipt
		err     error
	}
	finished := make(chan result, 1)
	go func() {
		receipt, runErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{
			ConversationID: "conversation-1", UserInput: "prepare export", Workspace: source, Authority: runScope(source),
		})
		finished <- result{receipt: receipt, err: runErr}
	}()
	select {
	case <-model.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("execution did not start")
	}
	if err := turnHost.StopExecution(context.Background(), "conversation-1", "run-1"); err != nil {
		t.Fatalf("StopExecution: %v", err)
	}
	resultValue := <-finished
	if resultValue.err != nil || resultValue.receipt.RunStatus != work.RunBlocked {
		t.Fatalf("stopped Run = %+v, %v", resultValue.receipt, resultValue.err)
	}
	cancelled, err := turnHost.CancelRun(context.Background(), "conversation-1", resultValue.receipt.RunID, "cancelled by user")
	if err != nil {
		t.Fatalf("CancelRun: %v", err)
	}
	if cancelled.RunStatus != work.RunCancelled || cancelled.View == nil || cancelled.View.Summary != "Work was cancelled." {
		t.Fatalf("cancelled Run = %+v", cancelled)
	}
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: "conversation-1", ContinueRunID: cancelled.RunID}); err == nil {
		t.Fatal("cancelled Run was continued")
	}
}

func TestCancelRunStopsActiveExecutionAndCommitsCancellation(t *testing.T) {
	source := copyFixture(t)
	resources := newDetectingResources()
	model := newCancellableProvider()
	turnHost, _ := newParallelRunHost(t, model, resources, source)
	finished := make(chan error, 1)
	go func() {
		_, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
			ConversationID: "conversation-cancel", UserInput: "prepare export", Workspace: source, Authority: runScope(source),
		})
		finished <- err
	}()
	select {
	case <-model.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("execution did not start")
	}
	cancelled, err := turnHost.CancelRun(context.Background(), "conversation-cancel", "run-1", "cancelled by user")
	if err != nil {
		t.Fatalf("CancelRun: %v", err)
	}
	if cancelled.RunStatus != work.RunCancelled {
		t.Fatalf("cancelled Run = %+v", cancelled)
	}
	if err := <-finished; err != nil {
		t.Fatalf("execution stop during cancellation: %v", err)
	}
}

func TestStopExecutionCancelsManagedCommand(t *testing.T) {
	if os.Getenv("OS") != "Windows_NT" {
		t.Skip("the managed-command assertion uses the Windows PowerShell runtime")
	}
	source := copyFixture(t)
	resources := newDetectingResources()
	model := &managedCommandProvider{command: `powershell.exe -NoProfile -NonInteractive -Command "Set-Content -LiteralPath command-started.txt -Value started; Start-Sleep -Seconds 60"`}
	turnHost, candidateRoot, store, workGovernor, outcomeGovernor := newParallelRunHostWithState(t, model, resources, source)
	scope := rawRunScope(source)
	scope.Capabilities = append(scope.Capabilities, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess)
	type result struct {
		receipt host.Receipt
		err     error
	}
	finished := make(chan result, 1)
	startedAt := time.Now()
	go func() {
		receipt, runErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{
			ConversationID: "conversation-1", UserInput: "run a managed command", Workspace: source,
			Authority: customSelection(scope),
		})
		finished <- result{receipt: receipt, err: runErr}
	}()
	marker := filepath.Join(candidateRoot, "run-1", "candidates", "run-1", "attempt-0001", "workspace", "command-started.txt")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("managed command did not create %q", marker)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := turnHost.StopExecution(context.Background(), "conversation-1", "run-1"); err != nil {
		t.Fatalf("StopExecution: %v", err)
	}
	resultValue := <-finished
	if resultValue.err != nil || resultValue.receipt.RunStatus != work.RunBlocked {
		t.Fatalf("managed command stop = %+v, %v", resultValue.receipt, resultValue.err)
	}
	if elapsed := time.Since(startedAt); elapsed > 15*time.Second {
		t.Fatalf("managed command cancellation took %v", elapsed)
	}
	evidence, err := store.LoadAttemptEvidence(outcomeGovernor, workGovernor, resultValue.receipt.RunID, 1)
	if err != nil {
		t.Fatalf("load interrupted command Evidence: %v", err)
	}
	processObserved := false
	for _, record := range evidence {
		if fact, ok := record.ExecutionFact(); ok && fact.Kind == execution.FactProcessBoundary {
			processObserved = true
		}
	}
	if !processObserved {
		t.Fatal("interrupted command lost its process-boundary Evidence")
	}
}

var _ provider.Provider = (*parallelProvider)(nil)
var _ provider.Provider = (*continuationProvider)(nil)
var _ provider.Provider = (*cancellableProvider)(nil)
var _ provider.Provider = (*managedCommandProvider)(nil)
