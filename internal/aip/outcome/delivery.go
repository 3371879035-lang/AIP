package outcome

import (
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/recordauth"
	"reasonix/internal/aip/work"
)

type DeliveryRecord struct {
	owner           *recordauth.Owner
	id              string
	runID           string
	runLineageID    string
	attemptID       string
	acceptanceID    string
	candidateID     string
	candidatePath   string
	candidateHash   string
	strength        VerificationStrength
	remainingLimits []string
	status          DeliveryStatus
	version         uint64
	predecessorTag  string
}

func (r DeliveryRecord) ID() string                     { return r.id }
func (r DeliveryRecord) RunID() string                  { return r.runID }
func (r DeliveryRecord) RunLineageID() string           { return r.runLineageID }
func (r DeliveryRecord) AttemptID() string              { return r.attemptID }
func (r DeliveryRecord) AcceptanceID() string           { return r.acceptanceID }
func (r DeliveryRecord) CandidateID() string            { return r.candidateID }
func (r DeliveryRecord) CandidatePath() string          { return r.candidatePath }
func (r DeliveryRecord) CandidateHash() string          { return r.candidateHash }
func (r DeliveryRecord) Strength() VerificationStrength { return r.strength }
func (r DeliveryRecord) RemainingLimits() []string {
	return append([]string(nil), r.remainingLimits...)
}
func (r DeliveryRecord) Status() DeliveryStatus { return r.status }
func (r DeliveryRecord) Version() uint64        { return r.version }

func (g *Governor) OfferCandidate(id string, run work.RunRecord, attempt work.AttemptRecord, candidate work.Candidate, acceptance AcceptanceRecord, limits []string) (DeliveryRecord, error) {
	if g == nil || g.owner == nil || !validID(id) {
		return DeliveryRecord{}, fmt.Errorf("Outcome Governor and valid Delivery id are required")
	}
	if !g.owner.Owns(acceptance.owner) || attempt.Status() != work.AttemptSucceeded ||
		acceptance.runID != run.ID() || acceptance.runLineageID != run.LineageID() ||
		acceptance.attemptID != attempt.ID() || candidate.RunID() != run.ID() ||
		candidate.AttemptID() != attempt.ID() || candidate.ID() != attempt.CandidateID() ||
		attempt.CandidateHash() == "" {
		return DeliveryRecord{}, fmt.Errorf("Delivery inputs do not form one accepted candidate")
	}
	if err := work.ValidateSealedCandidate(run, attempt, candidate); err != nil {
		return DeliveryRecord{}, err
	}
	path, err := filepath.Abs(candidate.WorkspacePath())
	if err != nil {
		return DeliveryRecord{}, err
	}
	root, err := filepath.Abs(run.CandidateWorkspaceRoot())
	if err != nil {
		return DeliveryRecord{}, err
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return DeliveryRecord{}, fmt.Errorf("candidate is outside the Run candidate root")
	}
	cleanLimits := make([]string, 0, len(limits))
	for _, limit := range limits {
		if strings.TrimSpace(limit) == "" {
			return DeliveryRecord{}, fmt.Errorf("Delivery limit must not be blank")
		}
		cleanLimits = append(cleanLimits, strings.TrimSpace(limit))
	}
	if acceptance.strength != Verified && len(cleanLimits) == 0 {
		return DeliveryRecord{}, fmt.Errorf("partially verified or unverified Delivery requires explicit limits")
	}
	return DeliveryRecord{
		owner: g.owner, id: id, runID: run.ID(), runLineageID: run.LineageID(), attemptID: attempt.ID(),
		acceptanceID: acceptance.ID(), candidateID: candidate.ID(), candidatePath: path,
		candidateHash: attempt.CandidateHash(), strength: acceptance.Strength(),
		remainingLimits: cleanLimits, status: DeliveryCandidate, version: 1,
	}, nil
}

func (g *Governor) ConfirmDelivery(previous DeliveryRecord) (DeliveryRecord, error) {
	if g == nil || !g.owner.Owns(previous.owner) || previous.status != DeliveryCandidate || previous.version != 1 {
		return DeliveryRecord{}, fmt.Errorf("only the Outcome Governor can deliver a current candidate")
	}
	next := previous
	next.remainingLimits = previous.RemainingLimits()
	next.predecessorTag = previous.authenticationTag()
	next.status = Delivered
	next.version++
	return next, nil
}

func ValidateDeliveryForWork(record DeliveryRecord, run work.RunRecord, attempt work.AttemptRecord, acceptance AcceptanceRecord) error {
	if err := validateDelivery(record); err != nil {
		return err
	}
	if acceptance.runID != run.ID() || acceptance.runLineageID != run.LineageID() ||
		acceptance.attemptID != attempt.ID() || acceptance.contractRevisionID != run.ContractRevisionID() ||
		acceptance.contractIdentity != run.ContractIdentity() {
		return fmt.Errorf("Acceptance does not belong to supplied work")
	}
	if record.runID != run.ID() || record.runLineageID != run.LineageID() ||
		record.attemptID != attempt.ID() || record.acceptanceID != acceptance.ID() ||
		record.candidateID != attempt.CandidateID() || record.candidateHash != attempt.CandidateHash() ||
		record.strength != acceptance.Strength() {
		return fmt.Errorf("Delivery does not belong to supplied work and Acceptance")
	}
	return nil
}
