package outcome

import (
	"fmt"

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

func (g *Governor) Evaluate(id string, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, evidence []EvidenceRecord) (AcceptanceRecord, error) {
	if g == nil || g.owner == nil || !validID(id) {
		return AcceptanceRecord{}, fmt.Errorf("Outcome Governor and valid Acceptance id are required")
	}
	if attempt.Status() != work.AttemptSucceeded || attempt.CandidateHash() == "" ||
		contract.RunID() != run.ID() || contract.ID() != run.ContractRevisionID() ||
		contract.Identity() != run.ContractIdentity() || attempt.RunID() != run.ID() ||
		attempt.RunLineageID() != run.LineageID() || attempt.ContractIdentity() != contract.Identity() {
		return AcceptanceRecord{}, fmt.Errorf("Acceptance requires one succeeded current AIP work chain")
	}
	if len(evidence) == 0 {
		return AcceptanceRecord{}, fmt.Errorf("Acceptance requires recorded Evidence")
	}

	seen := make(map[string]struct{}, len(evidence))
	evidenceIDs := make([]string, 0, len(evidence))
	requiredPass, requiredUnavailable := 0, 0
	blocksCompletion := false
	var unmet []string
	for _, item := range evidence {
		if !g.owner.Owns(item.owner) || item.runID != run.ID() || item.runLineageID != run.LineageID() ||
			item.attemptID != attempt.ID() || item.contractRevisionID != contract.ID() ||
			item.contractIdentity != contract.Identity() || item.candidateID != attempt.CandidateID() ||
			item.candidateHash != attempt.CandidateHash() || !validID(item.id) {
			return AcceptanceRecord{}, fmt.Errorf("Evidence does not belong to current Acceptance inputs")
		}
		if _, exists := seen[item.id]; exists {
			return AcceptanceRecord{}, fmt.Errorf("duplicate Evidence id %q", item.id)
		}
		seen[item.id] = struct{}{}
		evidenceIDs = append(evidenceIDs, item.id)
		finding, ok := item.Finding()
		if !ok || !finding.Required {
			continue
		}
		switch finding.Status {
		case FindingPass:
			requiredPass++
		case FindingUnavailable:
			requiredUnavailable++
			unmet = append(unmet, finding.Condition+": unavailable")
		case FindingFail:
			blocksCompletion = true
			unmet = append(unmet, finding.Condition+": failed")
		}
	}

	strength := Unverified
	if len(unmet) == 0 && requiredPass > 0 {
		strength = Verified
	} else if requiredPass > 0 && requiredUnavailable == len(unmet) {
		strength = PartiallyVerified
	}
	return AcceptanceRecord{
		owner: g.owner, id: id, runID: run.ID(), runLineageID: run.LineageID(), attemptID: attempt.ID(),
		contractRevisionID: contract.ID(), contractIdentity: contract.Identity(),
		evidenceIDs: evidenceIDs, strength: strength, unmetConditions: unmet,
		blocksCompletion: blocksCompletion,
	}, nil
}

func ValidateEvidenceForWork(record EvidenceRecord, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord) error {
	if err := validateEvidence(record); err != nil {
		return err
	}
	if record.runID != run.ID() || record.runLineageID != run.LineageID() ||
		record.attemptID != attempt.ID() || record.contractRevisionID != contract.ID() ||
		record.contractIdentity != contract.Identity() || record.candidateID != attempt.CandidateID() ||
		record.candidateHash != attempt.CandidateHash() {
		return fmt.Errorf("Evidence does not belong to the supplied work chain")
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
