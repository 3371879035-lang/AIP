package host

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/presentation"
	"reasonix/internal/aip/work"
)

// A turn-local cursor over the existing Evidence ledger, not another task or
// permission state. Only the AIP host decides whether execution continues.
type repairReview struct {
	host     *TurnHost
	contract work.TaskContractRevision
	run      work.RunRecord
	attempt  work.AttemptRecord
	previous []outcome.EvidenceRecord
	evidence []outcome.EvidenceRecord
	result   *outcome.RepairDiagnosis
	stopped  error
	sequence int
}

func (r *repairReview) observe(ctx context.Context, facts []execution.Fact) (note string, err error) {
	defer func() { r.stopped = err }()
	checkpoint := execution.RepairCheckpoint{Sequence: r.sequence + 1}
	for _, fact := range facts {
		if fact.FileChange != nil {
			checkpoint.Changes = append(checkpoint.Changes, *fact.FileChange)
		}
		if fact.ToolResult != nil {
			checkpoint.Failure = *fact.ToolResult
		}
	}
	// Persist already observed facts even if cancellation arrives now. Only this
	// bounded journal write survives cancellation, never model or tool execution.
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	record, err := r.host.recordExecutionEvidence(persistCtx, r.contract, r.run, r.attempt, execution.Fact{Kind: execution.FactRepairCheckpoint, RepairCheckpoint: &checkpoint})
	cancel()
	if err != nil {
		return "", err
	}
	r.sequence++
	current := []outcome.EvidenceRecord{record}
	r.evidence = append(r.evidence, record)
	previous := r.previous
	r.previous = current
	if len(previous) == 0 {
		return "", nil
	}
	request, err := diagnosis.NewCheckpointRequest(r.contract, r.run, r.attempt, previous, current)
	if errors.Is(err, diagnosis.ErrFailuresDiffer) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if r.result != nil {
		return "", fmt.Errorf("the diagnosed repair did not resolve the repeated failure")
	}
	record, err = r.host.diagnoseRepair(ctx, r.contract, r.run, r.attempt, request)
	if err != nil {
		return "", err
	}
	r.evidence = append(r.evidence, record)
	result, _ := record.RepairDiagnosis()
	r.result = &result
	if result.Scope != outcome.RepairLocal && result.Scope != outcome.RepairStructural {
		return "", fmt.Errorf("repair review requires attention: %s", result.Scope)
	}
	return "Independent repair review, not new authority: " + string(result.Scope) + "\n" + result.Explanation + "\n" + result.NextStep +
		"\nReconsider the queued actions using these findings before another change. The confirmed goal and permissions remain unchanged.", nil
}

// Reconstruct a pending live review from the existing evidence ledger before
// starting another Attempt. A provider outage/cancel cannot erase the obligation.
func (h *TurnHost) restoreRepairReview(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, latest work.AttemptRecord, history []work.AttemptRecord) (*outcome.RepairDiagnosis, []string, error) {
	byAttempt := make([][]outcome.EvidenceRecord, len(history))
	var records []outcome.EvidenceRecord
	for i, attempt := range history {
		items, err := h.dependencies.Store.LoadAttemptEvidence(h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run.ID(), attempt.Sequence())
		if err != nil {
			return nil, nil, err
		}
		byAttempt[i] = items
		records = append(records, items...)
	}
	for index := len(history) - 1; index >= 0; index-- {
		var checkpoints []outcome.EvidenceRecord
		for _, record := range byAttempt[index] {
			if fact, ok := record.ExecutionFact(); ok && fact.RepairCheckpoint != nil {
				checkpoints = append(checkpoints, record)
			}
		}
		sort.Slice(checkpoints, func(i, j int) bool {
			a, _ := checkpoints[i].ExecutionFact()
			b, _ := checkpoints[j].ExecutionFact()
			return a.RepairCheckpoint.Sequence < b.RepairCheckpoint.Sequence
		})
		for i := 1; i < len(checkpoints); i++ {
			request, err := diagnosis.NewCheckpointRequest(contract, run, history[index], checkpoints[i-1:i], checkpoints[i:i+1])
			if errors.Is(err, diagnosis.ErrFailuresDiffer) {
				continue
			}
			if err != nil {
				return nil, nil, err
			}
			for _, record := range records {
				if result, ok := record.RepairDiagnosis(); ok && len(result.AttemptIDs) == 1 && result.AttemptIDs[0] == history[index].ID() {
					if err := request.ValidateResult(result); err != nil {
						return nil, nil, err
					}
					return &result, evidenceIDs(records), nil
				}
			}
			record, err := h.diagnoseRepair(ctx, contract, run, latest, request)
			if err != nil {
				return nil, nil, err
			}
			result, _ := record.RepairDiagnosis()
			return &result, evidenceIDs(append(records, record)), nil
		}
	}
	return nil, nil, nil
}

func (h *TurnHost) diagnoseRepair(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, request diagnosis.Request) (outcome.EvidenceRecord, error) {
	result, err := h.dependencies.Diagnoser.Diagnose(ctx, request)
	if err != nil {
		return outcome.EvidenceRecord{}, fmt.Errorf("diagnose repeated failure: %w", err)
	}
	if err := request.ValidateResult(result); err != nil {
		return outcome.EvidenceRecord{}, err
	}
	id, err := h.nextID("evidence")
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	record, err := h.dependencies.OutcomeGovernor.RecordRepairDiagnosis(id, contract, run, attempt, result)
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	if err := h.dependencies.Store.SaveEvidence(ctx, contract, run, attempt, record); err != nil {
		return outcome.EvidenceRecord{}, err
	}
	return record, nil
}

func (h *TurnHost) finishRepairReview(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, facts []execution.Fact, review *repairReview) (Receipt, error) {
	receipt, err := h.finishInterruptedAttempt(ctx, contract, run, attempt, facts, "independent repair review needs attention")
	if err != nil {
		return Receipt{}, err
	}
	blocked, err := h.dependencies.Store.LoadRun(h.dependencies.WorkGovernor, run.ID())
	if err != nil {
		return Receipt{}, err
	}
	receipt.EvidenceIDs = append(evidenceIDs(review.evidence), receipt.EvidenceIDs...)
	view, err := presentation.Project(blocked, outcome.Unverified, nil, receipt.EvidenceIDs)
	if review.result != nil {
		if review.result.Scope == outcome.RepairLocal || review.result.Scope == outcome.RepairStructural {
			view, err = presentation.ProjectRepairExhausted(blocked, receipt.EvidenceIDs)
		} else {
			view, err = presentation.ProjectRepairDiagnosis(blocked, *review.result, receipt.EvidenceIDs)
		}
	}
	if err != nil {
		return Receipt{}, err
	}
	receipt.View, receipt.Message = &view, view.Summary
	return receipt, nil
}
