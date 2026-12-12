// Package outcome owns Evidence, Verification, Acceptance, and Delivery facts.
// Execution runtimes can contribute observations but cannot create these
// product decisions.
package outcome

import (
	"context"
	"fmt"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/recordauth"
	"reasonix/internal/aip/work"
)

type VerificationStrength string

const (
	Verified          VerificationStrength = "verified"
	PartiallyVerified VerificationStrength = "partially_verified"
	Unverified        VerificationStrength = "unverified"
)

type DeliveryStatus string

const (
	DeliveryNone      DeliveryStatus = "none"
	DeliveryCandidate DeliveryStatus = "candidate"
	Delivered         DeliveryStatus = "delivered"
)

type FindingStatus string

const (
	FindingPass        FindingStatus = "pass"
	FindingFail        FindingStatus = "fail"
	FindingUnavailable FindingStatus = "unavailable"
)

type Finding struct {
	ID string `json:"id"`
	// Condition references an authoritative assessment target or quotes part of
	// it. Additional diagnostics cannot substitute for full task coverage.
	Condition string        `json:"condition"`
	Status    FindingStatus `json:"status"`
	// Required adds an independent safeguard; false cannot downgrade a
	// condition already required by the Task Contract.
	Required bool   `json:"required"`
	Detail   string `json:"detail,omitempty"`
	// A user-relevant counterexample from the reviewer. Only Status, not this
	// explanation, determines what the observations establish.
	Concern string `json:"concern,omitempty"`
	// A possible analogy for future work, never an assessment or instruction.
	Lesson string `json:"lesson,omitempty"`
}

func (f Finding) Validate() error {
	if strings.TrimSpace(f.ID) == "" || strings.TrimSpace(f.Condition) == "" {
		return fmt.Errorf("Finding id and condition are required")
	}
	switch f.Status {
	case FindingPass, FindingFail, FindingUnavailable:
		return nil
	default:
		return fmt.Errorf("invalid Finding status %q", f.Status)
	}
}

type VerifyRequest struct {
	Run          work.RunRecord
	Attempt      work.AttemptRecord
	Candidate    work.Candidate
	Contract     work.TaskContractRevision
	UserRequests []string
	// Originating current revision and consumed follow-ups, projected from the
	// conversation owner. UserRequests retains earlier context and boundaries.
	TaskRequests           []string
	ConfirmedUnderstanding bool
	Authority              authority.Grant
	ExecutionEvidence      []EvidenceRecord
	Delivery               *DeliveryRecord
}

// AcceptanceConditions selects the existing task source, not a new task state.
// Direct contract clients supply requirements themselves. In conversations the
// draft is an interpretation unless the user explicitly accepted that revision.
func (r VerifyRequest) AcceptanceConditions() []string {
	draft := r.Contract.Draft()
	var conditions []string
	if r.UserRequests == nil || r.ConfirmedUnderstanding {
		conditions = append(conditions, draft.ObservableResults...)
		conditions = append(conditions, draft.Constraints...)
		conditions = append(conditions, draft.NonGoals...)
	}
	if r.TaskRequests != nil {
		conditions = append(conditions, r.TaskRequests...)
	} else if r.UserRequests != nil {
		conditions = append(conditions, r.UserRequests...)
	}
	if r.UserRequests != nil {
		// One current task in chronological context, not the old confirmed
		// checklist competing with a later user correction.
		return []string{strings.Join(conditions, "\n\n")}
	}
	return conditions
}

// A partial observation is evidence, not another task. Unknown fragments do
// not add obligations; the whole target still needs coverage. An observed
// counterexample to a user boundary remains binding.
func (r VerifyRequest) requiresFinding(f Finding, conditions []string) bool {
	for _, condition := range conditions {
		if condition == f.Condition || r.UserRequests != nil && f.Status != FindingUnavailable && strings.Contains(condition, f.Condition) {
			return true
		}
	}
	if r.UserRequests != nil && f.Status == FindingFail {
		for _, source := range r.UserRequests {
			if strings.Contains(source, f.Condition) {
				return true
			}
		}
	}
	return false
}

func (r VerifyRequest) Validate() error {
	if r.TaskRequests != nil {
		if len(r.TaskRequests) == 0 {
			return fmt.Errorf("current task source is empty")
		}
		next := 0
		for _, current := range r.TaskRequests {
			for next < len(r.UserRequests) && r.UserRequests[next] != current {
				next++
			}
			if strings.TrimSpace(current) == "" || next == len(r.UserRequests) {
				return fmt.Errorf("current task source is not in the original conversation order")
			}
			next++
		}
	}
	if err := r.validateWorkContext(); err != nil {
		return err
	}
	return work.ValidateSealedCandidate(r.Run, r.Attempt, r.Candidate)
}

// The copy operation owns its candidate checks before and after materialization.
// Both entry points retain the same task, Authority and reference-input binding.
func (r VerifyRequest) validateWorkContext() error {
	if r.Delivery != nil {
		if err := validateDelivery(*r.Delivery); err != nil {
			return err
		}
		if r.Delivery.runID != r.Run.ID() || r.Delivery.runLineageID != r.Run.LineageID() || r.Delivery.attemptID != r.Attempt.ID() || r.Delivery.candidateID != r.Candidate.ID() || r.Delivery.candidateHash != r.Attempt.CandidateHash() {
			return fmt.Errorf("verification Delivery belongs to another sealed result")
		}
	}
	seen := make(map[string]bool)
	for _, record := range r.ExecutionEvidence {
		if record.Source() != SourceExecution || seen[record.ID()] {
			return fmt.Errorf("verification requires unique execution Evidence")
		}
		if err := ValidateEvidenceForWork(record, r.Contract, r.Run, r.Attempt); err != nil {
			return err
		}
		fact, _ := record.ExecutionFact()
		if fact.ToolResult == nil && fact.ProcessBoundary == nil {
			return fmt.Errorf("verification requires observed tool results or process boundaries, not worker claims")
		}
		seen[record.ID()] = true
	}
	attempts := r.Run.AttemptIDs()
	if r.Run.Status() != work.RunRunning || len(attempts) == 0 || attempts[len(attempts)-1] != r.Attempt.ID() {
		return fmt.Errorf("verification requires the current Attempt of a running Run")
	}
	if r.Contract.RunID() != r.Run.ID() || r.Contract.ID() != r.Run.ContractRevisionID() ||
		r.Contract.Identity() != r.Run.ContractIdentity() {
		return fmt.Errorf("verification contract does not belong to the current Run")
	}
	if err := authority.ValidateForRun(r.Authority, r.Run); err != nil {
		return err
	}
	if err := work.ValidateInputsCurrent(r.Contract.Inputs()); err != nil {
		return fmt.Errorf("verification reference inputs changed: %w", err)
	}
	return nil
}

type Harness interface {
	Verify(context.Context, VerifyRequest) ([]Finding, error)
}

type Governor struct {
	owner *recordauth.Owner
}

func NewGovernor() *Governor {
	return &Governor{owner: recordauth.NewOwner()}
}

func NewGovernorWithOwner(owner *recordauth.Owner) (*Governor, error) {
	if owner == nil || owner.ID() == "" {
		return nil, fmt.Errorf("persisted Outcome owner is required")
	}
	return &Governor{owner: owner}, nil
}

type EvidenceSource string

const (
	SourceExecution EvidenceSource = "execution"
	SourceHarness   EvidenceSource = "harness"
	SourceDiagnosis EvidenceSource = "diagnosis"
)

type EvidenceRecord struct {
	owner              *recordauth.Owner
	id                 string
	runID              string
	runLineageID       string
	attemptID          string
	contractRevisionID string
	contractIdentity   string
	candidateID        string
	candidateHash      string
	source             EvidenceSource
	executionFact      *execution.Fact
	finding            *Finding
	repairDiagnosis    *RepairDiagnosis
}

func (r EvidenceRecord) ID() string                 { return r.id }
func (r EvidenceRecord) RunID() string              { return r.runID }
func (r EvidenceRecord) RunLineageID() string       { return r.runLineageID }
func (r EvidenceRecord) AttemptID() string          { return r.attemptID }
func (r EvidenceRecord) ContractRevisionID() string { return r.contractRevisionID }
func (r EvidenceRecord) ContractIdentity() string   { return r.contractIdentity }
func (r EvidenceRecord) CandidateID() string        { return r.candidateID }
func (r EvidenceRecord) CandidateHash() string      { return r.candidateHash }
func (r EvidenceRecord) Source() EvidenceSource     { return r.source }
func (r EvidenceRecord) ExecutionFact() (execution.Fact, bool) {
	if r.executionFact == nil {
		return execution.Fact{}, false
	}
	return cloneFact(*r.executionFact), true
}
func (r EvidenceRecord) Finding() (Finding, bool) {
	if r.finding == nil {
		return Finding{}, false
	}
	return *r.finding, true
}
func (r EvidenceRecord) RepairDiagnosis() (RepairDiagnosis, bool) {
	if r.repairDiagnosis == nil {
		return RepairDiagnosis{}, false
	}
	return cloneRepairDiagnosis(*r.repairDiagnosis), true
}

func (g *Governor) RecordExecutionFact(id string, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, fact execution.Fact) (EvidenceRecord, error) {
	if err := fact.Validate(); err != nil {
		return EvidenceRecord{}, err
	}
	record, err := g.newEvidence(id, contract, run, attempt, SourceExecution)
	if err != nil {
		return EvidenceRecord{}, err
	}
	copy := cloneFact(fact)
	record.executionFact = &copy
	return record, nil
}

func (g *Governor) RecordHarnessFinding(id string, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, finding Finding) (EvidenceRecord, error) {
	if err := finding.Validate(); err != nil {
		return EvidenceRecord{}, err
	}
	record, err := g.newEvidence(id, contract, run, attempt, SourceHarness)
	if err != nil {
		return EvidenceRecord{}, err
	}
	copy := finding
	record.finding = &copy
	return record, nil
}

func (g *Governor) RecordRepairDiagnosis(id string, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, diagnosis RepairDiagnosis) (EvidenceRecord, error) {
	if err := diagnosis.Validate(); err != nil {
		return EvidenceRecord{}, err
	}
	record, err := g.newEvidence(id, contract, run, attempt, SourceDiagnosis)
	if err != nil {
		return EvidenceRecord{}, err
	}
	copy := cloneRepairDiagnosis(diagnosis)
	record.repairDiagnosis = &copy
	return record, nil
}

func (g *Governor) newEvidence(id string, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, source EvidenceSource) (EvidenceRecord, error) {
	if g == nil || g.owner == nil || !validID(id) {
		return EvidenceRecord{}, fmt.Errorf("Outcome Governor and valid Evidence id are required")
	}
	if contract.RunID() != run.ID() || contract.ID() != run.ContractRevisionID() ||
		contract.Identity() != run.ContractIdentity() || attempt.RunID() != run.ID() ||
		attempt.RunLineageID() != run.LineageID() || attempt.ID() != run.AttemptIDs()[len(run.AttemptIDs())-1] ||
		attempt.ContractRevisionID() != contract.ID() || attempt.ContractIdentity() != contract.Identity() {
		return EvidenceRecord{}, fmt.Errorf("Evidence inputs do not form one current AIP work chain")
	}
	return EvidenceRecord{
		owner: g.owner, id: id, runID: run.ID(), runLineageID: run.LineageID(), attemptID: attempt.ID(),
		contractRevisionID: contract.ID(), contractIdentity: contract.Identity(),
		candidateID: attempt.CandidateID(), candidateHash: attempt.CandidateHash(), source: source,
	}, nil
}

func cloneFact(fact execution.Fact) execution.Fact {
	copy := fact
	if fact.ProcessBoundary != nil {
		value := *fact.ProcessBoundary
		value.WriteRoots = append([]string(nil), value.WriteRoots...)
		copy.ProcessBoundary = &value
	}
	if fact.RepairCheckpoint != nil {
		value := *fact.RepairCheckpoint
		value.Changes = append([]execution.FileChange(nil), value.Changes...)
		copy.RepairCheckpoint = &value
	}
	if fact.ToolAction != nil {
		value := *fact.ToolAction
		copy.ToolAction = &value
	}
	if fact.ToolResult != nil {
		value := *fact.ToolResult
		copy.ToolResult = &value
	}
	if fact.FileChange != nil {
		value := *fact.FileChange
		copy.FileChange = &value
	}
	if fact.CapabilityRequest != nil {
		value := *fact.CapabilityRequest
		value.RequiredCapabilities = append([]authority.Capability(nil), value.RequiredCapabilities...)
		copy.CapabilityRequest = &value
	}
	if fact.WorkerOutput != nil {
		value := *fact.WorkerOutput
		copy.WorkerOutput = &value
	}
	if fact.ExecutionFailure != nil {
		value := *fact.ExecutionFailure
		copy.ExecutionFailure = &value
	}
	return copy
}

func validID(value string) bool {
	if value == "" || strings.TrimSpace(value) != value || value == "." || value == ".." {
		return false
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' || char == '_' || char == '.' {
			continue
		}
		return false
	}
	return true
}
