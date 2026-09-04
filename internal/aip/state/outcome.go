package state

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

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
