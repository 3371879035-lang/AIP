package host

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

// An Attempt-local cursor restored from the existing Evidence ledger, not
// another task or permission state. A pause does not erase observed failures.
type repairReview struct {
	host     *TurnHost
	contract work.TaskContractRevision
	run      work.RunRecord
	attempt  work.AttemptRecord
	previous []outcome.EvidenceRecord
	evidence []outcome.EvidenceRecord
	stopped  error
	sequence int
}

func (r *repairReview) observe(ctx context.Context, checkpoint execution.RepairCheckpoint) (note string, err error) {
	defer func() { r.stopped = err }()
	records := r.evidence
	if r.sequence == 0 && r.attempt.Version() > 1 {
		history, err := r.host.dependencies.Store.LoadAttemptEvidence(r.host.dependencies.OutcomeGovernor, r.host.dependencies.WorkGovernor, r.run.ID(), r.attempt.Sequence())
		if err != nil {
			return "", err
		}
		records = history
		for _, record := range history {
			if fact, ok := record.ExecutionFact(); ok && fact.RepairCheckpoint != nil && fact.RepairCheckpoint.Sequence > r.sequence {
				r.sequence = fact.RepairCheckpoint.Sequence
				r.previous = []outcome.EvidenceRecord{record}
			}
		}
	}
	checkpoint.Sequence = r.sequence + 1
	// Persist already observed facts even if cancellation arrives now. Only this
	// bounded journal write survives cancellation, never model or tool execution.
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	current, err := r.host.recordExecutionEvidence(persistCtx, r.contract, r.run, r.attempt, execution.Fact{Kind: execution.FactRepairCheckpoint, RepairCheckpoint: &checkpoint})
	cancel()
	if err != nil {
		return "", err
	}
	r.sequence++
	r.evidence = append(r.evidence, current...)
	previous := r.previous
	r.previous = current
	if len(previous) == 0 || newRepairSeries(previous[0], checkpoint, records) {
		return "", nil
	}
	request, err := diagnosis.NewCheckpointRequest(r.contract, r.run, r.attempt, previous, current)
	if err != nil {
		return "", err
	}
	record, err := r.host.diagnoseRepair(ctx, r.contract, r.run, r.attempt, request)
	if err != nil {
		return "", err
	}
	r.evidence = append(r.evidence, record)
	result, _ := record.RepairDiagnosis()
	return "Independent repair review, not new authority: " + string(result.Scope) + "\n" + result.Explanation + "\n" + result.NextStep +
		"\nReconsider the queued actions using these findings. This is advice, not a prescribed implementation. Decide whether to inspect, change the approach, repair, or report a remaining prerequisite. The confirmed goal and permissions remain unchanged.", nil
}

// A different exit after a successful process need not be a failed repair.
// Start a fresh pair for unrelated changes or a previously reviewed failure.
// Keep identical failures together even if another command succeeded.
func newRepairSeries(previous outcome.EvidenceRecord, next execution.RepairCheckpoint, records []outcome.EvidenceRecord) bool {
	if !next.InterveningSuccess || !next.Failure.ExitObserved {
		return false
	}
	prior, _ := previous.ExecutionFact()
	if prior.RepairCheckpoint.Failure == next.Failure {
		return false
	}
	for _, record := range records {
		if result, ok := record.RepairDiagnosis(); ok && len(result.EvidenceIDs) == 2 && result.EvidenceIDs[1] == previous.ID() {
			return true
		}
	}
	changed := make(map[string]bool, len(prior.RepairCheckpoint.Changes))
	for _, change := range prior.RepairCheckpoint.Changes {
		changed[change.Path] = true
	}
	return !slices.ContainsFunc(next.Changes, func(change execution.FileChange) bool { return changed[change.Path] })
}

// Select the latest failure pair before restoring or requesting its diagnosis.
// Live checkpoints and terminal failures share one authenticated ledger scan.
func (h *TurnHost) restoreRepairReview(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, latest work.AttemptRecord, history []work.AttemptRecord) (*outcome.RepairDiagnosis, error) {
	for len(history) != 0 && history[0].ContractRevisionID() != contract.ID() {
		history = history[1:]
	}
	if len(history) == 0 {
		return nil, nil
	}
	byAttempt := make([][]outcome.EvidenceRecord, len(history))
	sequences := make([]int, len(history))
	indices := make(map[string]int, len(history))
	var finished []int
	for i, attempt := range history {
		sequences[i], indices[attempt.ID()] = attempt.Sequence(), i
		if attempt.Status() == work.AttemptFailed || attempt.Status() == work.AttemptSucceeded {
			finished = append(finished, i)
		}
	}
	records, err := h.dependencies.Store.LoadAttemptEvidence(h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run.ID(), sequences...)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		i := indices[record.AttemptID()]
		byAttempt[i] = append(byAttempt[i], record)
	}
	for index := len(history) - 1; index >= 0; index-- {
		var request diagnosis.Request
		var attemptIDs, checkpointIDs []string
		// A terminal failure covers the whole Attempt and takes precedence over
		// its earlier live checkpoints. Setup interruptions are not failures.
		if len(finished) >= 2 && index == finished[len(finished)-1] {
			previous := finished[len(finished)-2]
			var err error
			request, err = diagnosis.NewRequest(contract,
				diagnosis.AttemptFacts{Attempt: history[previous], Evidence: byAttempt[previous]},
				diagnosis.AttemptFacts{Attempt: history[index], Evidence: byAttempt[index]},
				history[previous+1:index]...)
			if err == nil {
				attemptIDs = []string{history[previous].ID(), history[index].ID()}
			} else if !errors.Is(err, diagnosis.ErrNoRepairSequence) {
				return nil, fmt.Errorf("build Repair diagnosis: %w", err)
			}
		}
		if len(attemptIDs) == 0 {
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
			for i := len(checkpoints) - 1; i > 0; i-- {
				next, _ := checkpoints[i].ExecutionFact()
				if newRepairSeries(checkpoints[i-1], *next.RepairCheckpoint, byAttempt[index]) {
					return nil, nil
				}
				var err error
				request, err = diagnosis.NewCheckpointRequest(contract, run, history[index], checkpoints[i-1:i], checkpoints[i:i+1])
				if err != nil {
					return nil, err
				}
				attemptIDs = []string{history[index].ID()}
				checkpointIDs = []string{checkpoints[i-1].ID(), checkpoints[i].ID()}
				break
			}
		}
		if len(attemptIDs) == 0 {
			continue
		}
		// Reuse the groups in attempt-then-record order without flattening them.
		for _, items := range byAttempt {
			for _, record := range items {
				if result, ok := record.RepairDiagnosis(); ok && slices.Equal(result.AttemptIDs, attemptIDs) {
					if checkpointIDs != nil && !slices.Equal(result.EvidenceIDs, checkpointIDs) {
						continue
					}
					if err := request.ValidateResult(result); err != nil {
						return nil, fmt.Errorf("validate persisted Repair diagnosis: %w", err)
					}
					return &result, nil
				}
			}
		}
		record, err := h.diagnoseRepair(ctx, contract, run, latest, request)
		if err != nil {
			return nil, err
		}
		result, _ := record.RepairDiagnosis()
		return &result, nil
	}
	return nil, nil
}

func (h *TurnHost) diagnoseRepair(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, request diagnosis.Request) (outcome.EvidenceRecord, error) {
	attempts, err := h.dependencies.Store.LoadAttempts(h.dependencies.WorkGovernor, run.ID(), 1, attempt.Sequence())
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	var history []diagnosis.AttemptFacts
	var sequences []int
	indices := make(map[string]int)
	for _, previous := range attempts {
		if previous.ContractIdentity() == contract.Identity() {
			indices[previous.ID()] = len(history)
			history = append(history, diagnosis.AttemptFacts{Attempt: previous})
			sequences = append(sequences, previous.Sequence())
		}
	}
	records, err := h.dependencies.Store.LoadAttemptEvidence(h.dependencies.OutcomeGovernor, h.dependencies.WorkGovernor, run.ID(), sequences...)
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	for _, record := range records {
		i := indices[record.AttemptID()]
		history[i].Evidence = append(history[i].Evidence, record)
	}
	request, err = request.WithHistory(history)
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	source := outcome.VerifyRequest{Run: run, Contract: contract}
	if err := h.inspectionUserRequests(&source); err != nil {
		return outcome.EvidenceRecord{}, err
	}
	request = request.WithTaskRequests(source.TaskRequests)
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
