package host

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/agent"
)

var ErrRunActive = errors.New("AIP Run already has an active execution owner")

type runActivity struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (h *TurnHost) executeWithActivity(ctx context.Context, runID string, execute func(context.Context) (Receipt, error)) (Receipt, error) {
	lease, err := h.acquireRunLease(runID)
	if err != nil {
		return Receipt{}, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	activity := &runActivity{cancel: cancel, done: make(chan struct{})}
	h.activityMu.Lock()
	if _, exists := h.activities[runID]; exists {
		h.activityMu.Unlock()
		cancel()
		lease.Release()
		return Receipt{}, ErrRunActive
	}
	h.activities[runID] = activity
	h.activityMu.Unlock()
	defer func() {
		cancel()
		h.activityMu.Lock()
		delete(h.activities, runID)
		h.activityMu.Unlock()
		lease.Release()
		close(activity.done)
	}()
	return execute(runCtx)
}

func (h *TurnHost) StopExecution(ctx context.Context, runID string) error {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("Run ID is required")
	}
	h.activityMu.Lock()
	activity := h.activities[runID]
	h.activityMu.Unlock()
	if activity == nil {
		return fmt.Errorf("Run %q has no active execution", runID)
	}
	activity.cancel()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-activity.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *TurnHost) acquireRunLease(runID string) (*agent.SessionLease, error) {
	path := filepath.Join(h.dependencies.CandidateRoot, ".run-leases", runID+".jsonl")
	lease, err := agent.TryAcquireSessionLease(path)
	if errors.Is(err, agent.ErrSessionLeaseHeld) {
		return nil, fmt.Errorf("%w: %s", ErrRunActive, runID)
	}
	if err != nil {
		return nil, fmt.Errorf("acquire Run execution lease: %w", err)
	}
	return lease, nil
}
