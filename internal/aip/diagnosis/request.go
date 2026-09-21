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
	"sort"
	"strings"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

var ErrFailuresDiffer = errors.New("attempt failures do not have the same fingerprint")

type AttemptFacts struct {
	Attempt  work.AttemptRecord
	Evidence []outcome.EvidenceRecord
}

type diagnosisAttempt struct {
	AttemptID   string   `json:"attempt_id"`
	Sequence    int      `json:"sequence"`
	Failure     string   `json:"failure"`
	ToolOutput  string   `json:"failed_tool_output,omitempty"`
	PublicDiffs []string `json:"public_diffs,omitempty"`
	EvidenceIDs []string `json:"evidence_ids"`
}

type requestPayload struct {
	Task               work.ContractDraft   `json:"confirmed_task"`
	Attempts           []diagnosisAttempt   `json:"failed_observations"`
	FailureFingerprint string               `json:"failure_fingerprint"`
	PatchMetrics       outcome.PatchMetrics `json:"patch_metrics"`
}

// Request is constructed only from authenticated AIP records. Its payload is
// private so callers cannot append worker rationale before diagnosis.
type Request struct {
	payload     requestPayload
	attemptIDs  []string
	evidenceIDs []string
}

// ValidateResult prevents an injected Diagnoser from changing the evidence
// links or mechanical metrics that AIP derived before the model call.
func (r Request) ValidateResult(result outcome.RepairDiagnosis) error {
	if err := result.Validate(); err != nil {
		return err
	}
	if result.FailureFingerprint != r.payload.FailureFingerprint || result.Metrics != r.payload.PatchMetrics ||
		!equalStrings(result.AttemptIDs, r.attemptIDs) || !equalStrings(result.EvidenceIDs, r.evidenceIDs) {
		return fmt.Errorf("Repair diagnosis changed AIP-owned failure facts")
	}
	return nil
}

func NewRequest(contract work.TaskContractRevision, first, second AttemptFacts, interruptions ...work.AttemptRecord) (Request, error) {
	if contract.ID() == "" || first.Attempt.Status() != work.AttemptFailed || second.Attempt.Status() != work.AttemptFailed {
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
	if attempt.Status() != work.AttemptRunning && attempt.Status() != work.AttemptInterrupted && attempt.Status() != work.AttemptFailed {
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
	firstView, firstFailure, firstFiles, firstMetrics, err := publicAttempt(first, checkpoint)
	if err != nil {
		return Request{}, err
	}
	secondView, secondFailure, secondFiles, secondMetrics, err := publicAttempt(second, checkpoint)
	if err != nil {
		return Request{}, err
	}
	firstFingerprint := failureFingerprint(firstFailure)
	if firstFingerprint != failureFingerprint(secondFailure) {
		return Request{}, ErrFailuresDiffer
	}
	files := make(map[string]struct{}, len(firstFiles)+len(secondFiles))
	for path := range firstFiles {
		files[path] = struct{}{}
	}
	for path := range secondFiles {
		files[path] = struct{}{}
	}
	metrics := outcome.PatchMetrics{
		AddedLines:       firstMetrics.AddedLines + secondMetrics.AddedLines,
		DeletedLines:     firstMetrics.DeletedLines + secondMetrics.DeletedLines,
		ChangedFiles:     len(files),
		NewFiles:         firstMetrics.NewFiles + secondMetrics.NewFiles,
		SameFailureCount: 2,
	}
	evidenceIDs := append(append([]string(nil), firstView.EvidenceIDs...), secondView.EvidenceIDs...)
	ids := []string{first.Attempt.ID()}
	if second.Attempt.ID() != first.Attempt.ID() {
		ids = append(ids, second.Attempt.ID())
	}
	return Request{
		payload: requestPayload{
			Task: contract.Draft(), Attempts: []diagnosisAttempt{firstView, secondView},
			FailureFingerprint: firstFingerprint, PatchMetrics: metrics,
		},
		attemptIDs:  ids,
		evidenceIDs: evidenceIDs,
	}, nil
}

func publicAttempt(input AttemptFacts, checkpoint bool) (diagnosisAttempt, string, map[string]struct{}, outcome.PatchMetrics, error) {
	view := diagnosisAttempt{AttemptID: input.Attempt.ID(), Sequence: input.Attempt.Sequence()}
	files := make(map[string]struct{})
	var metrics outcome.PatchMetrics
	for _, record := range input.Evidence {
		if record.AttemptID() != input.Attempt.ID() || record.RunID() != input.Attempt.RunID() ||
			record.RunLineageID() != input.Attempt.RunLineageID() || record.ContractIdentity() != input.Attempt.ContractIdentity() || record.Source() != outcome.SourceExecution {
			continue
		}
		fact, ok := record.ExecutionFact()
		if !ok {
			continue
		}
		switch fact.Kind {
		case execution.FactRepairCheckpoint:
			if !checkpoint {
				continue
			}
			c := fact.RepairCheckpoint
			view.Failure, view.ToolOutput = c.Failure.ToolName+": "+c.Failure.Error, c.Failure.Output
			view.EvidenceIDs = append(view.EvidenceIDs, record.ID())
			for _, change := range c.Changes {
				view.PublicDiffs = append(view.PublicDiffs, change.Change)
				files[change.Path] = struct{}{}
				added, deleted, created := countDiff(change.Change)
				metrics.AddedLines += added
				metrics.DeletedLines += deleted
				if created {
					metrics.NewFiles++
				}
			}
		case execution.FactToolResult:
			if checkpoint && fact.ToolResult.Error != "" {
				view.Failure = fact.ToolResult.ToolName + ": " + fact.ToolResult.Error
				view.ToolOutput = fact.ToolResult.Output
				view.EvidenceIDs = append(view.EvidenceIDs, record.ID())
			}
		case execution.FactFileChange:
			view.PublicDiffs = append(view.PublicDiffs, fact.FileChange.Change)
			view.EvidenceIDs = append(view.EvidenceIDs, record.ID())
			files[fact.FileChange.Path] = struct{}{}
			added, deleted, created := countDiff(fact.FileChange.Change)
			metrics.AddedLines += added
			metrics.DeletedLines += deleted
			if created {
				metrics.NewFiles++
			}
		case execution.FactExecutionError:
			if checkpoint {
				continue
			}
			view.Failure = fact.ExecutionFailure.Message
			view.EvidenceIDs = append(view.EvidenceIDs, record.ID())
		}
	}
	if !checkpoint {
		// The Governor's terminal cause, not the last randomly ordered tool file.
		view.Failure = input.Attempt.Failure()
	}
	if strings.TrimSpace(view.Failure) == "" {
		view.Failure = input.Attempt.Failure()
	}
	if strings.TrimSpace(view.Failure) == "" || len(view.EvidenceIDs) == 0 {
		return diagnosisAttempt{}, "", nil, outcome.PatchMetrics{}, fmt.Errorf("Attempt %q has no public failure evidence", input.Attempt.ID())
	}
	sort.Strings(view.EvidenceIDs)
	return view, view.Failure, files, metrics, nil
}

func failureFingerprint(message string) string {
	normalized := strings.Join(strings.Fields(strings.ToLower(message)), " ")
	sum := sha256.Sum256([]byte(normalized))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func countDiff(diff string) (added, deleted int, created bool) {
	created = strings.Contains(diff, "new file mode") || strings.Contains(diff, "--- /dev/null")
	for _, line := range strings.Split(diff, "\n") {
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

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
