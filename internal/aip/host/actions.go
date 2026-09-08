package host

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/presentation"
)

// CancelRun records an explicit user decision to end the whole Run. Active
// execution must first be stopped so an execution interruption cannot be
// confused with a terminal cancellation.
func (h *TurnHost) CancelRun(ctx context.Context, conversationID, runID, reason string) (Receipt, error) {
	if h == nil {
		return Receipt{}, fmt.Errorf("AIP TurnHost is required")
	}
	runID = strings.TrimSpace(runID)
	conversationID = strings.TrimSpace(conversationID)
	if runID == "" || conversationID == "" {
		return Receipt{}, fmt.Errorf("conversation ID and Run ID are required")
	}
	if err := h.StopExecution(ctx, conversationID, runID); err != nil && !errors.Is(err, ErrRunNotActive) {
		return Receipt{}, err
	}
	lease, err := h.acquireRunLease(runID)
	if err != nil {
		return Receipt{}, err
	}
	defer lease.Release()

	run, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, runID)
	if err != nil {
		return Receipt{}, fmt.Errorf("restore Run for cancellation: %w", err)
	}
	if run.ConversationID() != conversationID {
		return Receipt{}, fmt.Errorf("Run %q belongs to another conversation", runID)
	}
	cancelled, err := h.dependencies.WorkGovernor.CancelRun(run, reason, h.now())
	if err != nil {
		return Receipt{}, fmt.Errorf("cancel Run: %w", err)
	}
	if err := h.dependencies.Store.SaveRun(ctx, run, cancelled); err != nil {
		return Receipt{}, fmt.Errorf("persist Run cancellation: %w", err)
	}
	view, err := presentation.Project(cancelled, outcome.Unverified, nil, nil)
	if err != nil {
		return Receipt{}, fmt.Errorf("project Run cancellation: %w", err)
	}
	return Receipt{
		Disposition:  interaction.Run,
		Message:      view.Summary,
		RunID:        cancelled.ID(),
		RunStatus:    cancelled.Status(),
		Verification: outcome.Unverified,
		Delivery:     outcome.DeliveryNone,
		View:         &view,
	}, nil
}
