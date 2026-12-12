package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/presentation"
	"reasonix/internal/aip/work"
)

// Rebuild status from the work records so conversation history never becomes
// a second owner of task state. Only this conversation's current workspace is exposed.
func (h *TurnHost) interactionWorkContext(ctx context.Context, request interaction.Request) (string, error) {
	if request.Workspace == "" {
		return "", nil
	}
	workspace, err := os.Stat(request.Workspace)
	if err != nil {
		return "", err
	}
	ids, err := h.dependencies.Store.ListRunIDs(ctx)
	if err != nil {
		return "", err
	}
	var receipts []Receipt
	for _, id := range ids {
		run, contract, err := h.dependencies.Store.LoadRunWithContract(h.dependencies.WorkGovernor, id)
		if err != nil {
			return "", err
		}
		if run.ConversationID() != request.ConversationID {
			continue
		}
		source, err := os.Stat(run.SourceWorkspace())
		if err != nil || !os.SameFile(source, workspace) {
			continue
		}
		receipt, err := h.inspectRun(run)
		if err != nil {
			return "", err
		}
		receipt.View.Report = "" // Already present in the conversation, not a new work-state fact.
		draft := contract.Draft()
		receipt.Understanding = &draft
		receipts = append(receipts, receipt)
	}
	if len(receipts) == 0 {
		return "", nil
	}
	data, err := json.Marshal(receipts)
	return string(data), err
}

type conversationHistoryReader interface {
	History(string) ([]interaction.HistoryItem, error)
}

// Original user text is a separate source from the model's task interpretation.
// Project it from its existing owner; never copy worker explanations or memory.
func (h *TurnHost) inspectionUserRequests(request *outcome.VerifyRequest) error {
	run, contract := request.Run, request.Contract
	if _, ok := h.dependencies.Decider.(conversationHistoryReader); !ok {
		return nil // Direct contract callers have no parent conversation.
	}
	items, err := h.ConversationHistory(run.ConversationID())
	if err != nil {
		return err
	}
	initial := slices.IndexFunc(items, func(item interaction.HistoryItem) bool {
		return item.TurnID == run.TurnID() && item.RequestID == run.RequestID() && item.Disposition == interaction.Run
	})
	if initial < 0 {
		return fmt.Errorf("inspection has no original Run request")
	}
	end := initial
	if contract.Revision() > 1 {
		previous, err := h.dependencies.Store.LoadTaskContract(h.dependencies.WorkGovernor, run.ID(), contract.Revision()-1)
		if err != nil {
			return err
		}
		end = -1
		for index := initial + 1; index < len(items); index++ {
			item := items[index]
			if item.Disposition == interaction.Continue && item.RunID == run.ID() && item.BaseContractID == previous.ID() &&
				item.Contract != nil && reflect.DeepEqual(*item.Contract, contract.Draft()) {
				end = index
				break
			}
		}
		if end < 0 {
			return fmt.Errorf("inspection has no current task revision request")
		}
	}
	start := initial
	related := map[string]bool{run.ID(): true}
	for previousID := run.PreviousRunID(); previousID != ""; {
		if related[previousID] {
			return fmt.Errorf("cyclic completed-work association")
		}
		previous, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, previousID)
		if err != nil {
			return err
		}
		if previous.ConversationID() != run.ConversationID() || previous.SourceWorkspace() != run.SourceWorkspace() {
			return fmt.Errorf("completed-work association changed conversation or workspace")
		}
		related[previousID] = true
		for index := 0; index < start; index++ {
			if items[index].TurnID == previous.TurnID() && items[index].RequestID == previous.RequestID() {
				start = index
				break
			}
		}
		previousID = previous.PreviousRunID()
	}
	for start > 0 && items[start-1].Disposition != interaction.Run {
		start--
	}
	var requests, taskRequests []string
	inRun := true
	for index := start; index < len(items); index++ {
		item := items[index]
		if index > initial && item.Disposition == interaction.Run {
			inRun = false
		} else if item.RunID == run.ID() && item.Disposition == interaction.Continue {
			inRun = true
		}
		if item.PendingInput || item.PendingUnderstanding || strings.TrimSpace(item.UserInput) == "" ||
			(item.RunID != "" && !related[item.RunID]) || (index > initial && item.Disposition == interaction.Run) || (item.RunID == "" && !inRun) {
			continue
		}
		if index > end && (item.RunID != run.ID() || item.Contract != nil ||
			(item.Disposition != interaction.Continue && item.Sequence != 0)) {
			continue
		}
		requests = append(requests, item.UserInput)
		if index >= end {
			taskRequests = append(taskRequests, item.UserInput)
		}
	}
	if len(taskRequests) == 0 {
		return fmt.Errorf("inspection has no current user task request")
	}
	request.UserRequests, request.TaskRequests = requests, taskRequests
	request.ConfirmedUnderstanding = items[end].ConfirmedUnderstanding
	return nil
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
	conversationID = strings.TrimSpace(conversationID)
	items, err := reader.History(conversationID)
	if err != nil || !slices.ContainsFunc(items, func(item interaction.HistoryItem) bool {
		return item.Disposition == interaction.Run && item.RunID == "" || item.Disposition == interaction.Continue
	}) {
		return items, err
	}
	// Resolve work identity from its owner; never persist Run state in chat.
	ids, err := h.dependencies.Store.ListRunIDs(context.Background())
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		run, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, id)
		if err != nil {
			return nil, err
		}
		if run.ConversationID() != conversationID {
			continue
		}
		for index, item := range items {
			followup := item.Disposition == interaction.Continue && run.PreviousRunID() != "" && item.RunID == run.PreviousRunID()
			if (item.Disposition != interaction.Run && !followup) || item.RequestID != run.RequestID() {
				continue
			}
			if item.TurnID != run.TurnID() || (item.RunID != "" && item.RunID != run.ID() && !followup) {
				return nil, fmt.Errorf("conversation turn conflicts with its Run identity")
			}
			items[index].RunID = run.ID()
			if followup {
				items[index].Disposition, items[index].BaseContractID = interaction.Run, ""
			}
		}
	}
	return items, nil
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
	return h.inspectRun(run)
}

// Internal callers already hold an authenticated Run; external queries must
// pass the conversation ownership check in InspectRun first.
func (h *TurnHost) inspectRun(run work.RunRecord) (Receipt, error) {
	delivery, acceptance, records, err := h.dependencies.Store.LoadRunOutcome(h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run)
	if err != nil {
		return Receipt{}, err
	}
	acceptanceID := ""
	attemptIDs := run.AttemptIDs()
	olderDelivery := delivery != nil && len(attemptIDs) != 0 && delivery.AttemptID() != attemptIDs[len(attemptIDs)-1]
	verification := outcome.Unverified
	var evidenceIDs []string
	var limits []string
	if acceptance != nil {
		acceptanceID = acceptance.ID()
		verification = acceptance.Strength()
		evidenceIDs = acceptance.EvidenceIDs()
		limits = acceptance.UnmetConditions()
	}
	currentDelivery := delivery
	if olderDelivery {
		currentDelivery = nil
	}
	view, err := presentation.Project(run, verification, currentDelivery, evidenceIDs)
	if err != nil {
		return Receipt{}, fmt.Errorf("project Run: %w", err)
	}
	if acceptanceID != "" {
		view.Limits = limits
	}
	if len(attemptIDs) != 0 {
		for _, record := range records {
			// An interrupted and a finished execution can share one Attempt.
			// After assessment only the sealed candidate can describe the result;
			// lexical evidence IDs do not encode execution order.
			if acceptance != nil && record.CandidateID() == "" {
				continue
			}
			if fact, ok := record.ExecutionFact(); ok && fact.WorkerOutput != nil {
				view.Report = fact.WorkerOutput.Text
			}
		}
		if acceptanceID == "" {
			for _, record := range records {
				evidenceIDs = append(evidenceIDs, record.ID())
			}
			view.TechnicalDetailAvailable = len(evidenceIDs) != 0
		}
	}
	if olderDelivery {
		view.Candidate = delivery.CandidatePath()
		view.Summary += " 保留的结果来自上一次尝试，本次工作尚未验收。"
		view.RequiredNext = "继续当前任务，再验证本次结果。"
		view.TechnicalDetailAvailable = true
	}
	if run.Status() == work.RunBlocked {
		for _, record := range records {
			if diagnosis, ok := record.RepairDiagnosis(); ok && diagnosis.Scope == outcome.RepairSemantic {
				view, err = presentation.ProjectRepairDiagnosis(run, diagnosis, view)
				if err != nil {
					return Receipt{}, fmt.Errorf("project current repair diagnosis: %w", err)
				}
				break
			}
		}
	}
	receipt := Receipt{
		Disposition: interaction.Run, Message: view.Summary, RunID: run.ID(),
		ContractRevisionID: run.ContractRevisionID(),
		RunStatus:          run.Status(), Verification: verification, Delivery: outcome.DeliveryNone,
		EvidenceIDs: evidenceIDs, AcceptanceID: acceptanceID, View: &view,
	}
	if len(attemptIDs) != 0 {
		receipt.AttemptID = attemptIDs[len(attemptIDs)-1]
	}
	if delivery != nil {
		receipt.OutcomeAttemptID = delivery.AttemptID()
		receipt.DeliveryID = delivery.ID()
		receipt.Delivery = delivery.Status()
	}
	return receipt, nil
}
