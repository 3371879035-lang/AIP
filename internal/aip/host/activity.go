package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"reasonix/internal/agent"
)

var ErrRunActive = errors.New("AIP Run already has an active execution owner")
var ErrRunNotActive = errors.New("AIP Run has no active execution owner")

type runActivity struct {
	conversationID string
	cancel         context.CancelFunc
	done           chan struct{}
	acceptingInput bool
}

func (h *TurnHost) executeWithActivity(ctx context.Context, conversationID, runID string, execute func(context.Context) (Receipt, error)) (Receipt, error) {
	lease, err := h.acquireRunLease(runID)
	if err != nil {
		return Receipt{}, err
	}
	return h.executeWithAcquiredActivity(ctx, conversationID, runID, lease, execute)
}

func (h *TurnHost) executeWithAcquiredActivity(ctx context.Context, conversationID, runID string, lease *agent.SessionLease, execute func(context.Context) (Receipt, error)) (Receipt, error) {
	if lease == nil {
		return Receipt{}, fmt.Errorf("Run execution lease is required")
	}
	runCtx, cancel := context.WithCancel(ctx)
	activity := &runActivity{conversationID: conversationID, cancel: cancel, done: make(chan struct{})}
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

func (h *TurnHost) acquireConversationLease(ctx context.Context, conversationID string) (*agent.SessionLease, error) {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return nil, fmt.Errorf("conversation ID is required")
	}
	digest := sha256.Sum256([]byte(conversationID))
	path := filepath.Join(h.dependencies.CandidateRoot, ".conversation-leases", hex.EncodeToString(digest[:])+".jsonl")
	return waitForTurnLease(ctx, path, "conversation")
}

// Keep the request lease protocol for older hosts that resume without a
// conversation lease. Both scopes reuse the same cancellable acquisition.
func (h *TurnHost) acquireRequestLease(ctx context.Context, conversationID, requestID string) (*agent.SessionLease, error) {
	conversationID = strings.TrimSpace(conversationID)
	requestID = strings.TrimSpace(requestID)
	if conversationID == "" || requestID == "" {
		return nil, fmt.Errorf("conversation and request IDs are required")
	}
	digest := sha256.Sum256([]byte(conversationID + "\x00" + requestID))
	path := filepath.Join(h.dependencies.CandidateRoot, ".request-leases", hex.EncodeToString(digest[:])+".jsonl")
	return waitForTurnLease(ctx, path, "request")
}

func waitForTurnLease(ctx context.Context, path, scope string) (*agent.SessionLease, error) {
	for {
		lease, err := agent.TryAcquireSessionLease(path)
		if err == nil {
			return lease, nil
		}
		if !errors.Is(err, agent.ErrSessionLeaseHeld) {
			return nil, fmt.Errorf("acquire AIP %s lease: %w", scope, err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (h *TurnHost) StopExecution(ctx context.Context, conversationID, runID string) error {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return fmt.Errorf("conversation ID is required")
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("Run ID is required")
	}
	h.activityMu.Lock()
	activity := h.activities[runID]
	h.activityMu.Unlock()
	if activity == nil {
		return fmt.Errorf("%w: %s", ErrRunNotActive, runID)
	}
	if activity.conversationID != conversationID {
		return fmt.Errorf("Run %q belongs to another conversation", runID)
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
