package outcome

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/recordauth"
	"reasonix/internal/aip/work"
)

type ApplicationState string

const (
	ApplicationPending    ApplicationState = "pending"
	ApplicationApplied    ApplicationState = "applied"
	ApplicationConflicted ApplicationState = "conflicted"
)

type ApplicationItem struct {
	Path          string           `json:"path"`
	Kind          work.ChangeKind  `json:"kind"`
	BaselineHash  string           `json:"baseline_hash,omitempty"`
	BaselineMode  uint32           `json:"baseline_mode,omitempty"`
	CandidateHash string           `json:"candidate_hash,omitempty"`
	Mode          uint32           `json:"mode,omitempty"`
	State         ApplicationState `json:"state"`
	BackupPath    string           `json:"backup_path,omitempty"`
	Detail        string           `json:"detail,omitempty"`
}

type DeliveryRecord struct {
	owner              *recordauth.Owner
	id                 string
	runID              string
	runLineageID       string
	attemptID          string
	acceptanceID       string
	candidateID        string
	candidatePath      string
	candidateHash      string
	destinationPath    string
	applicationItems   []ApplicationItem
	applicationPlanned bool
	strength           VerificationStrength
	remainingLimits    []string
	status             DeliveryStatus
	version            uint64
	predecessorTag     string
	legacyAuthTag      string
	legacyFormat       bool
}

func (r DeliveryRecord) ID() string              { return r.id }
func (r DeliveryRecord) RunID() string           { return r.runID }
func (r DeliveryRecord) RunLineageID() string    { return r.runLineageID }
func (r DeliveryRecord) AttemptID() string       { return r.attemptID }
func (r DeliveryRecord) AcceptanceID() string    { return r.acceptanceID }
func (r DeliveryRecord) CandidateID() string     { return r.candidateID }
func (r DeliveryRecord) CandidatePath() string   { return r.candidatePath }
func (r DeliveryRecord) CandidateHash() string   { return r.candidateHash }
func (r DeliveryRecord) DestinationPath() string { return r.destinationPath }
func (r DeliveryRecord) ApplicationItems() []ApplicationItem {
	return append([]ApplicationItem(nil), r.applicationItems...)
}

// ExportBackups restores the original names, never the live workspace. The
// selected directory may already contain newer files with those same names.
func (r DeliveryRecord) ExportBackups(parent string) (string, error) {
	var dir string
	for _, item := range r.applicationItems {
		if item.BackupPath == "" {
			continue
		}
		data, err := os.ReadFile(item.BackupPath)
		if err != nil || digest(data) != item.BaselineHash {
			return "", fmt.Errorf("无法还原 %s：备份缺失或内容已改变", item.Path)
		}
		if dir == "" {
			dir, err = os.MkdirTemp(parent, "AIP-修改前-")
			if err != nil {
				return "", err
			}
		}
		name := filepath.Join(dir, filepath.FromSlash(item.Path))
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return "", err
		}
		if err := os.WriteFile(name, data, os.FileMode(item.BaselineMode).Perm()); err != nil {
			return "", err
		}
	}
	if dir == "" {
		return "", fmt.Errorf("本次没有需要还原的原文件")
	}
	return dir, nil
}

func (r DeliveryRecord) ApplicationPlanned() bool       { return r.applicationPlanned }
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
		candidateHash: attempt.CandidateHash(), destinationPath: candidate.SourcePath(), strength: acceptance.Strength(),
		remainingLimits: cleanLimits, status: DeliveryCandidate, version: 1,
	}, nil
}

func (g *Governor) PlanApplication(previous DeliveryRecord, changes []work.CandidateChange) (DeliveryRecord, error) {
	if g == nil || !g.owner.Owns(previous.owner) || previous.status != DeliveryCandidate || previous.version != 1 || len(previous.applicationItems) != 0 {
		return DeliveryRecord{}, fmt.Errorf("only the Outcome Governor can plan an initial candidate application")
	}
	items := make([]ApplicationItem, len(changes))
	for index, change := range changes {
		items[index] = ApplicationItem{
			Path: change.Path, Kind: change.Kind, BaselineHash: change.BaselineHash,
			BaselineMode: change.BaselineMode, CandidateHash: change.CandidateHash,
			Mode: change.Mode, State: ApplicationPending,
		}
		if err := validateApplicationItem(items[index]); err != nil {
			return DeliveryRecord{}, err
		}
	}
	next := deliverySuccessor(previous)
	next.applicationItems = items
	next.applicationPlanned = true
	return next, nil
}

func (g *Governor) PrepareApplicationItem(previous DeliveryRecord, index int, backupPath string) (DeliveryRecord, error) {
	if g == nil || !g.owner.Owns(previous.owner) || previous.status != DeliveryCandidate || index < 0 || index >= len(previous.applicationItems) {
		return DeliveryRecord{}, fmt.Errorf("valid pending Delivery item is required")
	}
	item := previous.applicationItems[index]
	if item.State != ApplicationPending || item.BackupPath != "" || strings.TrimSpace(backupPath) == "" {
		return DeliveryRecord{}, fmt.Errorf("Delivery item cannot be prepared")
	}
	next := deliverySuccessor(previous)
	next.applicationItems[index].BackupPath = filepath.Clean(backupPath)
	return next, nil
}

func (g *Governor) RecordApplicationItem(previous DeliveryRecord, index int, state ApplicationState, detail string) (DeliveryRecord, error) {
	if g == nil || !g.owner.Owns(previous.owner) || previous.status != DeliveryCandidate || index < 0 || index >= len(previous.applicationItems) {
		return DeliveryRecord{}, fmt.Errorf("valid pending Delivery item is required")
	}
	from := previous.applicationItems[index].State
	valid := from == ApplicationPending && (state == ApplicationApplied || state == ApplicationConflicted) ||
		from == ApplicationConflicted && (state == ApplicationPending || state == ApplicationApplied) ||
		from == ApplicationApplied && state == ApplicationConflicted
	if !valid {
		return DeliveryRecord{}, fmt.Errorf("invalid Delivery item transition")
	}
	next := deliverySuccessor(previous)
	next.applicationItems[index].State = state
	next.applicationItems[index].Detail = strings.TrimSpace(detail)
	return next, nil
}

func (g *Governor) ConfirmDelivery(previous DeliveryRecord) (DeliveryRecord, error) {
	if g == nil || !g.owner.Owns(previous.owner) || previous.status != DeliveryCandidate || !previous.applicationPlanned {
		return DeliveryRecord{}, fmt.Errorf("only the Outcome Governor can deliver a current candidate")
	}
	for _, item := range previous.applicationItems {
		if item.State != ApplicationApplied {
			return DeliveryRecord{}, fmt.Errorf("all Delivery items must be applied before confirmation")
		}
	}
	next := deliverySuccessor(previous)
	next.status = Delivered
	return next, nil
}

func deliverySuccessor(previous DeliveryRecord) DeliveryRecord {
	next := previous
	next.remainingLimits = previous.RemainingLimits()
	next.applicationItems = previous.ApplicationItems()
	next.predecessorTag = previous.authenticationTag()
	next.version++
	next.legacyAuthTag = ""
	next.legacyFormat = false
	return next
}

func ValidateDeliveryForWork(record DeliveryRecord, run work.RunRecord, attempt work.AttemptRecord, acceptance AcceptanceRecord) error {
	if err := ValidateDeliveryForCandidate(record, run, attempt); err != nil {
		return err
	}
	if acceptance.runID != run.ID() || acceptance.runLineageID != run.LineageID() ||
		acceptance.attemptID != attempt.ID() || acceptance.contractRevisionID != run.ContractRevisionID() ||
		acceptance.contractIdentity != run.ContractIdentity() {
		return fmt.Errorf("Acceptance does not belong to supplied work")
	}
	if record.acceptanceID != acceptance.ID() || record.strength != acceptance.Strength() {
		return fmt.Errorf("Delivery does not belong to supplied work and Acceptance")
	}
	return nil
}

// ValidateDeliveryForCandidate checks identity independently of later assessments.
func ValidateDeliveryForCandidate(record DeliveryRecord, run work.RunRecord, attempt work.AttemptRecord) error {
	if err := validateDelivery(record); err != nil {
		return err
	}
	if record.runID != run.ID() || record.runLineageID != run.LineageID() ||
		record.attemptID != attempt.ID() || record.candidateID != attempt.CandidateID() ||
		record.candidateHash != attempt.CandidateHash() {
		return fmt.Errorf("Delivery does not belong to supplied candidate")
	}
	return nil
}
