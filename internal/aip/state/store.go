package state

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
)

type Store struct {
	rootPath string
}

func NewStore(root string) *Store {
	return &Store{rootPath: root}
}

// SaveInitialWork publishes one complete authoritative work chain. Contract,
// Run, Attempt, and Authority become visible under the final Run directory only
// after every record has been durably staged.
func (s *Store) SaveInitialWork(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, grant authority.Grant) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if err := work.ValidateInitialWork(contract, run, attempt); err != nil {
		return err
	}
	if err := authority.ValidateForRun(grant, run); err != nil {
		return err
	}
	root, err := s.openRoot(true)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll("runs", 0o700); err != nil {
		return fmt.Errorf("create Runs directory: %w", err)
	}
	if err := requireDirectDirectory(root, "runs"); err != nil {
		return err
	}
	runsRoot, err := root.OpenRoot("runs")
	if err != nil {
		return fmt.Errorf("open Runs directory: %w", err)
	}
	defer runsRoot.Close()
	if _, err := runsRoot.Lstat(run.ID()); err == nil {
		return fmt.Errorf("Run %q already exists", run.ID())
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect initial Run: %w", err)
	}
	staging, err := createStagingDirectory(runsRoot, ".initial-")
	if err != nil {
		return err
	}
	cleanup := func(primary error) error {
		return errors.Join(primary, runsRoot.RemoveAll(staging))
	}
	stagingRoot, err := runsRoot.OpenRoot(staging)
	if err != nil {
		return cleanup(fmt.Errorf("open initial work staging directory: %w", err))
	}
	for _, item := range []struct {
		name   string
		record any
	}{
		{contract.ID() + ".json", contract},
		{"authority.json", grant},
		{attemptFile(attempt.Sequence(), attempt.Version()), attempt},
		{runFile(run.Version()), run},
	} {
		data, encodeErr := encodeRecord(item.record)
		if encodeErr != nil {
			_ = stagingRoot.Close()
			return cleanup(encodeErr)
		}
		if createErr := rootedAtomicCreate(stagingRoot, item.name, data, 0o600); createErr != nil {
			_ = stagingRoot.Close()
			return cleanup(createErr)
		}
	}
	if err := stagingRoot.Close(); err != nil {
		return cleanup(err)
	}
	if err := runsRoot.Rename(staging, run.ID()); err != nil {
		return cleanup(fmt.Errorf("publish initial work: %w", err))
	}
	return nil
}

func (s *Store) LoadAuthority(authorityGovernor *authority.Governor, workGovernor *work.Governor, runID string) (authority.Grant, error) {
	root, err := s.openRoot(false)
	if err != nil {
		return authority.Grant{}, err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, runID, false)
	if err != nil {
		return authority.Grant{}, err
	}
	runs, err := loadRunChain(root, workGovernor, runDir, runID)
	if err != nil {
		return authority.Grant{}, err
	}
	data, err := root.ReadFile(filepath.Join(runDir, "authority.json"))
	if err != nil {
		return authority.Grant{}, fmt.Errorf("read Authority Grant: %w", err)
	}
	grant, err := authorityGovernor.RestoreGrant(data)
	if err != nil {
		return authority.Grant{}, fmt.Errorf("restore Authority Grant: %w", err)
	}
	if err := authority.ValidateForRun(grant, runs[len(runs)-1]); err != nil {
		return authority.Grant{}, fmt.Errorf("validate Authority Grant: %w", err)
	}
	return grant, nil
}

func (s *Store) LoadTaskContract(governor *work.Governor, runID string, revision int) (work.TaskContractRevision, error) {
	if revision <= 0 {
		return work.TaskContractRevision{}, fmt.Errorf("positive task contract revision is required")
	}
	root, err := s.openRoot(false)
	if err != nil {
		return work.TaskContractRevision{}, err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, runID, false)
	if err != nil {
		return work.TaskContractRevision{}, err
	}
	return loadTaskContract(root, governor, runDir, runID, revision)
}

func (s *Store) LoadCurrentTaskContract(governor *work.Governor, runID string) (work.TaskContractRevision, error) {
	root, err := s.openRoot(false)
	if err != nil {
		return work.TaskContractRevision{}, err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, runID, false)
	if err != nil {
		return work.TaskContractRevision{}, err
	}
	runs, err := loadRunChain(root, governor, runDir, runID)
	if err != nil {
		return work.TaskContractRevision{}, err
	}
	revision, err := contractRevisionFromID(runs[len(runs)-1].ContractRevisionID())
	if err != nil {
		return work.TaskContractRevision{}, err
	}
	return loadTaskContract(root, governor, runDir, runID, revision)
}

func (s *Store) SaveAttempt(ctx context.Context, run work.RunRecord, previous, next work.AttemptRecord) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if err := work.ValidateAttemptSuccessor(previous, next); err != nil {
		return err
	}
	if err := work.ValidateCurrentAttempt(run, previous); err != nil {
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
	if err := requirePersisted(root, filepath.Join(runDir, attemptFile(previous.Sequence(), previous.Version())), previous); err != nil {
		return fmt.Errorf("compare previous Attempt: %w", err)
	}
	if err := requireLatestRun(root, runDir, run); err != nil {
		return fmt.Errorf("compare current Run: %w", err)
	}
	data, err := encodeRecord(next)
	if err != nil {
		return fmt.Errorf("encode Attempt: %w", err)
	}
	if err := rootedAtomicCreate(root, filepath.Join(runDir, attemptFile(next.Sequence(), next.Version())), data, 0o600); err != nil {
		return fmt.Errorf("persist Attempt version: %w", err)
	}
	return nil
}

// SaveFailureAndBlock publishes one failed Attempt and the blocked Run that
// commits it. The Run version is written last, so an interrupted write cannot
// make an unlinked Attempt authoritative.
func (s *Store) SaveFailureAndBlock(ctx context.Context, previousRun work.RunRecord, previousAttempt, failedAttempt work.AttemptRecord, blockedRun work.RunRecord) error {
	return s.saveAttemptClosureAndBlock(ctx, previousRun, previousAttempt, failedAttempt, blockedRun, work.AttemptFailed)
}

// SaveInterruptionAndBlock publishes a process-interrupted Attempt and the
// blocked Run that commits it. Interruption is operational state, not an
// implementation failure.
func (s *Store) SaveInterruptionAndBlock(ctx context.Context, previousRun work.RunRecord, previousAttempt, interruptedAttempt work.AttemptRecord, blockedRun work.RunRecord) error {
	return s.saveAttemptClosureAndBlock(ctx, previousRun, previousAttempt, interruptedAttempt, blockedRun, work.AttemptInterrupted)
}

func (s *Store) saveAttemptClosureAndBlock(ctx context.Context, previousRun work.RunRecord, previousAttempt, closedAttempt work.AttemptRecord, blockedRun work.RunRecord, expected work.AttemptStatus) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if closedAttempt.Status() != expected || blockedRun.Status() != work.RunBlocked {
		return fmt.Errorf("Attempt closure publication requires a %s Attempt and blocked Run", expected)
	}
	if err := work.ValidateAttemptSuccessor(previousAttempt, closedAttempt); err != nil {
		return err
	}
	if err := work.ValidateRunSuccessor(previousRun, blockedRun); err != nil {
		return err
	}
	if err := work.ValidateCurrentAttempt(previousRun, previousAttempt); err != nil {
		return err
	}
	root, err := s.openRoot(true)
	if err != nil {
		return err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, previousRun.ID(), true)
	if err != nil {
		return err
	}
	if err := requireLatestRun(root, runDir, previousRun); err != nil {
		return fmt.Errorf("compare current Run: %w", err)
	}
	if err := requirePersisted(root, filepath.Join(runDir, attemptFile(previousAttempt.Sequence(), previousAttempt.Version())), previousAttempt); err != nil {
		return fmt.Errorf("compare current Attempt: %w", err)
	}
	if err := createOrRequireRecord(root, filepath.Join(runDir, attemptFile(closedAttempt.Sequence(), closedAttempt.Version())), closedAttempt); err != nil {
		return fmt.Errorf("persist %s Attempt: %w", expected, err)
	}
	if err := requireLatestRun(root, runDir, previousRun); err != nil {
		return fmt.Errorf("recheck current Run: %w", err)
	}
	return createRunVersion(root, runDir, blockedRun)
}

// ListRunIDs returns only direct, published Run directories. Initial-work
// staging directories are deliberately non-authoritative and excluded.
func (s *Store) ListRunIDs(ctx context.Context) ([]string, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	root, err := s.openRoot(false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if _, err := root.Lstat("runs"); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("inspect Runs directory: %w", err)
	}
	if err := requireDirectDirectory(root, "runs"); err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(root.FS(), "runs")
	if err != nil {
		return nil, fmt.Errorf("list Runs: %w", err)
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".initial-") {
			continue
		}
		if !safeComponent(entry.Name()) || !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("Runs directory contains an invalid entry %q", entry.Name())
		}
		ids = append(ids, entry.Name())
	}
	sort.Strings(ids)
	return ids, nil
}

// FindRunByRequest resolves a committed top-level request through authenticated
// Work records. It deliberately keeps no second correlation index.
func (s *Store) FindRunByRequest(ctx context.Context, governor *work.Governor, conversationID, requestID string) (work.RunRecord, bool, error) {
	if strings.TrimSpace(conversationID) == "" || strings.TrimSpace(requestID) == "" {
		return work.RunRecord{}, false, nil
	}
	ids, err := s.ListRunIDs(ctx)
	if err != nil {
		return work.RunRecord{}, false, err
	}
	var match work.RunRecord
	found := false
	for _, id := range ids {
		run, err := s.LoadRun(governor, id)
		if err != nil {
			return work.RunRecord{}, false, err
		}
		if run.ConversationID() != conversationID || run.RequestID() != requestID {
			continue
		}
		if found {
			return work.RunRecord{}, false, fmt.Errorf("request %q is linked to more than one Run", requestID)
		}
		match, found = run, true
	}
	return match, found, nil
}

// FindRunActionByRequest resolves an already committed continuation through
// authenticated Run history. It returns the current Run plus the original
// request hash and Turn ID, so replay reports current facts without executing
// another Attempt.
func (s *Store) FindRunActionByRequest(ctx context.Context, governor *work.Governor, conversationID, requestID string) (work.RunRecord, string, string, bool, error) {
	if strings.TrimSpace(conversationID) == "" || strings.TrimSpace(requestID) == "" {
		return work.RunRecord{}, "", "", false, nil
	}
	ids, err := s.ListRunIDs(ctx)
	if err != nil {
		return work.RunRecord{}, "", "", false, err
	}
	var matched work.RunRecord
	var requestHash, turnID string
	matchedRunID := ""
	found := false
	for _, id := range ids {
		root, openErr := s.openRoot(false)
		if openErr != nil {
			return work.RunRecord{}, "", "", false, openErr
		}
		runDir, prepareErr := prepareRunDirectory(root, id, false)
		if prepareErr != nil {
			_ = root.Close()
			return work.RunRecord{}, "", "", false, prepareErr
		}
		runs, loadErr := loadRunChain(root, governor, runDir, id)
		_ = root.Close()
		if loadErr != nil {
			return work.RunRecord{}, "", "", false, loadErr
		}
		if len(runs) == 0 || runs[len(runs)-1].ConversationID() != conversationID {
			continue
		}
		matchedThisRun := false
		for _, version := range runs {
			if version.ActionRequestID() != requestID {
				continue
			}
			if matchedThisRun && (requestHash != version.ActionRequestHash() || turnID != version.ActionTurnID()) {
				return work.RunRecord{}, "", "", false, fmt.Errorf("action request %q has conflicting authenticated correlations", requestID)
			}
			if found && matchedRunID != id {
				return work.RunRecord{}, "", "", false, fmt.Errorf("action request %q is linked to more than one Run", requestID)
			}
			matchedThisRun, found = true, true
			matchedRunID = id
			requestHash, turnID = version.ActionRequestHash(), version.ActionTurnID()
		}
		if matchedThisRun {
			matched = runs[len(runs)-1]
		}
	}
	return matched, requestHash, turnID, found, nil
}

// SaveResumption publishes a fresh running Attempt and then commits the
// blocked-to-running Run successor that links it.
func (s *Store) SaveResumption(ctx context.Context, blockedRun, resumedRun work.RunRecord, nextAttempt work.AttemptRecord) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if blockedRun.Status() != work.RunBlocked || resumedRun.Status() != work.RunRunning || nextAttempt.Status() != work.AttemptRunning {
		return fmt.Errorf("resumption requires blocked-to-running Run and a running Attempt")
	}
	if err := work.ValidateRunSuccessor(blockedRun, resumedRun); err != nil {
		return err
	}
	if err := work.ValidateCurrentAttempt(resumedRun, nextAttempt); err != nil {
		return err
	}
	root, err := s.openRoot(true)
	if err != nil {
		return err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, blockedRun.ID(), true)
	if err != nil {
		return err
	}
	if err := requireLatestRun(root, runDir, blockedRun); err != nil {
		return fmt.Errorf("compare blocked Run: %w", err)
	}
	if err := createOrRequireRecord(root, filepath.Join(runDir, attemptFile(nextAttempt.Sequence(), nextAttempt.Version())), nextAttempt); err != nil {
		return fmt.Errorf("persist resumed Attempt: %w", err)
	}
	if err := requireLatestRun(root, runDir, blockedRun); err != nil {
		return fmt.Errorf("recheck blocked Run: %w", err)
	}
	return createRunVersion(root, runDir, resumedRun)
}

// PendingResumptionTime returns the start time of a fully authenticated next
// Attempt that reached disk before the blocked-to-running Run commit. The
// record is not authoritative by itself; callers may only use its timestamp
// to recreate the exact successor and finish the interrupted publication.
func (s *Store) PendingResumptionTime(governor *work.Governor, blockedRun work.RunRecord) (time.Time, bool, error) {
	attempt, found, err := s.PendingResumptionAttempt(governor, blockedRun)
	if err != nil || !found {
		return time.Time{}, found, err
	}
	return attempt.StartedAt(), true, nil
}

// PendingResumptionAttempt returns the authenticated next Attempt written
// before its blocked-to-running Run commit. Its request correlation prevents
// another continuation from adopting that crash window.
func (s *Store) PendingResumptionAttempt(governor *work.Governor, blockedRun work.RunRecord) (work.AttemptRecord, bool, error) {
	if blockedRun.Status() != work.RunBlocked {
		return work.AttemptRecord{}, false, fmt.Errorf("pending resumption requires a blocked Run")
	}
	root, err := s.openRoot(false)
	if err != nil {
		return work.AttemptRecord{}, false, err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, blockedRun.ID(), false)
	if err != nil {
		return work.AttemptRecord{}, false, err
	}
	if err := requireLatestRun(root, runDir, blockedRun); err != nil {
		return work.AttemptRecord{}, false, err
	}
	sequence := len(blockedRun.AttemptIDs()) + 1
	attempts, err := loadAttemptChain(root, governor, runDir, blockedRun.ID(), sequence)
	if errors.Is(err, fs.ErrNotExist) {
		return work.AttemptRecord{}, false, nil
	}
	if err != nil {
		return work.AttemptRecord{}, false, fmt.Errorf("load pending resumption: %w", err)
	}
	if len(attempts) != 1 || attempts[0].Status() != work.AttemptRunning || attempts[0].Sequence() != sequence {
		return work.AttemptRecord{}, false, fmt.Errorf("pending resumption Attempt is invalid")
	}
	return attempts[0], true, nil
}

// PendingAttemptClosure returns a valid failed/interrupted Attempt successor
// whose accompanying blocked Run commit did not reach disk. It is exposed only
// so recovery can finish that exact transition; ordinary LoadAttempt ignores
// the uncommitted successor.
func (s *Store) PendingAttemptClosure(governor *work.Governor, runningRun work.RunRecord) (work.AttemptRecord, bool, error) {
	if runningRun.Status() != work.RunRunning {
		return work.AttemptRecord{}, false, fmt.Errorf("pending Attempt closure requires a running Run")
	}
	root, err := s.openRoot(false)
	if err != nil {
		return work.AttemptRecord{}, false, err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, runningRun.ID(), false)
	if err != nil {
		return work.AttemptRecord{}, false, err
	}
	if err := requireLatestRun(root, runDir, runningRun); err != nil {
		return work.AttemptRecord{}, false, err
	}
	sequence := len(runningRun.AttemptIDs())
	attempts, err := loadAttemptChain(root, governor, runDir, runningRun.ID(), sequence)
	if err != nil {
		return work.AttemptRecord{}, false, err
	}
	if len(attempts) < 2 {
		return work.AttemptRecord{}, false, nil
	}
	latest := attempts[len(attempts)-1]
	if latest.Status() != work.AttemptFailed && latest.Status() != work.AttemptInterrupted {
		return work.AttemptRecord{}, false, nil
	}
	return latest, true, nil
}

func (s *Store) LoadAttempt(governor *work.Governor, runID string, sequence int) (work.AttemptRecord, error) {
	if sequence <= 0 {
		return work.AttemptRecord{}, fmt.Errorf("positive attempt sequence is required")
	}
	root, err := s.openRoot(false)
	if err != nil {
		return work.AttemptRecord{}, err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, runID, false)
	if err != nil {
		return work.AttemptRecord{}, err
	}
	runs, err := loadRunChain(root, governor, runDir, runID)
	if err != nil {
		return work.AttemptRecord{}, err
	}
	latestRun := runs[len(runs)-1]
	attemptIDs := latestRun.AttemptIDs()
	if sequence > len(attemptIDs) || attemptIDs[sequence-1] != fmt.Sprintf("attempt-%04d", sequence) {
		return work.AttemptRecord{}, fmt.Errorf("Attempt sequence is not linked by the authoritative Run")
	}
	attempts, err := loadAttemptChain(root, governor, runDir, runID, sequence)
	if err != nil {
		return work.AttemptRecord{}, err
	}
	// A failed or interrupted Attempt is committed only by the blocked Run
	// version written after it. If that final write was interrupted, the latest
	// authoritative Run is still running and must continue to observe the prior
	// running Attempt version. A succeeded Attempt remains authoritative while
	// independent verification is in progress.
	if latestRun.Status() == work.RunRunning && sequence == len(attemptIDs) {
		for len(attempts) > 1 {
			status := attempts[len(attempts)-1].Status()
			if status != work.AttemptFailed && status != work.AttemptInterrupted {
				break
			}
			attempts = attempts[:len(attempts)-1]
		}
	}
	initialAttempts := attempts
	if sequence != 1 {
		initialAttempts, err = loadAttemptChain(root, governor, runDir, runID, 1)
		if err != nil {
			return work.AttemptRecord{}, err
		}
	}
	contractRevision, err := contractRevisionFromID(runs[0].ContractRevisionID())
	if err != nil {
		return work.AttemptRecord{}, err
	}
	contract, err := loadTaskContract(root, governor, runDir, runID, contractRevision)
	if err != nil {
		return work.AttemptRecord{}, err
	}
	if err := work.ValidateInitialWork(contract, runs[0], initialAttempts[0]); err != nil {
		return work.AttemptRecord{}, fmt.Errorf("validate persisted work lineage: %w", err)
	}
	return attempts[len(attempts)-1], nil
}

func (s *Store) SaveRun(ctx context.Context, previous, next work.RunRecord) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	if err := work.ValidateRunSuccessor(previous, next); err != nil {
		return err
	}
	if len(next.AttemptIDs()) != len(previous.AttemptIDs()) {
		return fmt.Errorf("this slice does not add Attempts after Run creation")
	}
	root, err := s.openRoot(true)
	if err != nil {
		return err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, next.ID(), true)
	if err != nil {
		return err
	}
	if err := requirePersisted(root, filepath.Join(runDir, runFile(previous.Version())), previous); err != nil {
		return fmt.Errorf("compare previous Run: %w", err)
	}
	return createRunVersion(root, runDir, next)
}

func (s *Store) LoadRun(governor *work.Governor, runID string) (work.RunRecord, error) {
	root, err := s.openRoot(false)
	if err != nil {
		return work.RunRecord{}, err
	}
	defer root.Close()
	runDir, err := prepareRunDirectory(root, runID, false)
	if err != nil {
		return work.RunRecord{}, err
	}
	runs, err := loadRunChain(root, governor, runDir, runID)
	if err != nil {
		return work.RunRecord{}, err
	}
	attempts, err := loadAttemptChain(root, governor, runDir, runID, 1)
	if err != nil {
		return work.RunRecord{}, err
	}
	contractRevision, err := contractRevisionFromID(runs[0].ContractRevisionID())
	if err != nil {
		return work.RunRecord{}, err
	}
	contract, err := loadTaskContract(root, governor, runDir, runID, contractRevision)
	if err != nil {
		return work.RunRecord{}, err
	}
	if err := work.ValidateInitialWork(contract, runs[0], attempts[0]); err != nil {
		return work.RunRecord{}, fmt.Errorf("validate persisted work lineage: %w", err)
	}
	return runs[len(runs)-1], nil
}

func loadTaskContract(root *os.Root, governor *work.Governor, runDir, runID string, revision int) (work.TaskContractRevision, error) {
	data, err := root.ReadFile(filepath.Join(runDir, fmt.Sprintf("task-contract-%04d.json", revision)))
	if err != nil {
		return work.TaskContractRevision{}, fmt.Errorf("read task contract: %w", err)
	}
	record, err := governor.RestoreTaskContractRevision(data)
	if err != nil {
		return work.TaskContractRevision{}, fmt.Errorf("restore task contract: %w", err)
	}
	if record.RunID() != runID || record.Revision() != revision {
		return work.TaskContractRevision{}, fmt.Errorf("task contract path does not match record identity")
	}
	return record, nil
}

func loadRunChain(root *os.Root, governor *work.Governor, runDir, runID string) ([]work.RunRecord, error) {
	files, err := versionedFiles(root, runDir, "run-v")
	if err != nil {
		return nil, fmt.Errorf("find Run versions: %w", err)
	}
	records := make([]work.RunRecord, 0, len(files))
	for _, file := range files {
		data, readErr := root.ReadFile(filepath.Join(runDir, file.name))
		if readErr != nil {
			return nil, fmt.Errorf("read Run version %d: %w", file.version, readErr)
		}
		record, restoreErr := governor.RestoreRun(data)
		if restoreErr != nil {
			return nil, fmt.Errorf("restore Run version %d: %w", file.version, restoreErr)
		}
		if record.ID() != runID || record.Version() != file.version {
			return nil, fmt.Errorf("Run path does not match record identity")
		}
		if len(records) > 0 {
			if successorErr := work.ValidateRunSuccessor(records[len(records)-1], record); successorErr != nil {
				return nil, fmt.Errorf("validate Run version chain: %w", successorErr)
			}
		}
		records = append(records, record)
	}
	return records, nil
}

func loadAttemptChain(root *os.Root, governor *work.Governor, runDir, runID string, sequence int) ([]work.AttemptRecord, error) {
	prefix := fmt.Sprintf("attempt-%04d-v", sequence)
	files, err := versionedFiles(root, runDir, prefix)
	if err != nil {
		return nil, fmt.Errorf("find Attempt versions: %w", err)
	}
	records := make([]work.AttemptRecord, 0, len(files))
	for _, file := range files {
		data, readErr := root.ReadFile(filepath.Join(runDir, file.name))
		if readErr != nil {
			return nil, fmt.Errorf("read Attempt version %d: %w", file.version, readErr)
		}
		record, restoreErr := governor.RestoreAttempt(data)
		if restoreErr != nil {
			return nil, fmt.Errorf("restore Attempt version %d: %w", file.version, restoreErr)
		}
		if record.RunID() != runID || record.Sequence() != sequence || record.Version() != file.version {
			return nil, fmt.Errorf("Attempt path does not match record identity")
		}
		if len(records) > 0 {
			if successorErr := work.ValidateAttemptSuccessor(records[len(records)-1], record); successorErr != nil {
				return nil, fmt.Errorf("validate Attempt version chain: %w", successorErr)
			}
		}
		records = append(records, record)
	}
	return records, nil
}

func (s *Store) openRoot(create bool) (*os.Root, error) {
	if s == nil || strings.TrimSpace(s.rootPath) == "" {
		return nil, fmt.Errorf("state root is required")
	}
	abs, err := filepath.Abs(s.rootPath)
	if err != nil {
		return nil, fmt.Errorf("resolve state root: %w", err)
	}
	if create {
		if err := os.MkdirAll(abs, 0o700); err != nil {
			return nil, fmt.Errorf("create state root: %w", err)
		}
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, fmt.Errorf("inspect state root: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("state root must be a direct directory")
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, fmt.Errorf("open protected state root: %w", err)
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return nil, fmt.Errorf("state root changed while it was being opened")
	}
	return root, nil
}

func prepareRunDirectory(root *os.Root, runID string, create bool) (string, error) {
	if !safeComponent(runID) {
		return "", fmt.Errorf("invalid Run id")
	}
	runDir := filepath.Join("runs", runID)
	if create {
		if err := root.MkdirAll(runDir, 0o700); err != nil {
			return "", fmt.Errorf("create Run state directory: %w", err)
		}
	}
	for _, name := range []string{"runs", runDir} {
		info, err := root.Lstat(name)
		if err != nil {
			return "", fmt.Errorf("inspect Run state directory: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("Run state path contains a link or non-directory")
		}
	}
	return runDir, nil
}

func requireDirectDirectory(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if err != nil {
		return fmt.Errorf("inspect directory %q: %w", name, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("directory %q is a link or non-directory", name)
	}
	return nil
}

func createStagingDirectory(root *os.Root, prefix string) (string, error) {
	for attempt := 0; attempt < 10; attempt++ {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return "", err
		}
		name := prefix + hex.EncodeToString(token[:])
		if err := root.Mkdir(name, 0o700); os.IsExist(err) {
			continue
		} else if err != nil {
			return "", fmt.Errorf("create staging directory: %w", err)
		}
		return name, nil
	}
	return "", fmt.Errorf("cannot allocate staging directory")
}

func createRunVersion(root *os.Root, runDir string, run work.RunRecord) error {
	data, err := encodeRecord(run)
	if err != nil {
		return fmt.Errorf("encode Run: %w", err)
	}
	if err := rootedAtomicCreate(root, filepath.Join(runDir, runFile(run.Version())), data, 0o600); err != nil {
		return fmt.Errorf("persist Run version: %w", err)
	}
	return nil
}

func requirePersisted(root *os.Root, name string, record any) error {
	want, err := encodeRecord(record)
	if err != nil {
		return err
	}
	got, err := root.ReadFile(name)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("persisted predecessor no longer matches")
	}
	return nil
}

func createOrRequireRecord(root *os.Root, name string, record any) error {
	data, err := encodeRecord(record)
	if err != nil {
		return err
	}
	if _, err := root.Lstat(name); err == nil {
		return requirePersisted(root, name, record)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := rootedAtomicCreate(root, name, data, 0o600); err == nil {
		return nil
	} else {
		if persistedErr := requirePersisted(root, name, record); persistedErr == nil {
			return nil
		}
		return err
	}
}

func requireLatestRun(root *os.Root, runDir string, run work.RunRecord) error {
	latest, err := latestVersionFile(root, runDir, "run-v")
	if err != nil {
		return err
	}
	if latest != runFile(run.Version()) {
		return fmt.Errorf("Run snapshot is not the latest persisted version")
	}
	return requirePersisted(root, filepath.Join(runDir, latest), run)
}

func rootedAtomicCreate(root *os.Root, name string, data []byte, perm os.FileMode) error {
	directory := filepath.Dir(name)
	for attempt := 0; attempt < 10; attempt++ {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return err
		}
		temp := filepath.Join(directory, ".atomic-"+hex.EncodeToString(token[:])+".tmp")
		file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		writeErr := writeAndSync(file, data, perm)
		if writeErr != nil {
			_ = root.Remove(temp)
			return writeErr
		}
		linkErr := root.Link(temp, name)
		removeErr := root.Remove(temp)
		if linkErr != nil {
			return errors.Join(linkErr, removeErr)
		}
		// Once the immutable target exists, a leftover temporary hard link is
		// non-authoritative housekeeping and must not turn a committed record
		// into a reported transaction failure.
		return nil
	}
	return fmt.Errorf("cannot allocate an atomic state file")
}

func writeAndSync(file *os.File, data []byte, perm os.FileMode) error {
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Chmod(perm); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func latestVersionFile(root *os.Root, directory, prefix string) (string, error) {
	files, err := versionedFiles(root, directory, prefix)
	if err != nil {
		return "", err
	}
	return files[len(files)-1].name, nil
}

type versionedFile struct {
	name    string
	version uint64
}

// versionedFiles derives work from actual directory entries, not from an
// unauthenticated maximum version number. A sparse or malformed chain fails
// before record allocation or iteration.
func versionedFiles(root *os.Root, directory, prefix string) ([]versionedFile, error) {
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(directory))
	if err != nil {
		return nil, err
	}
	files := make([]versionedFile, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		version, err := versionFromFile(name, prefix)
		if err != nil {
			return nil, fmt.Errorf("malformed versioned record %q: %w", name, err)
		}
		files = append(files, versionedFile{name: name, version: version})
	}
	if len(files) == 0 {
		return nil, fs.ErrNotExist
	}
	sort.Slice(files, func(i, j int) bool { return files[i].version < files[j].version })
	for index, file := range files {
		if file.version != uint64(index+1) {
			return nil, fmt.Errorf("versioned record chain is not contiguous at %q", file.name)
		}
	}
	return files, nil
}

func versionFromFile(name, prefix string) (uint64, error) {
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
		return 0, fmt.Errorf("record filename does not match version prefix")
	}
	number := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".json")
	version, err := strconv.ParseUint(number, 10, 64)
	if err != nil || version == 0 || name != fmt.Sprintf("%s%020d.json", prefix, version) {
		return 0, fmt.Errorf("record filename is not canonical")
	}
	return version, nil
}

func contractRevisionFromID(id string) (int, error) {
	const prefix = "task-contract-"
	if !strings.HasPrefix(id, prefix) {
		return 0, fmt.Errorf("invalid Task Contract revision id")
	}
	revision, err := strconv.Atoi(strings.TrimPrefix(id, prefix))
	if err != nil || revision <= 0 || id != fmt.Sprintf("%s%04d", prefix, revision) {
		return 0, fmt.Errorf("invalid Task Contract revision id")
	}
	return revision, nil
}

func encodeRecord(record any) ([]byte, error) {
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func runFile(version uint64) string {
	return fmt.Sprintf("run-v%020d.json", version)
}

func attemptFile(sequence int, version uint64) string {
	return fmt.Sprintf("attempt-%04d-v%020d.json", sequence, version)
}

func contextError(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func safeComponent(value string) bool {
	if value == "" || value == "." || value == ".." || filepath.Base(value) != value || strings.HasSuffix(value, ".") {
		return false
	}
	return value == strings.ToLower(value)
}
