package runtime

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

type ExecutionPhase string

const (
	PhasePrecheck  ExecutionPhase = "precheck"
	PhaseBuilder   ExecutionPhase = "builder"
	PhaseVerify    ExecutionPhase = "verify"
	PhasePostcheck ExecutionPhase = "postcheck"
	PhaseRepair    ExecutionPhase = "repair"
)

// PhaseOutcome is the mechanical boundary exposed to GraphRunner. It carries
// no authority to declare the task ready; delivery still waits for Execute to
// produce a complete verification receipt.
type PhaseOutcome struct {
	Phase       ExecutionPhase `json:"phase"`
	Attempt     int            `json:"attempt,omitempty"`
	Passed      bool           `json:"passed"`
	NeedsRepair bool           `json:"needs_repair,omitempty"`
	StopReason  string         `json:"stop_reason,omitempty"`
	// Evidence is a deliberately redacted snapshot of the attempt at this
	// graph boundary. It lets L2 and L1 react to Harness facts before the
	// complete execution session has finished.
	Evidence *AttemptEvidencePublication `json:"evidence,omitempty"`
}

type executionPhaseGate struct {
	events chan PhaseOutcome
	resume chan struct{}
}

func newExecutionPhaseGate() *executionPhaseGate {
	return &executionPhaseGate{
		events: make(chan PhaseOutcome),
		resume: make(chan struct{}),
	}
}

func (g *executionPhaseGate) pause(ctx context.Context, outcome PhaseOutcome) error {
	select {
	case g.events <- outcome:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-g.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func pauseExecutionPhase(ctx context.Context, gate *executionPhaseGate, outcome PhaseOutcome) error {
	if gate == nil {
		return nil
	}
	return gate.pause(ctx, outcome)
}

type executionCompletion struct {
	result ExecutionResult
	err    error
}

type executionSessionStage uint8

const (
	sessionNew executionSessionStage = iota
	sessionPrecheck
	sessionBuilder
	sessionVerify
	sessionPostcheck
	sessionRepair
	sessionDone
)

// ExecutionSession is a graph-controlled view over the proven execution
// harness. The legacy Execute entry point still runs continuously when no
// phase gate is attached; GraphRunner uses these methods to release exactly
// one authority boundary at a time.
type ExecutionSession struct {
	request ExecutionRequest
	gate    *executionPhaseGate
	done    chan executionCompletion

	mu         sync.Mutex
	stage      executionSessionStage
	started    bool
	cancel     context.CancelFunc
	completion *executionCompletion
}

func NewExecutionSession(request ExecutionRequest) *ExecutionSession {
	ensureExecutionAttemptState(&request)
	return &ExecutionSession{
		request: request,
		gate:    newExecutionPhaseGate(),
		done:    make(chan executionCompletion, 1),
		stage:   sessionNew,
	}
}

func (s *ExecutionSession) RunPrecheck(ctx context.Context) (PhaseOutcome, error) {
	s.mu.Lock()
	if s.stage != sessionNew {
		s.mu.Unlock()
		return PhaseOutcome{}, errors.New("execution phase order: precheck already started")
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.started = true
	request := s.request
	request.phaseGate = s.gate
	s.mu.Unlock()

	go func() {
		result, err := Execute(runCtx, request)
		s.done <- executionCompletion{result: result, err: err}
	}()
	outcome, err := s.waitFor(ctx, PhasePrecheck)
	if err != nil {
		return outcome, err
	}
	s.setStage(sessionPrecheck)
	return outcome, nil
}

func (s *ExecutionSession) RunBuilderAttempt(ctx context.Context) (PhaseOutcome, error) {
	stage := s.currentStage()
	if stage != sessionPrecheck && stage != sessionRepair {
		if stage == sessionNew {
			return PhaseOutcome{}, errors.New("execution phase order: precheck required before builder")
		}
		return PhaseOutcome{}, errors.New("execution phase order: builder is not currently allowed")
	}
	outcome, err := s.advanceTo(ctx, PhaseBuilder)
	if err != nil {
		return outcome, err
	}
	s.setStage(sessionBuilder)
	return outcome, nil
}

func (s *ExecutionSession) VerifyAttempt(ctx context.Context) (PhaseOutcome, error) {
	if s.currentStage() != sessionBuilder {
		return PhaseOutcome{}, errors.New("execution phase order: builder required before verification")
	}
	outcome, err := s.advanceTo(ctx, PhaseVerify)
	if err != nil {
		return outcome, err
	}
	if outcome.NeedsRepair {
		repair, err := s.advanceTo(ctx, PhaseRepair)
		if err != nil {
			return outcome, err
		}
		outcome = mergeRepairOutcome(outcome, repair)
		s.setStage(sessionRepair)
		return outcome, nil
	}
	s.setStage(sessionVerify)
	return outcome, nil
}

func (s *ExecutionSession) RunPostcheck(ctx context.Context) (PhaseOutcome, error) {
	if s.currentStage() != sessionVerify {
		return PhaseOutcome{}, errors.New("execution phase order: successful verification required before postcheck")
	}
	outcome, err := s.advanceTo(ctx, PhasePostcheck)
	if err != nil {
		return outcome, err
	}
	if outcome.NeedsRepair {
		repair, err := s.advanceTo(ctx, PhaseRepair)
		if err != nil {
			return outcome, err
		}
		outcome = mergeRepairOutcome(outcome, repair)
		s.setStage(sessionRepair)
		return outcome, nil
	}
	s.setStage(sessionPostcheck)
	return outcome, nil
}

func mergeRepairOutcome(outcome, repair PhaseOutcome) PhaseOutcome {
	if repair.Evidence != nil {
		outcome.Evidence = repair.Evidence
	}
	if repair.StopReason != "" {
		outcome.StopReason = repair.StopReason
	}
	return outcome
}

func (s *ExecutionSession) PrepareDelivery(ctx context.Context) (ExecutionResult, error) {
	if s.currentStage() != sessionPostcheck {
		return s.Result(), errors.New("execution phase order: successful postcheck required before delivery")
	}
	if err := s.resume(ctx); err != nil {
		return s.Result(), err
	}
	completion, err := s.waitCompletion(ctx)
	if err != nil {
		return completion.result, err
	}
	if string(completion.result.State) == "" {
		return completion.result, errors.New("execution completed without a state")
	}
	return completion.result, nil
}

func (s *ExecutionSession) Result() ExecutionResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.completion == nil {
		return ExecutionResult{}
	}
	return s.completion.result
}

// Stop cancels a graph-controlled execution and waits for the Harness to
// publish its terminal result. GraphRunner calls this before persisting a
// graph-level stop so completed Builder attempts and command evidence are not
// replaced by an empty orchestration envelope.
func (s *ExecutionSession) Stop(ctx context.Context) ExecutionResult {
	s.mu.Lock()
	if s.completion != nil {
		result := s.completion.result
		s.mu.Unlock()
		return result
	}
	cancel := s.cancel
	started := s.started
	s.mu.Unlock()
	if !started {
		return ExecutionResult{}
	}
	if cancel != nil {
		cancel()
	}
	select {
	case completion := <-s.done:
		s.storeCompletion(completion)
		return completion.result
	case <-ctx.Done():
		return s.Result()
	}
}

// SetDecisionContext is deliberately limited to the host-created, audited
// projection. It cannot change task, scope, acceptance, commands, or the
// worker identity while an execution session is alive.
func (s *ExecutionSession) SetDecisionContext(value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.request.DecisionContext = value
}

func (s *ExecutionSession) Close() {
	s.mu.Lock()
	cancel := s.cancel
	started := s.started
	done := s.stage == sessionDone
	s.mu.Unlock()
	if started && !done && cancel != nil {
		cancel()
	}
}

func (s *ExecutionSession) advanceTo(ctx context.Context, phase ExecutionPhase) (PhaseOutcome, error) {
	if err := s.resume(ctx); err != nil {
		return PhaseOutcome{}, err
	}
	return s.waitFor(ctx, phase)
}

func (s *ExecutionSession) resume(ctx context.Context) error {
	select {
	case s.gate.resume <- struct{}{}:
		return nil
	case completion := <-s.done:
		s.storeCompletion(completion)
		return completionError("resume", completion)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *ExecutionSession) waitFor(ctx context.Context, phase ExecutionPhase) (PhaseOutcome, error) {
	select {
	case outcome := <-s.gate.events:
		if outcome.Phase != phase {
			return outcome, fmt.Errorf("execution phase order: got %s, want %s", outcome.Phase, phase)
		}
		return outcome, nil
	case completion := <-s.done:
		s.storeCompletion(completion)
		return completedPhaseOutcome(phase, completion.result), completionError(string(phase), completion)
	case <-ctx.Done():
		return PhaseOutcome{}, ctx.Err()
	}
}

func completedPhaseOutcome(phase ExecutionPhase, result ExecutionResult) PhaseOutcome {
	outcome := PhaseOutcome{Phase: phase, StopReason: result.StopReason}
	if phase != PhaseBuilder || len(result.Attempts) == 0 {
		return outcome
	}
	last := result.Attempts[len(result.Attempts)-1]
	feedback := failureEvidence(result.StopReason, last.Commands, last.ScopeFindings)
	outcome.Attempt = last.Attempt
	outcome.Evidence = publishAttemptEvidence(last, feedback)
	return outcome
}

func (s *ExecutionSession) waitCompletion(ctx context.Context) (executionCompletion, error) {
	select {
	case completion := <-s.done:
		s.storeCompletion(completion)
		if completion.err != nil {
			return completion, completion.err
		}
		return completion, nil
	case <-ctx.Done():
		return executionCompletion{}, ctx.Err()
	}
}

func (s *ExecutionSession) storeCompletion(completion executionCompletion) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.completion = &completion
	s.stage = sessionDone
}

func (s *ExecutionSession) currentStage() executionSessionStage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stage
}

func (s *ExecutionSession) setStage(stage executionSessionStage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stage = stage
}

func completionError(expected string, completion executionCompletion) error {
	if completion.err != nil {
		return completion.err
	}
	reason := completion.result.StopReason
	if reason == "" {
		reason = string(completion.result.State)
	}
	return fmt.Errorf("execution stopped before %s: %s", expected, reason)
}
