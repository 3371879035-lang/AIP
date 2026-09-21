package state

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

func (s *Store) SaveEvidence(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, record outcome.EvidenceRecord) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if err := outcome.ValidateEvidenceForWork(record, contract, run, attempt); err != nil {
		return err
	}
	root, runDir, err := s.openCurrentWork(run, attempt)
	if err != nil {
		return err
	}
	defer root.Close()
	data, err := encodeRecord(record)
	if err != nil {
		return err
	}
	return rootedAtomicCreate(root, filepath.Join(runDir, evidenceFile(record.ID())), data, 0o600)
}

func (s *Store) LoadEvidence(outcomeGovernor *outcome.Governor, workGovernor *work.Governor, runID, evidenceID string) (outcome.EvidenceRecord, error) {
	root, err := s.openRoot(false)
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	defer root.Close()
	runDir, contract, run, attempt, err := loadCurrentWork(root, workGovernor, runID)
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	record, err := loadEvidence(root, outcomeGovernor, runDir, evidenceID)
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	if record.ID() != evidenceID {
		return outcome.EvidenceRecord{}, fmt.Errorf("Evidence path does not match record identity")
	}
	if err := outcome.ValidateEvidenceForWork(record, contract, run, attempt); err != nil {
		return outcome.EvidenceRecord{}, err
	}
	return record, nil
}

// LoadAttemptEvidence returns every authenticated Evidence record linked to one
// persisted Attempt. It scans the existing Run ledger so Evidence keeps one
// authoritative storage representation and no secondary index can drift.
func (s *Store) LoadAttemptEvidence(outcomeGovernor *outcome.Governor, workGovernor *work.Governor, runID string, sequence int) ([]outcome.EvidenceRecord, error) {
	if sequence <= 0 {
		return nil, fmt.Errorf("positive attempt sequence is required")
	}
	root, err := s.openRoot(false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, runID, false)
	if err != nil {
		return nil, err
	}
	runs, err := loadRunChain(root, workGovernor, runDir, runID)
	if err != nil {
		return nil, err
	}
	latestRun := runs[len(runs)-1]
	if sequence > len(latestRun.AttemptIDs()) {
		return nil, fmt.Errorf("Attempt sequence is not linked by the authoritative Run")
	}
	attempts, err := loadAttemptChain(root, workGovernor, runDir, runID, sequence)
	if err != nil {
		return nil, err
	}
	attempt := attempts[len(attempts)-1]
	revision, err := contractRevisionFromID(latestRun.ContractRevisionID())
	if err != nil {
		return nil, err
	}
	contract, err := loadTaskContract(root, workGovernor, runDir, runID, revision)
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(runDir))
	if err != nil {
		return nil, fmt.Errorf("list Evidence: %w", err)
	}
	names := make([]string, 0)
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasPrefix(name, "evidence-") && strings.HasSuffix(name, ".json") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	records := make([]outcome.EvidenceRecord, 0, len(names))
	seen := make(map[string]struct{})
	for _, name := range names {
		id := strings.TrimSuffix(strings.TrimPrefix(name, "evidence-"), ".json")
		record, loadErr := loadEvidence(root, outcomeGovernor, runDir, id)
		if loadErr != nil {
			return nil, loadErr
		}
		if record.ID() != id {
			return nil, fmt.Errorf("Evidence path does not match record identity")
		}
		if record.AttemptID() != attempt.ID() {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, fmt.Errorf("duplicate Evidence identity %q", id)
		}
		if err := outcome.ValidateEvidenceForWork(record, contract, latestRun, attempt); err != nil {
			return nil, err
		}
		seen[id] = struct{}{}
		records = append(records, record)
	}
	return records, nil
}

func (s *Store) SaveAcceptance(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, record outcome.AcceptanceRecord, evidence []outcome.EvidenceRecord) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if err := outcome.ValidateAcceptanceForWork(record, contract, run, attempt, evidence); err != nil {
		return err
	}
	root, runDir, err := s.openCurrentWork(run, attempt)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, item := range evidence {
		if err := requirePersisted(root, filepath.Join(runDir, evidenceFile(item.ID())), item); err != nil {
			return fmt.Errorf("compare Evidence %q: %w", item.ID(), err)
		}
	}
	data, err := encodeRecord(record)
	if err != nil {
		return err
	}
	return rootedAtomicCreate(root, filepath.Join(runDir, acceptanceFile(record.ID())), data, 0o600)
}

func (s *Store) LoadAcceptance(outcomeGovernor *outcome.Governor, workGovernor *work.Governor, runID, acceptanceID string) (outcome.AcceptanceRecord, error) {
	root, err := s.openRoot(false)
	if err != nil {
		return outcome.AcceptanceRecord{}, err
	}
	defer root.Close()
	runDir, contract, run, attempt, err := loadCurrentWork(root, workGovernor, runID)
	if err != nil {
		return outcome.AcceptanceRecord{}, err
	}
	data, err := root.ReadFile(filepath.Join(runDir, acceptanceFile(acceptanceID)))
	if err != nil {
		return outcome.AcceptanceRecord{}, err
	}
	record, err := outcomeGovernor.RestoreAcceptance(data)
	if err != nil {
		return outcome.AcceptanceRecord{}, err
	}
	if record.ID() != acceptanceID {
		return outcome.AcceptanceRecord{}, fmt.Errorf("Acceptance path does not match record identity")
	}
	evidence := make([]outcome.EvidenceRecord, 0, len(record.EvidenceIDs()))
	for _, id := range record.EvidenceIDs() {
		item, loadErr := loadEvidence(root, outcomeGovernor, runDir, id)
		if loadErr != nil {
			return outcome.AcceptanceRecord{}, loadErr
		}
		evidence = append(evidence, item)
	}
	if err := outcome.ValidateAcceptanceForWork(record, contract, run, attempt, evidence); err != nil {
		return outcome.AcceptanceRecord{}, err
	}
	return record, nil
}

func (s *Store) SaveDeliveryCandidate(ctx context.Context, run work.RunRecord, attempt work.AttemptRecord, acceptance outcome.AcceptanceRecord, record outcome.DeliveryRecord) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if record.Status() != outcome.DeliveryCandidate || record.Version() != 1 {
		return fmt.Errorf("initial Delivery must be a candidate")
	}
	if err := outcome.ValidateDeliveryForWork(record, run, attempt, acceptance); err != nil {
		return err
	}
	root, runDir, err := s.openCurrentWork(run, attempt)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := requirePersisted(root, filepath.Join(runDir, acceptanceFile(acceptance.ID())), acceptance); err != nil {
		return fmt.Errorf("compare Acceptance: %w", err)
	}
	data, err := encodeRecord(record)
	if err != nil {
		return err
	}
	return rootedAtomicCreate(root, filepath.Join(runDir, deliveryFile(record.ID(), record.Version())), data, 0o600)
}

// PublishRunOutcome commits the assessment and Delivery together through the
// Run version. Reverification preserves an existing Delivery unchanged.
func (s *Store) PublishRunOutcome(ctx context.Context, previousRun, finalRun work.RunRecord, attempt work.AttemptRecord, acceptance outcome.AcceptanceRecord, delivery outcome.DeliveryRecord) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if previousRun.Status() != work.RunRunning || (finalRun.Status() != work.RunCompleted && finalRun.Status() != work.RunBlocked) {
		return fmt.Errorf("Run outcome publication requires a running Run and completed or blocked successor")
	}
	previousIDs := previousRun.DeliveryRecordIDs()
	reusing := len(previousIDs) != 0 && previousIDs[len(previousIDs)-1] == delivery.ID()
	if !reusing && (delivery.Status() != outcome.DeliveryCandidate || delivery.Version() != 1) {
		return fmt.Errorf("new Delivery must be an initial candidate")
	}
	if finalRun.AcceptanceID() != acceptance.ID() || acceptance.RunID() != finalRun.ID() ||
		acceptance.RunLineageID() != finalRun.LineageID() || acceptance.AttemptID() != attempt.ID() ||
		acceptance.ContractRevisionID() != finalRun.ContractRevisionID() || acceptance.ContractIdentity() != finalRun.ContractIdentity() {
		return fmt.Errorf("latest Acceptance does not match the published work")
	}
	deliveryIDs := finalRun.DeliveryRecordIDs()
	if len(deliveryIDs) == 0 || deliveryIDs[len(deliveryIDs)-1] != delivery.ID() {
		return fmt.Errorf("Run outcome publication requires the offered Delivery link")
	}
	if err := work.ValidateRunSuccessor(previousRun, finalRun); err != nil {
		return err
	}
	if err := outcome.ValidateDeliveryForCandidate(delivery, finalRun, attempt); err != nil {
		return err
	}
	if !reusing {
		if err := outcome.ValidateDeliveryForWork(delivery, finalRun, attempt, acceptance); err != nil {
			return err
		}
	}
	root, runDir, err := s.openCurrentWork(previousRun, attempt)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := requirePersisted(root, filepath.Join(runDir, acceptanceFile(acceptance.ID())), acceptance); err != nil {
		return fmt.Errorf("compare Acceptance: %w", err)
	}
	deliveryPath := filepath.Join(runDir, deliveryFile(delivery.ID(), delivery.Version()))
	if reusing {
		if err := requirePersisted(root, deliveryPath, delivery); err != nil {
			return fmt.Errorf("compare retained Delivery: %w", err)
		}
	} else if err := createOrRequireRecord(root, deliveryPath, delivery); err != nil {
		return fmt.Errorf("persist Delivery candidate: %w", err)
	}
	if err := requireLatestRun(root, runDir, previousRun); err != nil {
		return fmt.Errorf("recheck current Run: %w", err)
	}
	return createRunVersion(root, runDir, finalRun)
}

func (s *Store) SaveDelivery(ctx context.Context, previous, next outcome.DeliveryRecord) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if err := outcome.ValidateDeliverySuccessor(previous, next); err != nil {
		return err
	}
	root, err := s.openRoot(true)
	if err != nil {
		return err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, next.RunID(), true)
	if err != nil {
		return err
	}
	if err := requirePersisted(root, filepath.Join(runDir, deliveryFile(previous.ID(), previous.Version())), previous); err != nil {
		return fmt.Errorf("compare previous Delivery: %w", err)
	}
	data, err := encodeRecord(next)
	if err != nil {
		return err
	}
	return rootedAtomicCreate(root, filepath.Join(runDir, deliveryFile(next.ID(), next.Version())), data, 0o600)
}

func (s *Store) LoadDelivery(outcomeGovernor *outcome.Governor, workGovernor *work.Governor, runID, deliveryID string) (outcome.DeliveryRecord, error) {
	root, err := s.openRoot(false)
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	defer root.Close()
	runDir, _, run, attempt, err := loadCurrentWork(root, workGovernor, runID)
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	initialData, err := root.ReadFile(filepath.Join(runDir, deliveryFile(deliveryID, 1)))
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	initial, err := outcomeGovernor.RestoreDelivery(initialData)
	if err != nil {
		return outcome.DeliveryRecord{}, fmt.Errorf("restore initial Delivery: %w", err)
	}
	if initial.ID() != deliveryID || initial.Version() != 1 {
		return outcome.DeliveryRecord{}, fmt.Errorf("initial Delivery path does not match record identity")
	}
	acceptanceData, err := root.ReadFile(filepath.Join(runDir, acceptanceFile(initial.AcceptanceID())))
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	acceptance, err := outcomeGovernor.RestoreAcceptance(acceptanceData)
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	versions, err := versionedFiles(root, runDir, "delivery-"+deliveryID+"-v")
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	var previous outcome.DeliveryRecord
	for index, file := range versions {
		data, readErr := root.ReadFile(filepath.Join(runDir, file.name))
		if readErr != nil {
			return outcome.DeliveryRecord{}, readErr
		}
		record, restoreErr := outcomeGovernor.RestoreDelivery(data)
		if restoreErr != nil {
			return outcome.DeliveryRecord{}, restoreErr
		}
		if record.ID() != deliveryID || record.Version() != file.version {
			return outcome.DeliveryRecord{}, fmt.Errorf("Delivery path does not match record identity")
		}
		if index > 0 {
			if err := outcome.ValidateDeliverySuccessor(previous, record); err != nil {
				return outcome.DeliveryRecord{}, err
			}
		}
		previous = record
	}
	if err := outcome.ValidateDeliveryForWork(previous, run, attempt, acceptance); err != nil {
		return outcome.DeliveryRecord{}, err
	}
	return previous, nil
}

func (s *Store) openCurrentWork(run work.RunRecord, attempt work.AttemptRecord) (*os.Root, string, error) {
	root, err := s.openRoot(true)
	if err != nil {
		return nil, "", err
	}
	runDir, err := prepareRunDirectory(root, run.ID(), true)
	if err != nil {
		root.Close()
		return nil, "", err
	}
	if err := requireLatestRun(root, runDir, run); err != nil {
		root.Close()
		return nil, "", err
	}
	if err := requirePersisted(root, filepath.Join(runDir, attemptFile(attempt.Sequence(), attempt.Version())), attempt); err != nil {
		root.Close()
		return nil, "", fmt.Errorf("compare current Attempt: %w", err)
	}
	return root, runDir, nil
}

func loadCurrentWork(root *os.Root, governor *work.Governor, runID string) (string, work.TaskContractRevision, work.RunRecord, work.AttemptRecord, error) {
	runDir, err := prepareRunDirectory(root, runID, false)
	if err != nil {
		return "", work.TaskContractRevision{}, work.RunRecord{}, work.AttemptRecord{}, err
	}
	runs, err := loadRunChain(root, governor, runDir, runID)
	if err != nil {
		return "", work.TaskContractRevision{}, work.RunRecord{}, work.AttemptRecord{}, err
	}
	latestRun := runs[len(runs)-1]
	attempts, err := loadAttemptChain(root, governor, runDir, runID, len(latestRun.AttemptIDs()))
	if err != nil {
		return "", work.TaskContractRevision{}, work.RunRecord{}, work.AttemptRecord{}, err
	}
	revision, err := contractRevisionFromID(runs[len(runs)-1].ContractRevisionID())
	if err != nil {
		return "", work.TaskContractRevision{}, work.RunRecord{}, work.AttemptRecord{}, err
	}
	contract, err := loadTaskContract(root, governor, runDir, runID, revision)
	if err != nil {
		return "", work.TaskContractRevision{}, work.RunRecord{}, work.AttemptRecord{}, err
	}
	return runDir, contract, latestRun, attempts[len(attempts)-1], nil
}

func loadEvidence(root *os.Root, governor *outcome.Governor, runDir, evidenceID string) (outcome.EvidenceRecord, error) {
	if !safeComponent(evidenceID) {
		return outcome.EvidenceRecord{}, fmt.Errorf("invalid Evidence id")
	}
	data, err := root.ReadFile(filepath.Join(runDir, evidenceFile(evidenceID)))
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	return governor.RestoreEvidence(data)
}

func evidenceFile(id string) string   { return "evidence-" + id + ".json" }
func acceptanceFile(id string) string { return "acceptance-" + id + ".json" }
func deliveryFile(id string, version uint64) string {
	return fmt.Sprintf("delivery-%s-v%020d.json", id, version)
}
