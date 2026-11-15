// Package diagnosis builds a fact-isolated view of repeated implementation
// failures. It deliberately excludes the worker's narrative and private tool
// output so an earlier implementation story cannot authorize another patch.
package diagnosis

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/secrets"
)

var ErrNoRepairSequence = errors.New("different failures without two changed versions")

type AttemptFacts struct {
	Attempt  work.AttemptRecord
	Evidence []outcome.EvidenceRecord
}

type diagnosisAttempt struct {
	AttemptID   string   `json:"attempt_id"`
	Sequence    int      `json:"sequence"`
	Checkpoint  int      `json:"checkpoint_sequence,omitempty"`
	Failure     string   `json:"failure"`
	ToolOutput  string   `json:"failed_tool_output,omitempty"`
	PublicDiffs []string `json:"public_diffs,omitempty"`
	EvidenceIDs []string `json:"evidence_ids"`
}

type priorReview struct {
	ID          string              `json:"id"`
	Scope       outcome.RepairScope `json:"scope"`
	Hypothesis  string              `json:"hypothesis"`
	NextStep    string              `json:"suggested_next_step"`
	EvidenceIDs []string            `json:"evidence_ids"`
}

type repairHistory struct {
	Observations []diagnosisAttempt `json:"observations"`
	Reviews      []priorReview      `json:"reviews"`
}

type requestPayload struct {
	Task               work.ContractDraft   `json:"confirmed_task"`
	TaskRequests       []string             `json:"current_task_requests,omitempty"`
	Attempts           []diagnosisAttempt   `json:"failed_observations"`
	FailureFingerprint string               `json:"failure_fingerprint"`
	PatchMetrics       outcome.PatchMetrics `json:"patch_metrics"`
	History            *repairHistory       `json:"history,omitempty"`
}

// Request is constructed only from authenticated AIP records. Its payload is
// private so callers cannot append worker rationale before diagnosis.
type Request struct {
	payload     requestPayload
	attemptIDs  []string
	evidenceIDs []string
	latest      work.AttemptRecord
}

// WithTaskRequests receives the current user task source from the conversation
// owner, not execution messages or the worker's account of the goal.
func (r Request) WithTaskRequests(requests []string) Request {
	r.payload.TaskRequests = slices.Clone(requests)
	return r
}

// WithHistory projects the same authenticated ledger as the current pair. Old
// reviews are hypotheses linked to observations, never additional authority.
func (r Request) WithHistory(history []AttemptFacts) (Request, error) {
	prior := &repairHistory{}
	current := make(map[string]bool, len(r.evidenceIDs))
	for _, id := range r.evidenceIDs {
		current[id] = true
	}
	appendObservation := func(input AttemptFacts, checkpoint bool) error {
		view, err := publicAttempt(input, checkpoint, make(map[string]struct{}), &outcome.PatchMetrics{})
		if err != nil {
			return err
		}
		for _, id := range view.EvidenceIDs {
			if !current[id] {
				prior.Observations = append(prior.Observations, view)
				return nil
			}
		}
		return nil
	}
	for _, input := range history {
		a := input.Attempt
		if a.RunID() != r.latest.RunID() || a.RunLineageID() != r.latest.RunLineageID() ||
			a.ContractIdentity() != r.latest.ContractIdentity() || a.ContractRevisionID() != r.latest.ContractRevisionID() || a.Sequence() > r.latest.Sequence() {
			continue
		}
		var records, checkpoints []outcome.EvidenceRecord
		failed := a.Status() == work.AttemptFailed
		for _, record := range input.Evidence {
			if record.AttemptID() != a.ID() || record.ContractIdentity() != a.ContractIdentity() ||
				record.RunID() != a.RunID() || record.RunLineageID() != a.RunLineageID() {
				continue
			}
			records = append(records, record)
			if finding, ok := record.Finding(); ok && finding.Status == outcome.FindingFail {
				failed = true
			}
			if review, ok := record.RepairDiagnosis(); ok && !slices.Equal(review.EvidenceIDs, r.evidenceIDs) {
				prior.Reviews = append(prior.Reviews, priorReview{
					ID: record.ID(), Scope: review.Scope, Hypothesis: secrets.Redact(review.Explanation),
					NextStep: secrets.Redact(review.NextStep), EvidenceIDs: review.EvidenceIDs,
				})
			}
			if fact, ok := record.ExecutionFact(); ok && fact.RepairCheckpoint != nil {
				checkpoints = append(checkpoints, record)
			}
		}
		sort.Slice(checkpoints, func(i, j int) bool {
			first, _ := checkpoints[i].ExecutionFact()
			second, _ := checkpoints[j].ExecutionFact()
			return first.RepairCheckpoint.Sequence < second.RepairCheckpoint.Sequence
		})
		for _, record := range checkpoints {
			if err := appendObservation(AttemptFacts{Attempt: a, Evidence: []outcome.EvidenceRecord{record}}, true); err != nil {
				return Request{}, err
			}
		}
		if failed && (a.Status() == work.AttemptFailed || a.Status() == work.AttemptSucceeded) {
			if err := appendObservation(AttemptFacts{Attempt: a, Evidence: records}, false); err != nil {
				return Request{}, err
			}
		}
	}
	if len(prior.Reviews) != 0 {
		r.payload.History = prior
	}
	return r, nil
}

// ValidateResult prevents an injected Diagnoser from changing the evidence
// links or mechanical metrics that AIP derived before the model call.
func (r Request) ValidateResult(result outcome.RepairDiagnosis) error {
	if err := result.Validate(); err != nil {
		return err
	}
	if result.FailureFingerprint != r.payload.FailureFingerprint || result.Metrics != r.payload.PatchMetrics ||
		!slices.Equal(result.AttemptIDs, r.attemptIDs) || !slices.Equal(result.EvidenceIDs, r.evidenceIDs) {
		return fmt.Errorf("Repair diagnosis changed AIP-owned failure facts")
	}
	return nil
}

func NewRequest(contract work.TaskContractRevision, first, second AttemptFacts, interruptions ...work.AttemptRecord) (Request, error) {
	finished := func(a work.AttemptRecord) bool {
		return a.Status() == work.AttemptFailed || a.Status() == work.AttemptSucceeded
	}
	if contract.ID() == "" || !finished(first.Attempt) || !finished(second.Attempt) {
		return Request{}, fmt.Errorf("confirmed contract and two failed Attempts are required")
	}
	if first.Attempt.RunID() != contract.RunID() || second.Attempt.RunID() != contract.RunID() ||
		first.Attempt.ContractRevisionID() != contract.ID() || second.Attempt.ContractRevisionID() != contract.ID() ||
		first.Attempt.ContractIdentity() != contract.Identity() || second.Attempt.ContractIdentity() != contract.Identity() ||
		first.Attempt.RunLineageID() != second.Attempt.RunLineageID() || second.Attempt.Sequence() != first.Attempt.Sequence()+len(interruptions)+1 {
		return Request{}, fmt.Errorf("diagnosis inputs do not form one adjacent AIP work chain")
	}
	// Setup interruptions retain their record identity but are not code attempts.
	// Every gap must be proven by the actual authenticated interrupted records.
	for index, item := range interruptions {
		if item.Status() != work.AttemptInterrupted || item.Sequence() != first.Attempt.Sequence()+index+1 ||
			item.RunID() != contract.RunID() || item.RunLineageID() != first.Attempt.RunLineageID() ||
			item.ContractRevisionID() != contract.ID() || item.ContractIdentity() != contract.Identity() {
			return Request{}, fmt.Errorf("diagnosis gap is not an interrupted AIP work record")
		}
	}
	return newRequest(contract, first, second, false)
}

// NewCheckpointRequest reuses the same independent diagnosis for two observed
// failures inside one live Attempt. Evidence IDs distinguish the observations;
// no synthetic Attempts or completion claims are created.
func NewCheckpointRequest(contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, first, second []outcome.EvidenceRecord) (Request, error) {
	if attempt.Status() != work.AttemptRunning && attempt.Status() != work.AttemptInterrupted && attempt.Status() != work.AttemptFailed && attempt.Status() != work.AttemptSucceeded {
		return Request{}, fmt.Errorf("checkpoint diagnosis requires an unfinished Attempt")
	}
	seen := make(map[string]bool)
	for _, group := range [][]outcome.EvidenceRecord{first, second} {
		changed, failed := false, false
		for _, record := range group {
			if err := outcome.ValidateEvidenceForWork(record, contract, run, attempt); err != nil {
				return Request{}, err
			}
			if seen[record.ID()] {
				return Request{}, fmt.Errorf("checkpoint observations reuse Evidence")
			}
			seen[record.ID()] = true
			if fact, ok := record.ExecutionFact(); ok {
				changed = changed || fact.FileChange != nil
				failed = failed || (fact.ToolResult != nil && fact.ToolResult.Error != "")
				changed = changed || fact.RepairCheckpoint != nil
				failed = failed || fact.RepairCheckpoint != nil
			}
		}
		if !changed || !failed {
			return Request{}, fmt.Errorf("checkpoint requires a changed version and a tool failure")
		}
	}
	return newRequest(contract, AttemptFacts{Attempt: attempt, Evidence: first}, AttemptFacts{Attempt: attempt, Evidence: second}, true)
}

func newRequest(contract work.TaskContractRevision, first, second AttemptFacts, checkpoint bool) (Request, error) {
	request := Request{
		payload: requestPayload{
			Task: contract.Draft(), PatchMetrics: outcome.PatchMetrics{SameFailureCount: 2},
		},
		attemptIDs: []string{first.Attempt.ID()},
		latest:     second.Attempt,
	}
	files := make(map[string]struct{})
	for _, input := range [2]AttemptFacts{first, second} {
		view, err := publicAttempt(input, checkpoint, files, &request.payload.PatchMetrics)
		if err != nil {
			return Request{}, err
		}
		request.payload.Attempts = append(request.payload.Attempts, view)
		request.evidenceIDs = append(request.evidenceIDs, view.EvidenceIDs...)
	}
	request.payload.FailureFingerprint = failureFingerprint(request.payload.Attempts[0].Failure)
	secondFingerprint := failureFingerprint(request.payload.Attempts[1].Failure)
	if request.payload.FailureFingerprint != secondFingerprint {
		// Symptom changes do not erase two failed implementation changes. Keep
		// unrelated pre-write failures out, and report similarity truthfully.
		if len(request.payload.Attempts[0].PublicDiffs) == 0 || len(request.payload.Attempts[1].PublicDiffs) == 0 {
			return Request{}, ErrNoRepairSequence
		}
		request.payload.PatchMetrics.SameFailureCount = 1
		request.payload.FailureFingerprint = failureFingerprint(request.payload.FailureFingerprint + "\n" + secondFingerprint)
	}
	request.payload.PatchMetrics.ChangedFiles = len(files)
	if second.Attempt.ID() != first.Attempt.ID() {
		request.attemptIDs = append(request.attemptIDs, second.Attempt.ID())
	}
	return request, nil
}

func publicAttempt(input AttemptFacts, checkpoint bool, files map[string]struct{}, metrics *outcome.PatchMetrics) (diagnosisAttempt, error) {
	view := diagnosisAttempt{AttemptID: input.Attempt.ID(), Sequence: input.Attempt.Sequence()}
	var failedConditions []string
	var failureDetails []string
	for _, record := range input.Evidence {
		if record.AttemptID() != input.Attempt.ID() || record.RunID() != input.Attempt.RunID() ||
			record.RunLineageID() != input.Attempt.RunLineageID() || record.ContractIdentity() != input.Attempt.ContractIdentity() {
			continue
		}
		if !checkpoint && input.Attempt.Status() == work.AttemptSucceeded {
			if finding, ok := record.Finding(); ok && finding.Status == outcome.FindingFail {
				failedConditions = append(failedConditions, finding.Condition)
				if finding.Detail != "" {
					failureDetails = append(failureDetails, finding.Condition+": "+secrets.Redact(finding.Detail))
				}
				view.EvidenceIDs = append(view.EvidenceIDs, record.ID())
			}
		}
		fact, ok := record.ExecutionFact()
		if !ok {
			continue
		}
		var changes []execution.FileChange
		switch fact.Kind {
		case execution.FactRepairCheckpoint:
			if !checkpoint {
				continue
			}
			c := fact.RepairCheckpoint
			view.Checkpoint = c.Sequence
			view.Failure, view.ToolOutput = c.Failure.ToolName+": "+c.Failure.Error, c.Failure.Output
			view.EvidenceIDs = append(view.EvidenceIDs, record.ID())
			changes = c.Changes
		case execution.FactToolResult:
			if checkpoint && fact.ToolResult.Error != "" {
				view.Failure = fact.ToolResult.ToolName + ": " + fact.ToolResult.Error
				view.ToolOutput = fact.ToolResult.Output
				view.EvidenceIDs = append(view.EvidenceIDs, record.ID())
			}
		case execution.FactFileChange:
			view.EvidenceIDs = append(view.EvidenceIDs, record.ID())
			changes = []execution.FileChange{*fact.FileChange}
		case execution.FactExecutionError:
			if checkpoint {
				continue
			}
			view.Failure = fact.ExecutionFailure.Message
			view.EvidenceIDs = append(view.EvidenceIDs, record.ID())
		}
		for _, change := range changes {
			view.PublicDiffs = append(view.PublicDiffs, change.Change)
			files[change.Path] = struct{}{}
			added, deleted, created := countDiff(change.Change)
			metrics.AddedLines += added
			metrics.DeletedLines += deleted
			if created {
				metrics.NewFiles++
			}
		}
	}
	if !checkpoint {
		// The Governor's terminal cause, not the last randomly ordered tool file.
		view.Failure = input.Attempt.Failure()
		if input.Attempt.Status() == work.AttemptSucceeded {
			sort.Strings(failedConditions)
			view.Failure = strings.Join(failedConditions, "\n")
			sort.Strings(failureDetails)
			detail := []rune(strings.Join(failureDetails, "\n"))
			if len(detail) > 4096 {
				detail = append(detail[:4096], []rune("\n[truncated]")...)
			}
			view.ToolOutput = string(detail)
		}
	}
	if strings.TrimSpace(view.Failure) == "" {
		view.Failure = input.Attempt.Failure()
	}
	if strings.TrimSpace(view.Failure) == "" || len(view.EvidenceIDs) == 0 {
		return diagnosisAttempt{}, fmt.Errorf("Attempt %q has no public failure evidence", input.Attempt.ID())
	}
	sort.Strings(view.EvidenceIDs)
	return view, nil
}

func failureFingerprint(message string) string {
	normalized := strings.Join(strings.Fields(strings.ToLower(message)), " ")
	sum := sha256.Sum256([]byte(normalized))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func countDiff(diff string) (added, deleted int, created bool) {
	created = strings.Contains(diff, "new file mode") || strings.Contains(diff, "--- /dev/null")
	for line := range strings.Lines(diff) {
		switch {
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			added++
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			deleted++
		}
	}
	return added, deleted, created
}

func (r Request) providerInput() (string, error) {
	if len(r.attemptIDs) < 1 || len(r.attemptIDs) > 2 || len(r.payload.Attempts) != 2 || len(r.evidenceIDs) == 0 || r.payload.FailureFingerprint == "" {
		return "", fmt.Errorf("invalid diagnosis Request")
	}
	data, err := json.Marshal(r.payload)
	if err != nil {
		return "", fmt.Errorf("encode diagnosis Request: %w", err)
	}
	return string(data), nil
}
