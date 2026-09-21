package host

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/presentation"
)

type conversationHistoryReader interface {
	History(string) ([]interaction.HistoryItem, error)
}

// ConversationHistory returns validated user-facing turn records, never the
// provider's private reasoning or tool transcript.
func (h *TurnHost) ConversationHistory(conversationID string) ([]interaction.HistoryItem, error) {
	if h == nil {
		return nil, fmt.Errorf("AIP TurnHost is required")
	}
	reader, ok := h.dependencies.Decider.(conversationHistoryReader)
	if !ok {
		return nil, fmt.Errorf("AIP conversation history is unavailable")
	}
	return reader.History(strings.TrimSpace(conversationID))
}

// InspectRun projects the current authoritative records without changing the
// Run or starting execution.
func (h *TurnHost) InspectRun(conversationID, runID string) (Receipt, error) {
	if h == nil {
		return Receipt{}, fmt.Errorf("AIP TurnHost is required")
	}
	runID = strings.TrimSpace(runID)
	conversationID = strings.TrimSpace(conversationID)
	if runID == "" || conversationID == "" {
		return Receipt{}, fmt.Errorf("conversation ID and Run ID are required")
	}
	run, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, runID)
	if err != nil {
		return Receipt{}, fmt.Errorf("load Run: %w", err)
	}
	if run.ConversationID() != conversationID {
		return Receipt{}, fmt.Errorf("Run %q belongs to another conversation", runID)
	}
	var delivery *outcome.DeliveryRecord
	deliveryIDs := run.DeliveryRecordIDs()
	if len(deliveryIDs) != 0 {
		loaded, loadErr := h.dependencies.Store.LoadDelivery(
			h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run.ID(), deliveryIDs[len(deliveryIDs)-1],
		)
		if loadErr != nil {
			return Receipt{}, fmt.Errorf("load Delivery: %w", loadErr)
		}
		delivery = &loaded
	}
	acceptanceID := run.AcceptanceID()
	if acceptanceID == "" && delivery != nil {
		// Blocked work can still have an assessed candidate available for delivery.
		acceptanceID = delivery.AcceptanceID()
	}
	verification := outcome.Unverified
	var evidenceIDs []string
	var limits []string
	if acceptanceID != "" {
		acceptance, loadErr := h.dependencies.Store.LoadAcceptance(
			h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run.ID(), acceptanceID,
		)
		if loadErr != nil {
			return Receipt{}, fmt.Errorf("load Acceptance: %w", loadErr)
		}
		verification = acceptance.Strength()
		evidenceIDs = acceptance.EvidenceIDs()
		limits = acceptance.UnmetConditions()
	}
	view, err := presentation.Project(run, verification, delivery, evidenceIDs)
	if err != nil {
		return Receipt{}, fmt.Errorf("project Run: %w", err)
	}
	if acceptanceID != "" {
		view.Limits = limits
	}
	receipt := Receipt{
		Disposition: interaction.Run, Message: view.Summary, RunID: run.ID(),
		RunStatus: run.Status(), Verification: verification, Delivery: outcome.DeliveryNone,
		EvidenceIDs: evidenceIDs, AcceptanceID: acceptanceID, View: &view,
	}
	attemptIDs := run.AttemptIDs()
	if len(attemptIDs) != 0 {
		receipt.AttemptID = attemptIDs[len(attemptIDs)-1]
	}
	if delivery != nil {
		receipt.DeliveryID = delivery.ID()
		receipt.Delivery = delivery.Status()
	}
	return receipt, nil
}
