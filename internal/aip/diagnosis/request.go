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
	PublicDiffs []string `json:"public_diffs,omitempty"`
	EvidenceIDs []string `json:"evidence_ids"`
}

type requestPayload struct {
	Task               work.ContractDraft   `json:"confirmed_task"`
	Attempts           []diagnosisAttempt   `json:"failed_attempts"`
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
	firstView, firstFailure, firstFiles, firstMetrics, err := publicAttempt(first)
	if err != nil {
		return Request{}, err
	}
	secondView, secondFailure, secondFiles, secondMetrics, err := publicAttempt(second)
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
	return Request{
		payload: requestPayload{
			Task: contract.Draft(), Attempts: []diagnosisAttempt{firstView, secondView},
			FailureFingerprint: firstFingerprint, PatchMetrics: metrics,
		},
		attemptIDs:  []string{first.Attempt.ID(), second.Attempt.ID()},
		evidenceIDs: evidenceIDs,
	}, nil
}

func publicAttempt(input AttemptFacts) (diagnosisAttempt, string, map[string]struct{}, outcome.PatchMetrics, error) {
	view := diagnosisAttempt{AttemptID: input.Attempt.ID(), Sequence: input.Attempt.Sequence()}
	files := make(map[string]struct{})
	var metrics outcome.PatchMetrics
	for _, record := range input.Evidence {
		if record.AttemptID() != input.Attempt.ID() || record.RunID() != input.Attempt.RunID() || record.Source() != outcome.SourceExecution {
			continue
		}
		fact, ok := record.ExecutionFact()
		if !ok {
			continue
		}
		switch fact.Kind {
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
			view.Failure = fact.ExecutionFailure.Message
			view.EvidenceIDs = append(view.EvidenceIDs, record.ID())
		}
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
	if len(r.attemptIDs) != 2 || len(r.evidenceIDs) == 0 || r.payload.FailureFingerprint == "" {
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
