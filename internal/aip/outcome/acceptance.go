package outcome

import (
	"fmt"
	"slices"
	"strings"

	"reasonix/internal/aip/recordauth"
	"reasonix/internal/aip/work"
)

type AcceptanceRecord struct {
	owner              *recordauth.Owner
	id                 string
	runID              string
	runLineageID       string
	attemptID          string
	contractRevisionID string
	contractIdentity   string
	evidenceIDs        []string
	strength           VerificationStrength
	unmetConditions    []string
	blocksCompletion   bool
}

func (r AcceptanceRecord) ID() string                     { return r.id }
func (r AcceptanceRecord) RunID() string                  { return r.runID }
func (r AcceptanceRecord) RunLineageID() string           { return r.runLineageID }
func (r AcceptanceRecord) AttemptID() string              { return r.attemptID }
func (r AcceptanceRecord) ContractRevisionID() string     { return r.contractRevisionID }
func (r AcceptanceRecord) ContractIdentity() string       { return r.contractIdentity }
func (r AcceptanceRecord) Strength() VerificationStrength { return r.strength }
func (r AcceptanceRecord) EvidenceIDs() []string          { return append([]string(nil), r.evidenceIDs...) }
func (r AcceptanceRecord) UnmetConditions() []string {
	return append([]string(nil), r.unmetConditions...)
}
func (r AcceptanceRecord) BlocksCompletion() bool { return r.blocksCompletion }

func (g *Governor) Evaluate(id string, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, evidence []EvidenceRecord, taskSources ...VerifyRequest) (AcceptanceRecord, error) {
	if g == nil || g.owner == nil || !validID(id) {
		return AcceptanceRecord{}, fmt.Errorf("Outcome Governor and valid Acceptance id are required")
	}
	if attempt.Status() != work.AttemptSucceeded || attempt.CandidateHash() == "" ||
		contract.RunID() != run.ID() || contract.ID() != run.ContractRevisionID() ||
		contract.Identity() != run.ContractIdentity() || attempt.RunID() != run.ID() ||
		attempt.RunLineageID() != run.LineageID() || attempt.ContractIdentity() != contract.Identity() {
		return AcceptanceRecord{}, fmt.Errorf("Acceptance requires one succeeded current AIP work chain")
	}
	seen := make(map[string]struct{}, len(evidence))
	seenFindings := make(map[string]struct{})
	evidenceIDs := make([]string, 0, len(evidence))
	if len(taskSources) > 1 {
		return AcceptanceRecord{}, fmt.Errorf("Acceptance requires one task source")
	}
	targets := (VerifyRequest{Contract: contract}).AcceptanceConditions()
	if len(taskSources) == 1 {
		targets = taskSources[0].AcceptanceConditions()
		if len(taskSources[0].UserRequests) == 0 || len(targets) == 0 || slices.ContainsFunc(targets, func(target string) bool { return strings.TrimSpace(target) == "" }) {
			return AcceptanceRecord{}, fmt.Errorf("Acceptance task source is missing")
		}
	}
	// User-authored sources (or explicitly supplied contracts) own coverage.
	// The independent reporter assesses them; it cannot replace the whole task
	// with its own checklist or promote an unrequested implementation choice.
	conditions := make([]string, 0)
	requiredConditions := make(map[string]bool)
	observations := make(map[string]FindingStatus)
	for _, condition := range targets {
		if !requiredConditions[condition] {
			conditions = append(conditions, condition)
			requiredConditions[condition] = true
		}
	}
	contractConditions := len(conditions)
	blocksCompletion := false
	var unmet []string
	for _, item := range evidence {
		if !g.owner.Owns(item.owner) || ValidateEvidenceForWork(item, contract, run, attempt) != nil {
			return AcceptanceRecord{}, fmt.Errorf("Evidence does not belong to current Acceptance inputs")
		}
		if _, exists := seen[item.id]; exists {
			return AcceptanceRecord{}, fmt.Errorf("duplicate Evidence id %q", item.id)
		}
		seen[item.id] = struct{}{}
		evidenceIDs = append(evidenceIDs, item.id)
		finding, ok := item.Finding()
		if !ok {
			continue
		}
		if err := finding.Validate(); err != nil {
			return AcceptanceRecord{}, err
		}
		if _, exists := seenFindings[finding.ID]; exists {
			return AcceptanceRecord{}, fmt.Errorf("duplicate Finding id %q in current verification", finding.ID)
		}
		seenFindings[finding.ID] = struct{}{}
		observations[finding.Condition] = combineFindingStatus(observations[finding.Condition], finding.Status)
		grounded := len(taskSources) == 1 && taskSources[0].requiresFinding(finding, targets)
		if (grounded || len(taskSources) == 0 && finding.Required) && !requiredConditions[finding.Condition] {
			conditions = append(conditions, finding.Condition)
			requiredConditions[finding.Condition] = true
		}
	}

	covered := 0
	for index, condition := range conditions {
		switch observations[condition] {
		case FindingPass:
			if index < contractConditions || len(taskSources) == 1 {
				covered++
			}
		case FindingFail:
			blocksCompletion = true
			unmet = append(unmet, condition+": failed")
		default:
			unmet = append(unmet, condition+": unavailable")
		}
	}

	strength := Unverified
	if len(unmet) == 0 && covered > 0 {
		strength = Verified
	} else if covered > 0 && !blocksCompletion {
		strength = PartiallyVerified
	}
	return AcceptanceRecord{
		owner: g.owner, id: id, runID: run.ID(), runLineageID: run.LineageID(), attemptID: attempt.ID(),
		contractRevisionID: contract.ID(), contractIdentity: contract.Identity(),
		evidenceIDs: evidenceIDs, strength: strength, unmetConditions: unmet,
		blocksCompletion: blocksCompletion,
	}, nil
}

func combineFindingStatus(previous, next FindingStatus) FindingStatus {
	if previous == FindingFail || next == FindingFail {
		return FindingFail
	}
	if previous == FindingUnavailable || next == FindingUnavailable {
		return FindingUnavailable
	}
	return next
}

func ValidateEvidenceForWork(record EvidenceRecord, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord) error {
	if err := validateEvidence(record); err != nil {
		return err
	}
	if record.runID != run.ID() || record.runLineageID != run.LineageID() ||
		record.attemptID != attempt.ID() || record.contractRevisionID != contract.ID() ||
		record.contractIdentity != contract.Identity() {
		return fmt.Errorf("Evidence does not belong to the supplied work chain")
	}
	// Live execution observations survive sealing, but cannot testify about the
	// final candidate. Harness findings always remain bound to the exact seal.
	live := record.candidateID == "" && record.candidateHash == "" &&
		(record.source == SourceExecution || record.source == SourceDiagnosis)
	if !live && (record.candidateID != attempt.CandidateID() || record.candidateHash != attempt.CandidateHash()) {
		return fmt.Errorf("Evidence does not match the candidate seal")
	}
	return nil
}

func ValidateAcceptanceForWork(record AcceptanceRecord, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, evidence []EvidenceRecord) error {
	if err := validateAcceptance(record); err != nil {
		return err
	}
	if record.runID != run.ID() || record.runLineageID != run.LineageID() ||
		record.attemptID != attempt.ID() || record.contractRevisionID != contract.ID() ||
		record.contractIdentity != contract.Identity() || len(record.evidenceIDs) != len(evidence) {
		return fmt.Errorf("Acceptance does not belong to the supplied work chain and Evidence")
	}
	for index, item := range evidence {
		if record.evidenceIDs[index] != item.ID() {
			return fmt.Errorf("Acceptance Evidence order or identity changed")
		}
		if err := ValidateEvidenceForWork(item, contract, run, attempt); err != nil {
			return err
		}
	}
	return nil
}
