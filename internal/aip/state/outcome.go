package state

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

func (s *Store) SaveEvidence(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, records ...outcome.EvidenceRecord) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	var root *os.Root
	var runDir string
	defer func() {
		if root != nil {
			root.Close()
		}
	}()
	for _, record := range records {
		if err := contextError(ctx); err != nil {
			return err
		}
		if err := outcome.ValidateEvidenceForWork(record, contract, run, attempt); err != nil {
			return err
		}
		if root == nil {
			var err error
			root, runDir, err = s.openCurrentWork(run, attempt)
			if err != nil {
				return err
			}
		}
		data, err := encodeRecord(record)
		if err != nil {
			return err
		}
		if err := rootedAtomicCreate(root, filepath.Join(runDir, evidenceFile(record.ID())), data, 0o600); err != nil {
			return err
		}
	}
	return nil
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
	if err := outcome.ValidateEvidenceForWork(record, contract, run, attempt); err != nil {
		return outcome.EvidenceRecord{}, err
	}
	return record, nil
}

// LoadAttemptEvidence returns the selected persisted Attempts' authenticated
// evidence in lexical record order, without duplicates. It scans the existing
// Run ledger once; no secondary index or cached task state is introduced.
func (s *Store) LoadAttemptEvidence(outcomeGovernor *outcome.Governor, workGovernor *work.Governor, runID string, sequences ...int) ([]outcome.EvidenceRecord, error) {
	if len(sequences) == 0 {
		return nil, fmt.Errorf("positive attempt sequence is required")
	}
	for _, sequence := range sequences {
		if sequence <= 0 {
			return nil, fmt.Errorf("positive attempt sequence is required")
		}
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
	runs, err := loadRunChain(root, workGovernor, runDir, runID, false)
	if err != nil {
		return nil, err
	}
	latestRun := runs[len(runs)-1]
	linked := latestRun.AttemptIDs()
	attempts := make(map[string]work.AttemptRecord, len(sequences))
	for _, sequence := range sequences {
		if sequence > len(linked) {
			return nil, fmt.Errorf("Attempt sequence is not linked by the authoritative Run")
		}
		if _, loaded := attempts[linked[sequence-1]]; loaded {
			continue
		}
		chain, err := loadAttemptChain(root, workGovernor, runDir, runID, sequence)
		if err != nil {
			return nil, err
		}
		attempt := chain[len(chain)-1]
		attempts[attempt.ID()] = attempt
	}
	return loadAttemptEvidence(root, outcomeGovernor, workGovernor, runDir, work.TaskContractRevision{}, latestRun, attempts)
}

func loadAttemptEvidence(root *os.Root, governor *outcome.Governor, wg *work.Governor, runDir string, contract work.TaskContractRevision, run work.RunRecord, attempts map[string]work.AttemptRecord) ([]outcome.EvidenceRecord, error) {
	contracts := make(map[string]work.TaskContractRevision, len(attempts))
	for id, attempt := range attempts {
		resolved, _, err := loadAttemptWork(root, wg, runDir, contract, run, attempt)
		if err != nil {
			return nil, err
		}
		contracts[id] = resolved
		contract = resolved
	}
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(runDir))
	if err != nil {
		return nil, fmt.Errorf("list Evidence: %w", err)
	}
	// ReadDir is sorted; authenticated filename identities also prevent aliases.
	records := make([]outcome.EvidenceRecord, 0)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "evidence-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, "evidence-"), ".json")
		record, loadErr := loadEvidence(root, governor, runDir, id)
		if loadErr != nil {
			return nil, loadErr
		}
		attempt, requested := attempts[record.AttemptID()]
		if !requested {
			continue
		}
		if err := outcome.ValidateEvidenceForWork(record, contracts[attempt.ID()], run, attempt); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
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
	return loadAcceptance(root, outcomeGovernor, workGovernor, runDir, contract, run, attempt, acceptanceID, nil)
}

func loadAcceptance(root *os.Root, outcomeGovernor *outcome.Governor, workGovernor *work.Governor, runDir string, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, acceptanceID string, authenticatedEvidence map[string]outcome.EvidenceRecord) (outcome.AcceptanceRecord, error) {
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
	attempt, err = loadOutcomeAttempt(root, workGovernor, runDir, run, attempt, record.AttemptID())
	if err != nil {
		return outcome.AcceptanceRecord{}, err
	}
	contract, run, err = loadAttemptWork(root, workGovernor, runDir, contract, run, attempt)
	if err != nil {
		return outcome.AcceptanceRecord{}, err
	}
	evidence := make([]outcome.EvidenceRecord, 0, len(record.EvidenceIDs()))
	for _, id := range record.EvidenceIDs() {
		item, found := authenticatedEvidence[id]
		if !found {
			var loadErr error
			item, loadErr = loadEvidence(root, outcomeGovernor, runDir, id)
			if loadErr != nil {
				return outcome.AcceptanceRecord{}, loadErr
			}
		}
		evidence = append(evidence, item)
	}
	if err := outcome.ValidateAcceptanceForWork(record, contract, run, attempt, evidence); err != nil {
		return outcome.AcceptanceRecord{}, err
	}
	return record, nil
}

// PublishRunOutcome commits the assessment and Delivery together through the
// Run version. Reverification preserves an existing Delivery unchanged.
func (s *Store) PublishRunOutcome(ctx context.Context, contract work.TaskContractRevision, previousRun, finalRun work.RunRecord, attempt work.AttemptRecord, acceptance outcome.AcceptanceRecord, evidence []outcome.EvidenceRecord, delivery outcome.DeliveryRecord) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if err := outcome.ValidateAcceptanceForWork(acceptance, contract, previousRun, attempt, evidence); err != nil {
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
	for _, item := range evidence {
		if err := requirePersisted(root, filepath.Join(runDir, evidenceFile(item.ID())), item); err != nil {
			return fmt.Errorf("compare Evidence %q: %w", item.ID(), err)
		}
	}
	if err := createOrRequireRecord(root, filepath.Join(runDir, acceptanceFile(acceptance.ID())), acceptance); err != nil {
		return fmt.Errorf("persist Acceptance: %w", err)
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
	runDir, contract, run, attempt, err := loadCurrentWork(root, workGovernor, runID)
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	return loadDelivery(root, outcomeGovernor, workGovernor, runDir, contract, run, attempt, deliveryID)
}

func loadDelivery(root *os.Root, outcomeGovernor *outcome.Governor, workGovernor *work.Governor, runDir string, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, deliveryID string) (outcome.DeliveryRecord, error) {
	chain, err := loadVersionChain(root, runDir, "delivery-"+deliveryID+"-v", "Delivery", outcomeGovernor.RestoreDelivery,
		func(record outcome.DeliveryRecord) bool { return record.ID() == deliveryID }, outcome.ValidateDeliverySuccessor, false)
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	previous := chain[len(chain)-1]
	attempt, err = loadOutcomeAttempt(root, workGovernor, runDir, run, attempt, previous.AttemptID())
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	_, run, err = loadAttemptWork(root, workGovernor, runDir, contract, run, attempt)
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	acceptanceData, err := root.ReadFile(filepath.Join(runDir, acceptanceFile(previous.AcceptanceID())))
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	acceptance, err := outcomeGovernor.RestoreAcceptance(acceptanceData)
	if err != nil {
		return outcome.DeliveryRecord{}, err
	}
	if err := outcome.ValidateDeliveryForWork(previous, run, attempt, acceptance); err != nil {
		return outcome.DeliveryRecord{}, err
	}
	return previous, nil
}

// LoadRunOutcome shares one authenticated work read across the records used by
// presentation. It owns no product state and retains nothing between calls.
func (s *Store) LoadRunOutcome(og *outcome.Governor, wg *work.Governor, expected work.RunRecord) (*outcome.DeliveryRecord, *outcome.AcceptanceRecord, []outcome.EvidenceRecord, error) {
	root, err := s.openRoot(false)
	if err != nil {
		return nil, nil, nil, err
	}
	defer root.Close()
	runDir, contract, run, attempt, err := loadCurrentWork(root, wg, expected.ID())
	if err != nil {
		return nil, nil, nil, err
	}
	if err := requireLatestRun(root, runDir, expected); err != nil {
		return nil, nil, nil, err
	}
	var delivery *outcome.DeliveryRecord
	if ids := run.DeliveryRecordIDs(); len(ids) != 0 {
		record, err := loadDelivery(root, og, wg, runDir, contract, run, attempt, ids[len(ids)-1])
		if err != nil {
			return nil, nil, nil, fmt.Errorf("load Delivery: %w", err)
		}
		delivery = &record
	}
	acceptanceID := run.AcceptanceID()
	if acceptanceID == "" && delivery != nil && delivery.AttemptID() == attempt.ID() {
		acceptanceID = delivery.AcceptanceID()
	}
	evidence, err := loadAttemptEvidence(root, og, wg, runDir, contract, run, map[string]work.AttemptRecord{attempt.ID(): attempt})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load current work report: %w", err)
	}
	var acceptance *outcome.AcceptanceRecord
	if acceptanceID != "" {
		authenticatedEvidence := make(map[string]outcome.EvidenceRecord, len(evidence))
		for _, record := range evidence {
			authenticatedEvidence[record.ID()] = record
		}
		record, err := loadAcceptance(root, og, wg, runDir, contract, run, attempt, acceptanceID, authenticatedEvidence)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("load Acceptance: %w", err)
		}
		acceptance = &record
	}
	if err := requireLatestRun(root, runDir, run); err != nil {
		return nil, nil, nil, err
	}
	return delivery, acceptance, evidence, nil
}

// Historical findings retain the task meaning under which they were produced.
// Resolve that meaning from the authenticated Run chain, never from chat history.
func loadAttemptWork(root *os.Root, governor *work.Governor, runDir string, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord) (work.TaskContractRevision, work.RunRecord, error) {
	if attempt.ContractRevisionID() != run.ContractRevisionID() {
		history, err := loadRunChain(root, governor, runDir, run.ID(), true)
		if err != nil {
			return work.TaskContractRevision{}, work.RunRecord{}, err
		}
		for i := len(history) - 1; i >= 0; i-- {
			if history[i].ContractRevisionID() == attempt.ContractRevisionID() {
				run = history[i]
				break
			}
		}
	}
	ids := run.AttemptIDs()
	if attempt.Sequence() < 1 || attempt.Sequence() > len(ids) || ids[attempt.Sequence()-1] != attempt.ID() ||
		attempt.RunID() != run.ID() || attempt.RunLineageID() != run.LineageID() ||
		attempt.ContractRevisionID() != run.ContractRevisionID() || attempt.ContractIdentity() != run.ContractIdentity() ||
		attempt.AuthorityGrantID() != run.AuthorityGrantID() {
		return work.TaskContractRevision{}, work.RunRecord{}, fmt.Errorf("historical Attempt does not match Run")
	}
	if contract.ID() != run.ContractRevisionID() {
		revision, err := contractRevisionFromID(run.ContractRevisionID())
		if err != nil {
			return work.TaskContractRevision{}, work.RunRecord{}, err
		}
		contract, err = loadTaskContract(root, governor, runDir, run.ID(), revision)
		if err != nil {
			return work.TaskContractRevision{}, work.RunRecord{}, err
		}
	}
	if contract.Identity() != run.ContractIdentity() {
		return work.TaskContractRevision{}, work.RunRecord{}, fmt.Errorf("historical task identity does not match Run")
	}
	return contract, run, nil
}

// Reuse loadCurrentWork's authenticated Attempt; historical outcomes keep their own chain.
func loadOutcomeAttempt(root *os.Root, governor *work.Governor, runDir string, run work.RunRecord, current work.AttemptRecord, attemptID string) (work.AttemptRecord, error) {
	for sequence, id := range run.AttemptIDs() {
		if id != attemptID {
			continue
		}
		if current.Sequence() == sequence+1 {
			return current, nil
		}
		chain, err := loadAttemptChain(root, governor, runDir, run.ID(), sequence+1)
		if err != nil {
			return work.AttemptRecord{}, err
		}
		return chain[len(chain)-1], nil
	}
	return work.AttemptRecord{}, fmt.Errorf("outcome Attempt is not in this Run")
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
	runs, err := loadRunChain(root, governor, runDir, runID, false)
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
	record, err := governor.RestoreEvidence(data)
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	if record.ID() != evidenceID {
		return outcome.EvidenceRecord{}, fmt.Errorf("Evidence path does not match record identity")
	}
	return record, nil
}

func evidenceFile(id string) string   { return "evidence-" + id + ".json" }
func acceptanceFile(id string) string { return "acceptance-" + id + ".json" }
func deliveryFile(id string, version uint64) string {
	return fmt.Sprintf("delivery-%s-v%020d.json", id, version)
}
