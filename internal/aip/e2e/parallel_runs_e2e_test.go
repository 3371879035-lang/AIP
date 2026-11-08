package e2e_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"reasonix/internal/agent"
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

type turnResult struct {
	receipt host.Receipt
	err     error
}

func startTestTurn(t *testing.T, turnHost *host.TurnHost, ctx context.Context, request host.TurnRequest) <-chan turnResult {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	result := make(chan turnResult, 1)
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		receipt, err := turnHost.HandleTurn(ctx, request)
		result <- turnResult{receipt: receipt, err: err}
	}()
	return result
}

func TestAsyncTurnFixtureCancelsAndJoinsOnEarlyReturn(t *testing.T) {
	source := copyFixture(t)
	model := newCancellableProvider()
	turnHost, candidateRoot := newParallelRunHost(t, model, newDetectingResources(), source)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var result <-chan turnResult
	t.Run("return-during-work", func(t *testing.T) {
		result = startTestTurn(t, turnHost, ctx, host.TurnRequest{
			ConversationID: "fixture-cleanup", UserInput: "prepare export",
			Workspace: source, Authority: runScope(source),
		})
		select {
		case <-model.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("worker did not start")
		}
	})
	var stopped turnResult
	select {
	case stopped = <-result:
	default:
		cancel()
		<-result
		t.Fatal("test returned with its asynchronous turn still active")
	}
	if stopped.err != nil || stopped.receipt.RunStatus != work.RunBlocked {
		t.Fatalf("fixture cleanup = %+v, %v", stopped.receipt, stopped.err)
	}
	digest := sha256.Sum256([]byte("fixture-cleanup"))
	for _, path := range []string{
		filepath.Join(candidateRoot, ".run-leases", stopped.receipt.RunID+".jsonl"),
		filepath.Join(candidateRoot, ".conversation-leases", hex.EncodeToString(digest[:])+".jsonl"),
	} {
		lease, err := agent.TryAcquireSessionLease(path)
		if err != nil {
			t.Fatalf("test left an execution lease held: %v", err)
		}
		lease.Release()
	}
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

	var results []<-chan turnResult
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, goal := range []string{"prepare alpha export", "prepare beta export"} {
		results = append(results, startTestTurn(t, turnHost, ctx, host.TurnRequest{
			ConversationID: strings.ReplaceAll(goal, " ", "-"), UserInput: goal, Workspace: source, Authority: runScope(source),
		}))
	}
	// Measure concurrent entry separately from checkpoint and verification I/O.
	select {
	case <-model.release:
	case <-time.After(3 * time.Second):
		t.Fatal("independent Workers did not enter execution concurrently")
	}

	receipts := make([]host.Receipt, 0, 2)
	for _, finished := range results {
		result := <-finished
		if result.err != nil {
			t.Fatalf("parallel HandleTurn: %v", result.err)
		}
		if result.receipt.RunStatus != work.RunCompleted || result.receipt.Verification != outcome.Verified {
			t.Fatalf("parallel receipt = %+v, view = %+v, deadline = %v", result.receipt, result.receipt.View, ctx.Err())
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
	for _, peer := range []bool{false, true} {
		t.Run(fmt.Sprintf("separate-host=%t", peer), func(t *testing.T) {
			testConcurrentRequest(t, peer)
		})
	}
}

func testConcurrentRequest(t *testing.T, peer bool) {
	t.Helper()
	source := copyFixture(t)
	resources := newDetectingResources()
	model := &countingWriteProvider{}
	turnHost, root, store, workGovernor, outcomeGovernor := newParallelRunHostWithState(t, model, resources, source)
	other := turnHost
	if peer {
		var err error
		other, err = host.New(host.Dependencies{
			Decider: runDecider{}, Engine: mustEngine(t, model), Diagnoser: rejectingDiagnoser{},
			Harness: newAppConfigHarness(t, source), Store: store,
			WorkGovernor: workGovernor, AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcomeGovernor,
			CandidateRoot: root, Clock: resources, IDs: resources,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var results []<-chan turnResult
	request := host.TurnRequest{
		ConversationID: "conversation-one", RequestID: "request-one",
		UserInput: "prepare export", Workspace: source, Authority: runScope(source),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, owner := range []*host.TurnHost{turnHost, other} {
		results = append(results, startTestTurn(t, owner, ctx, request))
	}
	var runID string
	for _, finished := range results {
		got := <-finished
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

func TestWaitingTurnCancellationPreservesActiveWorkAndAllowsReplay(t *testing.T) {
	source := copyFixture(t)
	model := newCancellableProvider()
	turnHost, _ := newParallelRunHost(t, model, newDetectingResources(), source)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	request := host.TurnRequest{ConversationID: "waiting-conversation", RequestID: "first-request",
		UserInput: "prepare export", Workspace: source, Authority: runScope(source)}
	finished := startTestTurn(t, turnHost, ctx, request)
	select {
	case <-model.entered:
	case <-ctx.Done():
		t.Fatal("active work did not reach the worker")
	}
	for _, continuation := range []bool{false, true} {
		waiting := request
		waiting.RequestID = "waiting-request"
		if continuation {
			waiting = host.TurnRequest{ConversationID: request.ConversationID, RequestID: "waiting-continuation", ContinueRunID: "run-1"}
		}
		waitCtx, stopWaiting := context.WithTimeout(ctx, 100*time.Millisecond)
		_, err := turnHost.HandleTurn(waitCtx, waiting)
		stopWaiting()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiting turn continuation=%t: %v", continuation, err)
		}
		select {
		case result := <-finished:
			t.Fatalf("cancelling a waiting turn stopped active work: %v", result.err)
		default:
		}
	}
	if err := turnHost.StopExecution(ctx, request.ConversationID, "run-1"); err != nil {
		t.Fatal(err)
	}
	if result := <-finished; result.err != nil {
		t.Fatal(result.err)
	}
	replayed, err := turnHost.HandleTurn(ctx, request)
	if err != nil || replayed.RunID != "run-1" || replayed.RunStatus != work.RunBlocked {
		t.Fatalf("lock release lost replay or restarted work: %+v %v", replayed, err)
	}
}

func TestTurnWaitsForLegacyRequestOwner(t *testing.T) {
	for _, continuation := range []bool{false, true} {
		t.Run(fmt.Sprintf("continuation=%t", continuation), func(t *testing.T) {
			source := copyFixture(t)
			model := newContinuationProvider()
			turnHost, root := newParallelRunHost(t, model, newDetectingResources(), source)
			request := host.TurnRequest{ConversationID: "legacy-conversation", RequestID: "original",
				UserInput: "prepare export", Workspace: source, Authority: runScope(source)}
			first, err := turnHost.HandleTurn(context.Background(), request)
			if err != nil || first.RunStatus != work.RunBlocked {
				t.Fatalf("initial blocked work: %+v %v", first, err)
			}
			request.RequestID = "shared-request"
			if continuation {
				request = host.TurnRequest{ConversationID: request.ConversationID, RequestID: request.RequestID, ContinueRunID: first.RunID}
			}
			// Older hosts synchronize explicit continuations through this on-disk
			// request lease without taking the newer conversation lease.
			digest := sha256.Sum256([]byte(request.ConversationID + "\x00" + request.RequestID))
			lease, err := agent.TryAcquireSessionLease(filepath.Join(root, ".request-leases", hex.EncodeToString(digest[:])+".jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Release()
			close(model.release)
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			_, err = turnHost.HandleTurn(ctx, request)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) || model.callCount() != 1 {
				t.Fatalf("ignored legacy request owner: calls=%d err=%v", model.callCount(), err)
			}
			lease.Release()
			ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			receipt, err := turnHost.HandleTurn(ctx, request)
			if err != nil || receipt.RunStatus != work.RunCompleted || (continuation && receipt.RunID != first.RunID) {
				t.Fatalf("work did not proceed after legacy release: %+v %v", receipt, err)
			}
		})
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

func TestCommittedRequestReplayUsesCurrentRunOutcome(t *testing.T) {
	source := copyFixture(t)
	model := &countingWriteProvider{}
	turnHost, _ := newParallelRunHost(t, model, newDetectingResources(), source)
	request := host.TurnRequest{
		ConversationID: "conversation-replay", RequestID: "request-replay",
		UserInput: "prepare export", Workspace: source, Authority: runScope(source),
	}
	first, err := turnHost.HandleTurn(context.Background(), request)
	if err != nil || first.RunStatus != work.RunCompleted {
		t.Fatalf("first request = %+v, %v", first, err)
	}
	want, err := turnHost.InspectRun(request.ConversationID, first.RunID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := turnHost.HandleTurn(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if got.ConversationID != first.ConversationID || got.RequestID != first.RequestID || got.TurnID != first.TurnID || got.UnderstandingID != first.UnderstandingID {
		t.Fatalf("replay lost request correlation: %+v", got)
	}
	got.ConversationID, got.RequestID, got.TurnID, got.UnderstandingID = "", "", "", ""
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("replay diverged from authoritative inspection:\ngot: %+v\nwant: %+v", got, want)
	}
	if calls := model.initial.Load(); calls != 1 {
		t.Fatalf("replay executed work again: %d calls", calls)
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

	request := host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID}
	results := []<-chan turnResult{startTestTurn(t, turnHost, context.Background(), request)}
	select {
	case <-model.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first continuation did not reach Engine")
	}
	results = append(results, startTestTurn(t, turnHost, context.Background(), request))
	time.Sleep(100 * time.Millisecond)
	if calls := model.callCount(); calls != 2 {
		t.Fatalf("same Run entered Engine %d times before release, want one continuation", calls-1)
	}
	close(model.release)

	var completed, rejected int
	for _, finished := range results {
		result := <-finished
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
	result := startTestTurn(t, turnHost, context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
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
	if finished := <-result; finished.err != nil {
		t.Fatalf("live continuation: %v", finished.err)
	}
}

func TestStopExecutionInterruptsAttemptAndLeavesRunContinuable(t *testing.T) {
	source := copyFixture(t)
	resources := newDetectingResources()
	model := newCancellableProvider()
	turnHost, _, store, wg, og := newParallelRunHostWithState(t, model, resources, source)
	finished := startTestTurn(t, turnHost, context.Background(), host.TurnRequest{
		ConversationID: "conversation-1", UserInput: "prepare export", Workspace: source, Authority: runScope(source),
	})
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
	attempt, err := store.LoadAttempt(wg, resultValue.receipt.RunID, 1)
	if err != nil || attempt.Status() != work.AttemptInterrupted || attempt.Failure() != "" || attempt.Interruption() != "execution was stopped" {
		t.Fatalf("user stop was not preserved as interruption: %+v %v", attempt, err)
	}
	blocked, err := store.LoadRun(wg, resultValue.receipt.RunID)
	if err != nil || blocked.BlockReason() != "execution was stopped" {
		t.Fatalf("user stop block reason=%q %v", blocked.BlockReason(), err)
	}
	evidence, err := store.LoadAttemptEvidence(og, wg, blocked.ID(), 1)
	if err != nil || len(evidence) == 0 {
		t.Fatalf("cancelled context lost execution evidence: %v", err)
	}
	cancelled, err := turnHost.CancelRun(context.Background(), "conversation-1", resultValue.receipt.RunID, "cancelled by user")
	if err != nil {
		t.Fatalf("CancelRun: %v", err)
	}
	if cancelled.RunStatus != work.RunCancelled || cancelled.View == nil || cancelled.View.Summary != "任务已取消。" {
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
	finished := startTestTurn(t, turnHost, context.Background(), host.TurnRequest{
		ConversationID: "conversation-cancel", UserInput: "prepare export", Workspace: source, Authority: runScope(source),
	})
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
	if result := <-finished; result.err != nil {
		t.Fatalf("execution stop during cancellation: %v", result.err)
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
	startedAt := time.Now()
	finished := startTestTurn(t, turnHost, context.Background(), host.TurnRequest{
		ConversationID: "conversation-1", UserInput: "run a managed command", Workspace: source,
		Authority: customSelection(scope),
	})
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
