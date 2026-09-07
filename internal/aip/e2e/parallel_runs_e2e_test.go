package e2e_test

import (
	"context"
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
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	candidateRoot := t.TempDir()
	turnHost, err := host.New(host.Dependencies{
		Decider: runDecider{}, Engine: engine, Diagnoser: rejectingDiagnoser{},
		Harness: newAppConfigHarness(t, source), Store: state.NewStore(t.TempDir()),
		WorkGovernor: work.NewGovernor(), AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcome.NewGovernor(),
		CandidateRoot: candidateRoot, Clock: resources, IDs: resources,
	})
	if err != nil {
		t.Fatal(err)
	}
	return turnHost, candidateRoot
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
		receipt, continueErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{ContinueRunID: first.RunID})
		results <- result{receipt: receipt, err: continueErr}
	}()
	select {
	case <-model.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first continuation did not reach Engine")
	}
	go func() {
		receipt, continueErr := turnHost.HandleTurn(context.Background(), host.TurnRequest{ContinueRunID: first.RunID})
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
		if result.err != nil && strings.Contains(result.err.Error(), "not blocked") {
			rejected++
			continue
		}
		t.Fatalf("unexpected continuation result = %+v, %v", result.receipt, result.err)
	}
	if completed != 1 || rejected != 1 || model.callCount() != 3 {
		t.Fatalf("completed=%d rejected=%d provider calls=%d", completed, rejected, model.callCount())
	}
}

var _ provider.Provider = (*parallelProvider)(nil)
var _ provider.Provider = (*continuationProvider)(nil)
