package host

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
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
	return h.inspectRun(cancelled)
}

// ApplyDelivery publishes the latest authenticated candidate into the Run's
// source workspace. The worker cannot invoke this path: AIP reopens the
// persisted Run, Authority, Acceptance, and Delivery records and applies only
// the resulting authenticated change set.
func (h *TurnHost) ApplyDelivery(ctx context.Context, conversationID, runID, deliveryID string) (Receipt, error) {
	return h.applyDelivery(ctx, conversationID, runID, deliveryID, false)
}

// Only user-selected work can supply backup identities, never the renderer or a Worker.
func (h *TurnHost) ExportBackups(conversationID, runID, deliveryID, parent string) (string, error) {
	run, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, runID)
	if err != nil {
		return "", err
	}
	if run.ConversationID() != conversationID || !slices.Contains(run.DeliveryRecordIDs(), deliveryID) {
		return "", fmt.Errorf("找不到属于本次对话的交付记录")
	}
	delivery, err := h.dependencies.Store.LoadDelivery(h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, runID, deliveryID)
	if err != nil {
		return "", err
	}
	return delivery.ExportBackups(parent)
}

func (h *TurnHost) automaticApplicationSelected(run work.RunRecord, contract work.TaskContractRevision, grant authority.Grant) (bool, error) {
	if h.dependencies.ApplyManager == nil || !grant.Allows(authority.AutomaticDelivery) {
		return false, nil
	}
	candidateOnly := contract.Draft().CandidateOnly
	if owner, ok := h.dependencies.Decider.(workInputOwner); ok {
		var err error
		candidateOnly, err = owner.DeliveryPreference(run.ConversationID(), run.ID(), contract.ID(), candidateOnly)
		if err != nil {
			return false, err
		}
	}
	return !candidateOnly, nil
}

func (h *TurnHost) applyDelivery(ctx context.Context, conversationID, runID, deliveryID string, automatic bool) (Receipt, error) {
	if h == nil || h.dependencies.ApplyManager == nil {
		return Receipt{}, fmt.Errorf("AIP Delivery application is unavailable")
	}
	conversationID = strings.TrimSpace(conversationID)
	runID = strings.TrimSpace(runID)
	deliveryID = strings.TrimSpace(deliveryID)
	if conversationID == "" || runID == "" || deliveryID == "" {
		return Receipt{}, fmt.Errorf("conversation ID, Run ID, and Delivery ID are required")
	}
	return h.executeWithActivity(ctx, conversationID, runID, func(runCtx context.Context) (Receipt, error) {
		run, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, runID)
		if err != nil {
			return Receipt{}, fmt.Errorf("restore Run for Delivery application: %w", err)
		}
		if run.ConversationID() != conversationID {
			return Receipt{}, fmt.Errorf("Run %q belongs to another conversation", runID)
		}
		grant, err := h.dependencies.Store.LoadAuthority(h.dependencies.AuthorityGovernor, h.dependencies.WorkGovernor, runID)
		if err != nil {
			return Receipt{}, fmt.Errorf("restore AIP Authority: %w", err)
		}
		if automatic && run.Status() != work.RunCompleted {
			return h.inspectRun(run)
		}
		if automatic {
			contract, err := h.dependencies.Store.LoadCurrentTaskContract(h.dependencies.WorkGovernor, runID)
			if err != nil {
				return Receipt{}, fmt.Errorf("restore delivery preference: %w", err)
			}
			selected, err := h.automaticApplicationSelected(run, contract, grant)
			if err != nil {
				return Receipt{}, fmt.Errorf("restore current delivery preference: %w", err)
			}
			if !selected {
				return h.inspectRun(run)
			}
		}
		deliveryIDs := run.DeliveryRecordIDs()
		if len(deliveryIDs) == 0 || deliveryIDs[len(deliveryIDs)-1] != deliveryID {
			return Receipt{}, fmt.Errorf("Delivery %q is not the current Delivery for Run %q", deliveryID, runID)
		}
		attemptIDs := run.AttemptIDs()
		if len(attemptIDs) == 0 {
			return Receipt{}, fmt.Errorf("Run has no candidate Attempt")
		}
		attempt, err := h.dependencies.Store.LoadAttempt(h.dependencies.WorkGovernor, runID, len(attemptIDs))
		if err != nil {
			return Receipt{}, fmt.Errorf("restore candidate Attempt: %w", err)
		}
		candidate, err := work.NewCandidateFactory().RestoreSealed(run, attempt)
		if err != nil {
			return Receipt{}, fmt.Errorf("restore sealed candidate: %w", err)
		}
		delivery, err := h.dependencies.Store.LoadDelivery(
			h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, runID, deliveryID,
		)
		if err != nil {
			return Receipt{}, fmt.Errorf("restore Delivery: %w", err)
		}
		if err := h.events.publish(Event{
			ConversationID: conversationID, RunID: runID, AttemptID: attempt.ID(), DeliveryID: delivery.ID(),
			Kind: EventDeliveryApplying, Public: "Applying the selected result to the project.",
		}); err != nil {
			return Receipt{}, fmt.Errorf("publish Delivery application start: %w", err)
		}
		applied, err := h.dependencies.ApplyManager.Apply(
			runCtx, h.dependencies.OutcomeGovernor, run, attempt, candidate, grant, delivery,
		)
		if err != nil {
			_ = h.events.publish(Event{
				ConversationID: conversationID, RunID: runID, AttemptID: attempt.ID(), DeliveryID: delivery.ID(),
				Kind: EventDeliveryInterrupted, Public: "Result application stopped; recorded progress is available to continue.",
			})
			return Receipt{}, fmt.Errorf("apply Delivery: %w", err)
		}
		kind, public := EventDeliveryInterrupted, "Result application is incomplete; recorded progress is available to continue."
		if applied.Status() == outcome.Delivered {
			kind, public = EventDeliveryDelivered, "The selected result was applied to the project."
		} else {
			var conflicts []string
			for _, item := range applied.ApplicationItems() {
				if item.State == outcome.ApplicationConflicted {
					conflicts = append(conflicts, item.Path)
				}
			}
			if len(conflicts) != 0 {
				sort.Strings(conflicts)
				kind, public = EventDeliveryConflict, "The project changed after this result was prepared; preserved conflicts: "+strings.Join(conflicts, ", ")
			}
		}
		if err := h.events.publish(Event{
			ConversationID: conversationID, RunID: runID, AttemptID: attempt.ID(), DeliveryID: applied.ID(),
			Kind: kind, Public: public,
		}); err != nil {
			return Receipt{}, fmt.Errorf("publish Delivery application result: %w", err)
		}
		return h.inspectRun(run)
	})
}
