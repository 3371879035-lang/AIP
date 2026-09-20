package outcome

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/recordauth"
	"reasonix/internal/aip/work"
)

type evidenceWire struct {
	OwnerID            string           `json:"owner_id"`
	ID                 string           `json:"id"`
	RunID              string           `json:"run_id"`
	RunLineageID       string           `json:"run_lineage_id"`
	AttemptID          string           `json:"attempt_id"`
	ContractRevisionID string           `json:"contract_revision_id"`
	ContractIdentity   string           `json:"contract_identity"`
	CandidateID        string           `json:"candidate_id,omitempty"`
	CandidateHash      string           `json:"candidate_hash,omitempty"`
	Source             EvidenceSource   `json:"source"`
	ExecutionFact      *execution.Fact  `json:"execution_fact,omitempty"`
	Finding            *Finding         `json:"finding,omitempty"`
	RepairDiagnosis    *RepairDiagnosis `json:"repair_diagnosis,omitempty"`
	AuthTag            string           `json:"auth_tag"`
}

func (r EvidenceRecord) MarshalJSON() ([]byte, error) {
	if err := validateEvidence(r); err != nil {
		return nil, err
	}
	wire := evidenceWire{
		OwnerID: r.owner.ID(), ID: r.id, RunID: r.runID, RunLineageID: r.runLineageID,
		AttemptID: r.attemptID, ContractRevisionID: r.contractRevisionID,
		ContractIdentity: r.contractIdentity, CandidateID: r.candidateID,
		CandidateHash: r.candidateHash, Source: r.source,
	}
	if r.executionFact != nil {
		value := cloneFact(*r.executionFact)
		wire.ExecutionFact = &value
	}
	if r.finding != nil {
		value := *r.finding
		wire.Finding = &value
	}
	if r.repairDiagnosis != nil {
		value := cloneRepairDiagnosis(*r.repairDiagnosis)
		wire.RepairDiagnosis = &value
	}
	wire.AuthTag = sign(r.owner, wireWithoutEvidenceTag(wire))
	return json.Marshal(wire)
}

func (*EvidenceRecord) UnmarshalJSON([]byte) error {
	return fmt.Errorf("Evidence records must be restored by their Outcome Governor")
}

func (g *Governor) RestoreEvidence(data []byte) (EvidenceRecord, error) {
	if g == nil || g.owner == nil {
		return EvidenceRecord{}, fmt.Errorf("Outcome Governor is required")
	}
	var wire evidenceWire
	if err := recordauth.DecodeStrict(data, &wire); err != nil {
		return EvidenceRecord{}, err
	}
	if wire.OwnerID != g.owner.ID() || !verify(g.owner, wire.AuthTag, wireWithoutEvidenceTag(wire)) {
		return EvidenceRecord{}, fmt.Errorf("Evidence authentication failed")
	}
	record := EvidenceRecord{
		owner: g.owner, id: wire.ID, runID: wire.RunID, runLineageID: wire.RunLineageID,
		attemptID: wire.AttemptID, contractRevisionID: wire.ContractRevisionID,
		contractIdentity: wire.ContractIdentity, candidateID: wire.CandidateID,
		candidateHash: wire.CandidateHash, source: wire.Source,
	}
	if wire.ExecutionFact != nil {
		value := cloneFact(*wire.ExecutionFact)
		record.executionFact = &value
	}
	if wire.Finding != nil {
		value := *wire.Finding
		record.finding = &value
	}
	if wire.RepairDiagnosis != nil {
		value := cloneRepairDiagnosis(*wire.RepairDiagnosis)
		record.repairDiagnosis = &value
	}
	if err := validateEvidence(record); err != nil {
		return EvidenceRecord{}, err
	}
	return record, nil
}

type acceptanceWire struct {
	OwnerID            string               `json:"owner_id"`
	ID                 string               `json:"id"`
	RunID              string               `json:"run_id"`
	RunLineageID       string               `json:"run_lineage_id"`
	AttemptID          string               `json:"attempt_id"`
	ContractRevisionID string               `json:"contract_revision_id"`
	ContractIdentity   string               `json:"contract_identity"`
	EvidenceIDs        []string             `json:"evidence_ids"`
	Strength           VerificationStrength `json:"strength"`
	UnmetConditions    []string             `json:"unmet_conditions,omitempty"`
	BlocksCompletion   bool                 `json:"blocks_completion,omitempty"`
	AuthTag            string               `json:"auth_tag"`
}

func (r AcceptanceRecord) MarshalJSON() ([]byte, error) {
	if err := validateAcceptance(r); err != nil {
		return nil, err
	}
	wire := acceptanceWire{
		OwnerID: r.owner.ID(), ID: r.id, RunID: r.runID, RunLineageID: r.runLineageID,
		AttemptID: r.attemptID, ContractRevisionID: r.contractRevisionID,
		ContractIdentity: r.contractIdentity, EvidenceIDs: r.EvidenceIDs(),
		Strength: r.strength, UnmetConditions: r.UnmetConditions(), BlocksCompletion: r.blocksCompletion,
	}
	wire.AuthTag = sign(r.owner, wireWithoutAcceptanceTag(wire))
	return json.Marshal(wire)
}

func (*AcceptanceRecord) UnmarshalJSON([]byte) error {
	return fmt.Errorf("Acceptance records must be restored by their Outcome Governor")
}

func (g *Governor) RestoreAcceptance(data []byte) (AcceptanceRecord, error) {
	if g == nil || g.owner == nil {
		return AcceptanceRecord{}, fmt.Errorf("Outcome Governor is required")
	}
	var wire acceptanceWire
	if err := recordauth.DecodeStrict(data, &wire); err != nil {
		return AcceptanceRecord{}, err
	}
	if wire.OwnerID != g.owner.ID() || !verify(g.owner, wire.AuthTag, wireWithoutAcceptanceTag(wire)) {
		return AcceptanceRecord{}, fmt.Errorf("Acceptance authentication failed")
	}
	record := AcceptanceRecord{
		owner: g.owner, id: wire.ID, runID: wire.RunID, runLineageID: wire.RunLineageID,
		attemptID: wire.AttemptID, contractRevisionID: wire.ContractRevisionID,
		contractIdentity: wire.ContractIdentity, evidenceIDs: append([]string(nil), wire.EvidenceIDs...),
		strength: wire.Strength, unmetConditions: append([]string(nil), wire.UnmetConditions...),
		blocksCompletion: wire.BlocksCompletion,
	}
	if err := validateAcceptance(record); err != nil {
		return AcceptanceRecord{}, err
	}
	return record, nil
}

type deliveryWire struct {
	OwnerID            string               `json:"owner_id"`
	ID                 string               `json:"id"`
	RunID              string               `json:"run_id"`
	RunLineageID       string               `json:"run_lineage_id"`
	AttemptID          string               `json:"attempt_id"`
	AcceptanceID       string               `json:"acceptance_id"`
	CandidateID        string               `json:"candidate_id"`
	CandidatePath      string               `json:"candidate_path"`
	CandidateHash      string               `json:"candidate_hash"`
	DestinationPath    string               `json:"destination_path"`
	ApplicationPlanned bool                 `json:"application_planned,omitempty"`
	ApplicationItems   []ApplicationItem    `json:"application_items,omitempty"`
	Strength           VerificationStrength `json:"strength"`
	RemainingLimits    []string             `json:"remaining_limits,omitempty"`
	Status             DeliveryStatus       `json:"status"`
	Version            uint64               `json:"version"`
	PredecessorTag     string               `json:"predecessor_tag,omitempty"`
	AuthTag            string               `json:"auth_tag"`
}

// legacyDeliveryWire is the authenticated P1 representation. It remains
// readable so adding application metadata cannot invalidate durable outcomes.
type legacyDeliveryWire struct {
	OwnerID         string               `json:"owner_id"`
	ID              string               `json:"id"`
	RunID           string               `json:"run_id"`
	RunLineageID    string               `json:"run_lineage_id"`
	AttemptID       string               `json:"attempt_id"`
	AcceptanceID    string               `json:"acceptance_id"`
	CandidateID     string               `json:"candidate_id"`
	CandidatePath   string               `json:"candidate_path"`
	CandidateHash   string               `json:"candidate_hash"`
	Strength        VerificationStrength `json:"strength"`
	RemainingLimits []string             `json:"remaining_limits,omitempty"`
	Status          DeliveryStatus       `json:"status"`
	Version         uint64               `json:"version"`
	PredecessorTag  string               `json:"predecessor_tag,omitempty"`
	AuthTag         string               `json:"auth_tag"`
}

func (r DeliveryRecord) MarshalJSON() ([]byte, error) {
	if err := validateDelivery(r); err != nil {
		return nil, err
	}
	if r.legacyFormat {
		wire := legacyDeliveryWire{
			OwnerID: r.owner.ID(), ID: r.id, RunID: r.runID, RunLineageID: r.runLineageID,
			AttemptID: r.attemptID, AcceptanceID: r.acceptanceID, CandidateID: r.candidateID,
			CandidatePath: r.candidatePath, CandidateHash: r.candidateHash, Strength: r.strength,
			RemainingLimits: r.RemainingLimits(), Status: r.status, Version: r.version,
			PredecessorTag: r.predecessorTag, AuthTag: r.legacyAuthTag,
		}
		return json.Marshal(wire)
	}
	wire := deliveryWire{
		OwnerID: r.owner.ID(), ID: r.id, RunID: r.runID, RunLineageID: r.runLineageID,
		AttemptID: r.attemptID, AcceptanceID: r.acceptanceID, CandidateID: r.candidateID,
		CandidatePath: r.candidatePath, CandidateHash: r.candidateHash, DestinationPath: r.destinationPath,
		ApplicationPlanned: r.applicationPlanned, ApplicationItems: r.ApplicationItems(), Strength: r.strength,
		RemainingLimits: r.RemainingLimits(), Status: r.status, Version: r.version,
		PredecessorTag: r.predecessorTag,
	}
	wire.AuthTag = sign(r.owner, wireWithoutDeliveryTag(wire))
	return json.Marshal(wire)
}

func (*DeliveryRecord) UnmarshalJSON([]byte) error {
	return fmt.Errorf("Delivery records must be restored by their Outcome Governor")
}

func (g *Governor) RestoreDelivery(data []byte) (DeliveryRecord, error) {
	if g == nil || g.owner == nil {
		return DeliveryRecord{}, fmt.Errorf("Outcome Governor is required")
	}
	var wire deliveryWire
	if err := recordauth.DecodeStrict(data, &wire); err != nil {
		return DeliveryRecord{}, err
	}
	if wire.OwnerID != g.owner.ID() || !verify(g.owner, wire.AuthTag, wireWithoutDeliveryTag(wire)) {
		return g.restoreLegacyDelivery(data)
	}
	record := DeliveryRecord{
		owner: g.owner, id: wire.ID, runID: wire.RunID, runLineageID: wire.RunLineageID,
		attemptID: wire.AttemptID, acceptanceID: wire.AcceptanceID, candidateID: wire.CandidateID,
		candidatePath: wire.CandidatePath, candidateHash: wire.CandidateHash, destinationPath: wire.DestinationPath,
		applicationPlanned: wire.ApplicationPlanned || wire.Version > 1,
		applicationItems:   append([]ApplicationItem(nil), wire.ApplicationItems...), strength: wire.Strength,
		remainingLimits: append([]string(nil), wire.RemainingLimits...), status: wire.Status,
		version: wire.Version, predecessorTag: wire.PredecessorTag,
	}
	if err := validateDelivery(record); err != nil {
		return DeliveryRecord{}, err
	}
	return record, nil
}

func (g *Governor) restoreLegacyDelivery(data []byte) (DeliveryRecord, error) {
	var wire legacyDeliveryWire
	if err := recordauth.DecodeStrict(data, &wire); err != nil {
		return DeliveryRecord{}, fmt.Errorf("Delivery authentication failed")
	}
	unsigned := wire
	unsigned.AuthTag = ""
	if wire.OwnerID != g.owner.ID() || !verify(g.owner, wire.AuthTag, unsigned) {
		return DeliveryRecord{}, fmt.Errorf("Delivery authentication failed")
	}
	record := DeliveryRecord{
		owner: g.owner, id: wire.ID, runID: wire.RunID, runLineageID: wire.RunLineageID,
		attemptID: wire.AttemptID, acceptanceID: wire.AcceptanceID, candidateID: wire.CandidateID,
		candidatePath: wire.CandidatePath, candidateHash: wire.CandidateHash,
		destinationPath: wire.CandidatePath, strength: wire.Strength,
		remainingLimits: append([]string(nil), wire.RemainingLimits...), status: wire.Status,
		applicationPlanned: wire.Status == Delivered, version: wire.Version, predecessorTag: wire.PredecessorTag,
		legacyAuthTag: wire.AuthTag, legacyFormat: true,
	}
	if err := validateDelivery(record); err != nil {
		return DeliveryRecord{}, err
	}
	return record, nil
}

func ValidateDeliverySuccessor(previous, next DeliveryRecord) error {
	if err := validateDelivery(previous); err != nil {
		return err
	}
	if err := validateDelivery(next); err != nil {
		return err
	}
	if previous.owner != next.owner || previous.id != next.id || previous.runID != next.runID ||
		previous.runLineageID != next.runLineageID || previous.attemptID != next.attemptID ||
		previous.acceptanceID != next.acceptanceID || previous.candidateID != next.candidateID ||
		previous.candidatePath != next.candidatePath || previous.candidateHash != next.candidateHash ||
		previous.destinationPath != next.destinationPath || previous.strength != next.strength ||
		(previous.applicationPlanned && !next.applicationPlanned) ||
		previous.status != DeliveryCandidate || (next.status != DeliveryCandidate && next.status != Delivered) ||
		next.version != previous.version+1 || next.predecessorTag != previous.authenticationTag() {
		return fmt.Errorf("Delivery successor changed immutable facts or skipped transition")
	}
	if len(previous.remainingLimits) != len(next.remainingLimits) {
		return fmt.Errorf("Delivery successor changed remaining limits")
	}
	for index := range previous.remainingLimits {
		if previous.remainingLimits[index] != next.remainingLimits[index] {
			return fmt.Errorf("Delivery successor changed remaining limits")
		}
	}
	if err := validateApplicationSuccessor(previous.applicationItems, next.applicationItems, next.status); err != nil {
		return err
	}
	if !previous.applicationPlanned && next.applicationPlanned {
		legacyDirectDelivery := previous.legacyFormat && next.legacyFormat && next.status == Delivered
		if !legacyDirectDelivery && (previous.version != 1 || next.status != DeliveryCandidate) {
			return fmt.Errorf("application plan was introduced outside the initial planning transition")
		}
	} else if previous.applicationPlanned != next.applicationPlanned {
		return fmt.Errorf("Delivery successor changed application planning state")
	}
	return nil
}

func validateEvidence(record EvidenceRecord) error {
	if record.owner == nil || !validID(record.id) || !validID(record.runID) ||
		!validID(record.runLineageID) || !validID(record.attemptID) ||
		!validID(record.contractRevisionID) || record.contractIdentity == "" {
		return fmt.Errorf("invalid Evidence identity")
	}
	if (record.candidateID == "") != (record.candidateHash == "") {
		return fmt.Errorf("Evidence candidate identity is incomplete")
	}
	if record.source == SourceExecution && record.executionFact != nil && record.finding == nil && record.repairDiagnosis == nil {
		return record.executionFact.Validate()
	}
	if record.source == SourceHarness && record.finding != nil && record.executionFact == nil && record.repairDiagnosis == nil {
		return record.finding.Validate()
	}
	if record.source == SourceDiagnosis && record.repairDiagnosis != nil && record.executionFact == nil && record.finding == nil {
		return record.repairDiagnosis.Validate()
	}
	return fmt.Errorf("Evidence source does not match its payload")
}

func validateAcceptance(record AcceptanceRecord) error {
	if record.owner == nil || !validID(record.id) || !validID(record.runID) ||
		!validID(record.runLineageID) || !validID(record.attemptID) ||
		!validID(record.contractRevisionID) || record.contractIdentity == "" || len(record.evidenceIDs) == 0 {
		return fmt.Errorf("invalid Acceptance identity")
	}
	for _, id := range record.evidenceIDs {
		if !validID(id) {
			return fmt.Errorf("invalid Evidence link")
		}
	}
	switch record.strength {
	case Verified:
		if len(record.unmetConditions) != 0 || record.blocksCompletion {
			return fmt.Errorf("verified Acceptance has unmet conditions")
		}
	case PartiallyVerified, Unverified:
	default:
		return fmt.Errorf("invalid Verification strength")
	}
	if record.blocksCompletion && (record.strength != Unverified || len(record.unmetConditions) == 0) {
		return fmt.Errorf("blocking Acceptance requires an unverified unmet condition")
	}
	return nil
}

func validateDelivery(record DeliveryRecord) error {
	if record.owner == nil || !validID(record.id) || !validID(record.runID) ||
		!validID(record.runLineageID) || !validID(record.attemptID) || !validID(record.acceptanceID) ||
		!validID(record.candidateID) || record.candidatePath == "" || record.candidateHash == "" ||
		record.destinationPath == "" || record.version == 0 {
		return fmt.Errorf("invalid Delivery identity")
	}
	if record.strength != Verified && record.strength != PartiallyVerified && record.strength != Unverified {
		return fmt.Errorf("invalid Delivery Verification strength")
	}
	if record.strength != Verified && len(record.remainingLimits) == 0 {
		return fmt.Errorf("limited verification requires Delivery limits")
	}
	if !filepath.IsAbs(record.destinationPath) || filepath.Clean(record.destinationPath) != record.destinationPath ||
		(record.version == 1) != (record.predecessorTag == "") {
		return fmt.Errorf("invalid Delivery version chain")
	}
	for _, item := range record.applicationItems {
		if err := validateApplicationItem(item); err != nil {
			return err
		}
	}
	switch record.status {
	case DeliveryCandidate:
	case Delivered:
		if record.version < 2 || !record.applicationPlanned {
			return fmt.Errorf("delivered record must follow a candidate")
		}
		for _, item := range record.applicationItems {
			if item.State != ApplicationApplied {
				return fmt.Errorf("delivered record contains unapplied items")
			}
		}
	default:
		return fmt.Errorf("invalid Delivery status")
	}
	return nil
}

func (r DeliveryRecord) authenticationTag() string {
	if r.legacyFormat && r.legacyAuthTag != "" {
		return r.legacyAuthTag
	}
	wire := deliveryWire{
		OwnerID: r.owner.ID(), ID: r.id, RunID: r.runID, RunLineageID: r.runLineageID,
		AttemptID: r.attemptID, AcceptanceID: r.acceptanceID, CandidateID: r.candidateID,
		CandidatePath: r.candidatePath, CandidateHash: r.candidateHash, DestinationPath: r.destinationPath,
		ApplicationPlanned: r.applicationPlanned, ApplicationItems: r.ApplicationItems(), Strength: r.strength,
		RemainingLimits: r.RemainingLimits(), Status: r.status, Version: r.version,
		PredecessorTag: r.predecessorTag,
	}
	return sign(r.owner, wireWithoutDeliveryTag(wire))
}

func validateApplicationItem(item ApplicationItem) error {
	if !filepath.IsLocal(filepath.FromSlash(item.Path)) || item.Path == "." {
		return fmt.Errorf("invalid Delivery application path")
	}
	switch item.Kind {
	case work.ChangeCreate:
		if item.BaselineHash != "" || item.CandidateHash == "" {
			return fmt.Errorf("invalid create application item")
		}
	case work.ChangeUpdate:
		if item.BaselineHash == "" || item.CandidateHash == "" {
			return fmt.Errorf("invalid update application item")
		}
	case work.ChangeDelete:
		if item.BaselineHash == "" || item.CandidateHash != "" {
			return fmt.Errorf("invalid delete application item")
		}
	case work.ChangeCreateDirectory:
		if item.BaselineHash != "" || item.CandidateHash != "" || item.BaselineMode != 0 {
			return fmt.Errorf("invalid create-directory application item")
		}
	case work.ChangeDeleteDirectory:
		if item.BaselineHash != "" || item.CandidateHash != "" {
			return fmt.Errorf("invalid delete-directory application item")
		}
	default:
		return fmt.Errorf("invalid Delivery application kind")
	}
	switch item.State {
	case ApplicationPending, ApplicationApplied, ApplicationConflicted:
	default:
		return fmt.Errorf("invalid Delivery application state")
	}
	if item.BackupPath != "" && (!filepath.IsAbs(item.BackupPath) || filepath.Clean(item.BackupPath) != item.BackupPath) {
		return fmt.Errorf("invalid Delivery backup path")
	}
	return nil
}

func validateApplicationSuccessor(previous, next []ApplicationItem, status DeliveryStatus) error {
	if len(previous) == 0 {
		if status == Delivered && len(next) != 0 {
			return fmt.Errorf("application plan cannot be introduced as delivered")
		}
		for _, item := range next {
			if item.State != ApplicationPending || item.BackupPath != "" || item.Detail != "" {
				return fmt.Errorf("new application plan must contain pending items")
			}
		}
		return nil
	}
	if len(previous) != len(next) {
		return fmt.Errorf("Delivery successor changed application item count")
	}
	changed := 0
	for index := range previous {
		left, right := previous[index], next[index]
		if left.Path != right.Path || left.Kind != right.Kind || left.BaselineHash != right.BaselineHash || left.BaselineMode != right.BaselineMode ||
			left.CandidateHash != right.CandidateHash || left.Mode != right.Mode {
			return fmt.Errorf("Delivery successor changed immutable application facts")
		}
		if left != right {
			changed++
			prepared := left.State == ApplicationPending && right.State == ApplicationPending && left.BackupPath == "" && right.BackupPath != ""
			advanced := left.State == ApplicationPending && (right.State == ApplicationApplied || right.State == ApplicationConflicted) && left.BackupPath == right.BackupPath
			reconciled := left.State == ApplicationConflicted && (right.State == ApplicationPending || right.State == ApplicationApplied) && left.BackupPath == right.BackupPath
			drifted := left.State == ApplicationApplied && right.State == ApplicationConflicted && left.BackupPath == right.BackupPath
			if !prepared && !advanced && !reconciled && !drifted {
				return fmt.Errorf("invalid Delivery item successor")
			}
		}
	}
	if status == Delivered {
		if changed != 0 {
			return fmt.Errorf("delivery confirmation cannot change application facts")
		}
		for _, item := range next {
			if item.State != ApplicationApplied {
				return fmt.Errorf("delivery confirmation requires applied items")
			}
		}
		return nil
	}
	if changed != 1 {
		return fmt.Errorf("candidate Delivery successor must advance one application item")
	}
	return nil
}

func wireWithoutEvidenceTag(wire evidenceWire) evidenceWire       { wire.AuthTag = ""; return wire }
func wireWithoutAcceptanceTag(wire acceptanceWire) acceptanceWire { wire.AuthTag = ""; return wire }
func wireWithoutDeliveryTag(wire deliveryWire) deliveryWire       { wire.AuthTag = ""; return wire }

func sign(owner *recordauth.Owner, wire any) string {
	data, err := json.Marshal(wire)
	if err != nil {
		panic(fmt.Sprintf("encode Outcome record: %v", err))
	}
	return owner.Sign(data)
}

func verify(owner *recordauth.Owner, tag string, wire any) bool {
	data, err := json.Marshal(wire)
	return err == nil && owner.Verify(tag, data)
}
