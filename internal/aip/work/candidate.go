package work

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/recordauth"
)

type Candidate struct {
	owner              *recordauth.Owner
	id                 string
	runID              string
	runLineageID       string
	attemptID          string
	contractRevisionID string
	contractIdentity   string
	authorityGrantID   string
	requestedRoot      string
	candidateRoot      string
	sourcePath         string
	baselinePath       string
	workspacePath      string
	sourceHash         string
	workspaceInfo      fs.FileInfo
}

func (c Candidate) ID() string            { return c.id }
func (c Candidate) RunID() string         { return c.runID }
func (c Candidate) AttemptID() string     { return c.attemptID }
func (c Candidate) SourcePath() string    { return c.sourcePath }
func (c Candidate) BaselinePath() string  { return c.baselinePath }
func (c Candidate) WorkspacePath() string { return c.workspacePath }
func (c Candidate) SourceHash() string    { return c.sourceHash }

// ValidateSealedCandidate confirms that the current candidate bytes still
// match the snapshot that ended this Attempt.
func ValidateSealedCandidate(run RunRecord, attempt AttemptRecord, candidate Candidate) error {
	return validateSealedCandidate(run, attempt, candidate, nil, nil)
}

func validateSealedCandidate(run RunRecord, attempt AttemptRecord, candidate Candidate, baseline, current map[string]fileIdentity) error {
	if attempt.Status() != AttemptSucceeded || attempt.CandidateID() != candidate.ID() {
		return fmt.Errorf("Attempt does not identify this succeeded candidate")
	}
	hash, ok := candidate.snapshotIdentity(run, attempt, baseline, current)
	if !ok || hash != attempt.CandidateHash() {
		return fmt.Errorf("candidate no longer matches the sealed Attempt snapshot")
	}
	return nil
}

// MaterializeSealedCandidate copies an authenticated sealed candidate into a
// new destination directory. The copy is mechanical: it does not select a
// command, grant Authority, or change Run state. Callers use it for disposable
// inspection surfaces without making the sealed Candidate writable again.
func MaterializeSealedCandidate(run RunRecord, attempt AttemptRecord, candidate Candidate, destination string) (string, error) {
	if err := ValidateSealedCandidate(run, attempt, candidate); err != nil {
		return "", err
	}
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return "", fmt.Errorf("materialization destination is required")
	}
	abs, err := filepath.Abs(destination)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	parentPath := filepath.Dir(abs)
	if isWithin(parentPath, candidate.candidateRoot) || isWithin(candidate.candidateRoot, parentPath) ||
		isWithin(parentPath, candidate.sourcePath) || isWithin(candidate.sourcePath, parentPath) {
		return "", fmt.Errorf("materialization destination must not overlap candidate or source roots")
	}
	_, sourceRoot, err := openDirectRoot(candidate.workspacePath, false)
	if err != nil {
		return "", fmt.Errorf("open sealed candidate: %w", err)
	}
	defer sourceRoot.Close()
	resolvedParent, parentRoot, err := openDirectRoot(parentPath, false)
	if err != nil {
		return "", fmt.Errorf("open materialization parent: %w", err)
	}
	defer parentRoot.Close()
	name := filepath.Base(abs)
	if name == "." || name == string(filepath.Separator) || !filepath.IsLocal(name) {
		return "", fmt.Errorf("materialization destination name is invalid")
	}
	if _, err := parentRoot.Lstat(name); err == nil {
		return "", fmt.Errorf("materialization destination already exists")
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect materialization destination: %w", err)
	}
	stagingName, hash, err := stageTree(sourceRoot.FS(), parentRoot)
	if err != nil {
		return "", err
	}
	cleanup := func(primary error) (string, error) {
		return "", errors.Join(primary, parentRoot.RemoveAll(stagingName))
	}
	if hash != attempt.CandidateHash() {
		return cleanup(fmt.Errorf("materialized bytes do not match sealed candidate"))
	}
	if err := ValidateSealedCandidate(run, attempt, candidate); err != nil {
		return cleanup(fmt.Errorf("sealed candidate changed during materialization: %w", err))
	}
	if err := parentRoot.Rename(stagingName, name); err != nil {
		return cleanup(fmt.Errorf("publish materialized candidate: %w", err))
	}
	published := filepath.Join(resolvedParent, name)
	info, err := parentRoot.Stat(name)
	absoluteInfo, absoluteErr := os.Stat(published)
	if err != nil || absoluteErr != nil || !info.IsDir() || !os.SameFile(info, absoluteInfo) {
		_ = parentRoot.RemoveAll(name)
		return "", fmt.Errorf("materialized candidate is not visible at its authenticated path")
	}
	return published, nil
}

type CandidateFactory struct{}

func NewCandidateFactory() CandidateFactory {
	return CandidateFactory{}
}

// Create captures source as an isolated, stable filesystem snapshot. Every
// traversal and publication is bound to os.Root handles; no shell, language
// runtime, archive tool, or model-selected command participates.
func (f CandidateFactory) Create(run RunRecord, attempt AttemptRecord, source string) (Candidate, error) {
	if err := ValidateCurrentAttempt(run, attempt); err != nil {
		return Candidate{}, fmt.Errorf("valid current Run and Attempt are required: %w", err)
	}
	sourcePath, sourceRoot, err := openDirectRoot(source, false)
	if err != nil {
		return Candidate{}, fmt.Errorf("open candidate source: %w", err)
	}
	defer sourceRoot.Close()
	statePath, stateRoot, err := openDirectRoot(run.candidateWorkspaceRoot, true)
	if err != nil {
		return Candidate{}, fmt.Errorf("open candidate state root: %w", err)
	}
	defer stateRoot.Close()
	if isWithin(statePath, sourcePath) || isWithin(sourcePath, statePath) {
		return Candidate{}, fmt.Errorf("candidate source and state root must not overlap")
	}
	if run.sourceWorkspace != "" && filepath.Clean(run.sourceWorkspace) != sourcePath {
		return Candidate{}, fmt.Errorf("candidate source does not match the Run source workspace")
	}
	baselinePath, baselineHash, baselineRoot, err := ensureBaseline(run, sourcePath, sourceRoot, statePath, stateRoot)
	if err != nil {
		return Candidate{}, err
	}
	defer baselineRoot.Close()
	return f.createSnapshot(run, attempt, baselineRoot, statePath, stateRoot, sourcePath, baselinePath, baselineHash)
}

// Continue reopens an interrupted Attempt in place. A genuinely new Attempt
// snapshots the previous workspace without changing the earlier version.
func (f CandidateFactory) Continue(run RunRecord, previous, next AttemptRecord) (Candidate, error) {
	if err := validateContinuation(run, previous, next); err != nil {
		return Candidate{}, err
	}
	statePath, stateRoot, err := openDirectRoot(run.candidateWorkspaceRoot, false)
	if err != nil {
		return Candidate{}, fmt.Errorf("open candidate state root: %w", err)
	}
	defer stateRoot.Close()
	sourceName := filepath.Join("candidates", run.id, previous.id, "workspace")
	if err := requireDirectDirectories(stateRoot, "candidates", filepath.Join("candidates", run.id), filepath.Dir(sourceName), sourceName); err != nil {
		return Candidate{}, fmt.Errorf("open previous Attempt candidate: %w", err)
	}
	sourceRoot, err := stateRoot.OpenRoot(sourceName)
	if err != nil {
		return Candidate{}, fmt.Errorf("open previous Attempt candidate: %w", err)
	}
	defer sourceRoot.Close()
	sourcePath := filepath.Join(statePath, sourceName)
	baselinePath, baselineHash, recordedSource, baselineRoot, err := openBaseline(run, statePath, stateRoot)
	if err != nil && run.sourceWorkspace == "" {
		baselinePath, baselineHash, baselineRoot, err = ensureBaseline(run, sourcePath, sourceRoot, statePath, stateRoot)
		recordedSource = sourcePath
	}
	if err != nil {
		return Candidate{}, err
	}
	defer baselineRoot.Close()
	originalSource := recordedSource
	if originalSource == "" {
		originalSource = sourcePath
	}
	if previous.ID() == next.ID() {
		info, err := sourceRoot.Stat(".")
		if err != nil {
			return Candidate{}, err
		}
		return candidateFromSnapshot(run, next, originalSource, statePath, baselinePath, sourcePath, baselineHash, info), nil
	}
	candidate, exists, err := existingContinuation(run, next, sourcePath, sourceRoot, statePath, stateRoot, originalSource, baselinePath, baselineHash)
	if err == nil && !exists {
		candidate, err = f.createSnapshot(run, next, sourceRoot, statePath, stateRoot, originalSource, baselinePath, baselineHash)
	}
	if err == nil && previous.status == AttemptSucceeded {
		hash, valid := candidate.snapshotIdentity(run, next, nil, nil)
		if !valid || hash != previous.candidateHash {
			return Candidate{}, fmt.Errorf("repair source no longer matches the sealed Attempt")
		}
	}
	return candidate, err
}

// RestoreSealed reconstructs a Candidate capability from the deterministic
// AIP candidate path and verifies it against the digest already sealed into a
// succeeded Attempt.
func (f CandidateFactory) RestoreSealed(run RunRecord, attempt AttemptRecord) (Candidate, error) {
	if attempt.status != AttemptSucceeded || attempt.owner != run.owner || attempt.runID != run.id ||
		attempt.runLineageID != run.lineageID || len(run.attemptIDs) == 0 || run.attemptIDs[len(run.attemptIDs)-1] != attempt.id {
		return Candidate{}, fmt.Errorf("sealed Candidate requires the current succeeded Attempt")
	}
	statePath, stateRoot, err := openDirectRoot(run.candidateWorkspaceRoot, false)
	if err != nil {
		return Candidate{}, fmt.Errorf("open candidate state root: %w", err)
	}
	defer stateRoot.Close()
	workspaceName := filepath.Join("candidates", run.id, attempt.id, "workspace")
	if err := requireDirectDirectories(stateRoot, "candidates", filepath.Join("candidates", run.id), filepath.Dir(workspaceName), workspaceName); err != nil {
		return Candidate{}, fmt.Errorf("open sealed Candidate: %w", err)
	}
	info, err := stateRoot.Lstat(workspaceName)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return Candidate{}, fmt.Errorf("sealed Candidate is not a direct directory")
	}
	workspaceRoot, err := stateRoot.OpenRoot(workspaceName)
	if err != nil {
		return Candidate{}, fmt.Errorf("open sealed Candidate: %w", err)
	}
	defer workspaceRoot.Close()
	opened, err := workspaceRoot.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return Candidate{}, fmt.Errorf("sealed Candidate changed while opening")
	}
	workspacePath := filepath.Join(statePath, workspaceName)
	baselinePath, baselineHash, recordedSource, baselineRoot, err := openBaseline(run, statePath, stateRoot)
	if err != nil && run.sourceWorkspace == "" {
		// Legacy migration writes a baseline; validate before that side effect.
		hash, hashErr := stableTreeHashFS(workspaceRoot.FS())
		if hashErr != nil || hash != attempt.candidateHash {
			return Candidate{}, fmt.Errorf("sealed Candidate content does not match its Attempt")
		}
		baselinePath, baselineHash, baselineRoot, err = ensureBaseline(run, workspacePath, workspaceRoot, statePath, stateRoot)
		recordedSource = workspacePath
	}
	if err != nil {
		return Candidate{}, err
	}
	_ = baselineRoot.Close()
	originalSource := recordedSource
	if originalSource == "" {
		originalSource = workspacePath
	}
	candidate := candidateFromSnapshot(run, attempt, originalSource, statePath, baselinePath, workspacePath, baselineHash, info)
	if err := ValidateSealedCandidate(run, attempt, candidate); err != nil {
		return Candidate{}, err
	}
	return candidate, nil
}

func existingContinuation(run RunRecord, attempt AttemptRecord, sourcePath string, sourceRoot *os.Root, statePath string, stateRoot *os.Root, originalSource, baselinePath, baselineHash string) (Candidate, bool, error) {
	parentName := filepath.Join("candidates", attempt.runID, attempt.id)
	workspaceName := filepath.Join(parentName, "workspace")
	info, err := stateRoot.Lstat(workspaceName)
	if os.IsNotExist(err) {
		return Candidate{}, false, nil
	}
	if err != nil {
		return Candidate{}, true, fmt.Errorf("inspect existing continuation: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return Candidate{}, true, fmt.Errorf("existing continuation is a link or non-directory")
	}
	if err := requireDirectDirectories(stateRoot, "candidates", filepath.Join("candidates", attempt.runID), parentName, workspaceName); err != nil {
		return Candidate{}, true, err
	}
	workspaceRoot, err := stateRoot.OpenRoot(workspaceName)
	if err != nil {
		return Candidate{}, true, fmt.Errorf("open existing continuation: %w", err)
	}
	defer workspaceRoot.Close()
	sourceHashBefore, err := stableTreeHashFS(sourceRoot.FS())
	if err != nil {
		return Candidate{}, true, fmt.Errorf("inspect continuation source: %w", err)
	}
	existingHash, err := stableTreeHashFS(workspaceRoot.FS())
	if err != nil {
		return Candidate{}, true, fmt.Errorf("inspect existing continuation: %w", err)
	}
	sourceHashAfter, err := stableTreeHashFS(sourceRoot.FS())
	if err != nil || sourceHashBefore != sourceHashAfter || existingHash != sourceHashBefore {
		return Candidate{}, true, fmt.Errorf("existing continuation does not match the previous Attempt snapshot")
	}
	opened, err := workspaceRoot.Stat(".")
	absolute, absoluteErr := os.Stat(filepath.Join(statePath, workspaceName))
	if err != nil || absoluteErr != nil || !os.SameFile(info, opened) || !os.SameFile(info, absolute) {
		return Candidate{}, true, fmt.Errorf("existing continuation is not visible at its authorized path")
	}
	return candidateFromSnapshot(run, attempt, originalSource, statePath, baselinePath, filepath.Join(statePath, workspaceName), baselineHash, info), true, nil
}

func validateContinuation(run RunRecord, previous, next AttemptRecord) error {
	ids := run.AttemptIDs()
	if previous.id == next.id && previous.status == AttemptInterrupted {
		if err := ValidateCurrentAttempt(run, next); err != nil {
			return err
		}
		return ValidateAttemptSuccessor(previous, next)
	}
	previousCanContinue := previous.status == AttemptFailed || previous.status == AttemptInterrupted || previous.status == AttemptSucceeded
	if err := ValidateCurrentAttempt(run, next); err != nil || previous.owner != run.owner ||
		!previousCanContinue || previous.runID != run.id ||
		previous.runLineageID != run.lineageID || previous.sequence+1 != next.sequence ||
		len(ids) < 2 || ids[len(ids)-2] != previous.id || ids[len(ids)-1] != next.id ||
		previous.authorityGrantID != next.authorityGrantID {
		return fmt.Errorf("continuation requires the previous finished Attempt and current next Attempt from one Run")
	}
	return nil
}

func (f CandidateFactory) createSnapshot(run RunRecord, attempt AttemptRecord, sourceRoot *os.Root, statePath string, stateRoot *os.Root, originalSource, baselinePath, baselineHash string) (Candidate, error) {
	parentName := filepath.Join("candidates", attempt.runID, attempt.id)
	if err := stateRoot.MkdirAll(parentName, 0o700); err != nil {
		return Candidate{}, fmt.Errorf("create candidate parent: %w", err)
	}
	if err := requireDirectDirectories(stateRoot, "candidates", filepath.Join("candidates", attempt.runID), parentName); err != nil {
		return Candidate{}, err
	}
	parentRoot, err := stateRoot.OpenRoot(parentName)
	if err != nil {
		return Candidate{}, fmt.Errorf("open candidate parent: %w", err)
	}
	defer parentRoot.Close()
	if _, err := parentRoot.Lstat("workspace"); err == nil {
		return Candidate{}, fmt.Errorf("candidate destination already exists")
	} else if !os.IsNotExist(err) {
		return Candidate{}, fmt.Errorf("inspect candidate destination: %w", err)
	}

	stagingName, _, err := stageStableSnapshot(sourceRoot.FS(), parentRoot)
	if err != nil {
		return Candidate{}, fmt.Errorf("stage candidate workspace: %w", err)
	}
	cleanup := func(primary error) error {
		cleanupErr := parentRoot.RemoveAll(stagingName)
		if cleanupErr != nil {
			cleanupErr = fmt.Errorf("clean candidate staging directory: %w", cleanupErr)
		}
		return errors.Join(primary, cleanupErr)
	}
	if err := parentRoot.Rename(stagingName, "workspace"); err != nil {
		return Candidate{}, cleanup(fmt.Errorf("publish candidate workspace: %w", err))
	}
	published, err := parentRoot.Stat("workspace")
	visible, visibleErr := stateRoot.Stat(filepath.Join(parentName, "workspace"))
	absoluteVisible, absoluteErr := os.Stat(filepath.Join(statePath, parentName, "workspace"))
	if err != nil || visibleErr != nil || absoluteErr != nil ||
		!os.SameFile(published, visible) || !os.SameFile(published, absoluteVisible) {
		_ = parentRoot.RemoveAll("workspace")
		return Candidate{}, fmt.Errorf("published candidate is not visible at its authorized path")
	}
	return candidateFromSnapshot(run, attempt, originalSource, statePath, baselinePath, filepath.Join(statePath, parentName, "workspace"), baselineHash, published), nil
}

type baselineWire struct {
	GovernorID string `json:"governor_id"`
	RunID      string `json:"run_id"`
	RunLineage string `json:"run_lineage_id"`
	SourcePath string `json:"source_path"`
	SourceHash string `json:"source_hash"`
	AuthTag    string `json:"auth_tag"`
}

func ensureBaseline(run RunRecord, sourcePath string, sourceRoot *os.Root, statePath string, stateRoot *os.Root) (string, string, *os.Root, error) {
	parentName := filepath.Join("candidates", run.id)
	if err := stateRoot.MkdirAll(parentName, 0o700); err != nil {
		return "", "", nil, fmt.Errorf("create baseline parent: %w", err)
	}
	if err := requireDirectDirectories(stateRoot, "candidates", parentName); err != nil {
		return "", "", nil, err
	}
	parentRoot, err := stateRoot.OpenRoot(parentName)
	if err != nil {
		return "", "", nil, err
	}
	defer parentRoot.Close()
	if _, err := parentRoot.Lstat("baseline"); err == nil {
		path, hash, recordedSource, root, openErr := openBaseline(run, statePath, stateRoot)
		if openErr != nil {
			return "", "", nil, openErr
		}
		if recordedSource != sourcePath {
			_ = root.Close()
			return "", "", nil, fmt.Errorf("existing baseline belongs to another source workspace")
		}
		currentHash, hashErr := stableTreeHashFS(sourceRoot.FS())
		if hashErr != nil || currentHash != hash {
			_ = root.Close()
			return "", "", nil, fmt.Errorf("existing baseline does not match the requested source")
		}
		return path, hash, root, nil
	} else if !os.IsNotExist(err) {
		return "", "", nil, err
	}
	stagingName, sourceHash, err := stageStableSnapshot(sourceRoot.FS(), parentRoot)
	if err != nil {
		return "", "", nil, err
	}
	cleanup := func(primary error) (string, string, *os.Root, error) {
		return "", "", nil, errors.Join(primary, parentRoot.RemoveAll(stagingName))
	}
	if err := parentRoot.Rename(stagingName, "baseline"); err != nil {
		return cleanup(err)
	}
	manifest := baselineWire{
		GovernorID: run.owner.ID(), RunID: run.id, RunLineage: run.lineageID,
		SourcePath: sourcePath, SourceHash: sourceHash,
	}
	manifest.AuthTag = signBaseline(run.owner, manifest)
	if err := writeBaselineManifest(parentRoot, manifest); err != nil {
		_ = parentRoot.RemoveAll("baseline")
		return "", "", nil, err
	}
	path, hash, _, root, err := openBaseline(run, statePath, stateRoot)
	return path, hash, root, err
}

func openBaseline(run RunRecord, statePath string, stateRoot *os.Root) (string, string, string, *os.Root, error) {
	parentName := filepath.Join("candidates", run.id)
	baselineName := filepath.Join(parentName, "baseline")
	if err := requireDirectDirectories(stateRoot, "candidates", parentName, baselineName); err != nil {
		return "", "", "", nil, err
	}
	data, err := stateRoot.ReadFile(filepath.Join(parentName, "baseline.json"))
	if err != nil {
		return "", "", "", nil, fmt.Errorf("read baseline identity: %w", err)
	}
	var manifest baselineWire
	if err := recordauth.DecodeStrict(data, &manifest); err != nil {
		return "", "", "", nil, fmt.Errorf("decode baseline identity: %w", err)
	}
	if manifest.GovernorID != run.owner.ID() || manifest.RunID != run.id || manifest.RunLineage != run.lineageID ||
		manifest.SourcePath == "" || manifest.SourceHash == "" || !run.owner.Verify(manifest.AuthTag, baselinePayload(manifest)) {
		return "", "", "", nil, fmt.Errorf("baseline identity is not authenticated for this Run")
	}
	if run.sourceWorkspace != "" && manifest.SourcePath != run.sourceWorkspace {
		return "", "", "", nil, fmt.Errorf("baseline source differs from Run source workspace")
	}
	root, err := stateRoot.OpenRoot(baselineName)
	if err != nil {
		return "", "", "", nil, err
	}
	hash, err := stableTreeHashFS(root.FS())
	if err != nil || hash != manifest.SourceHash {
		_ = root.Close()
		return "", "", "", nil, fmt.Errorf("baseline bytes do not match authenticated identity")
	}
	return filepath.Join(statePath, baselineName), hash, manifest.SourcePath, root, nil
}

func signBaseline(owner *recordauth.Owner, manifest baselineWire) string {
	return owner.Sign(baselinePayload(manifest))
}

func baselinePayload(manifest baselineWire) []byte {
	manifest.AuthTag = ""
	data, err := json.Marshal(manifest)
	if err != nil {
		panic(err)
	}
	return data
}

func writeBaselineManifest(root *os.Root, manifest baselineWire) error {
	data, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	name := ".baseline-" + strings.TrimPrefix(newOpaqueID("baseline"), "baseline-") + ".json"
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = root.Remove(name)
		return err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		_ = root.Remove(name)
		return err
	}
	if err := root.Rename(name, "baseline.json"); err != nil {
		_ = root.Remove(name)
		return err
	}
	return nil
}

func candidateFromSnapshot(run RunRecord, attempt AttemptRecord, sourcePath, candidateRoot, baselinePath, workspacePath, sourceHash string, info fs.FileInfo) Candidate {
	return Candidate{
		owner: attempt.owner, id: "candidate-" + attempt.runID + "-" + attempt.id,
		runID: attempt.runID, runLineageID: attempt.runLineageID, attemptID: attempt.id,
		contractRevisionID: attempt.contractRevisionID, contractIdentity: attempt.contractIdentity,
		authorityGrantID: attempt.authorityGrantID, requestedRoot: run.candidateWorkspaceRoot,
		candidateRoot: candidateRoot, sourcePath: sourcePath, baselinePath: baselinePath,
		workspacePath: workspacePath, sourceHash: sourceHash,
		workspaceInfo: info,
	}
}

// snapshotIdentity binds Attempt success to the exact candidate contents that
// exist when execution finishes. The workspace is intentionally mutable while
// the Worker runs; later verification must compare against this sealed digest.
func (c Candidate) snapshotIdentity(run RunRecord, attempt AttemptRecord, baseline, currentFiles map[string]fileIdentity) (string, bool) {
	if c.owner == nil || c.workspaceInfo == nil || c.owner != run.owner || c.owner != attempt.owner ||
		c.runID != run.id || c.runLineageID != run.lineageID || c.runLineageID != attempt.runLineageID ||
		c.attemptID != attempt.id || c.contractRevisionID != attempt.contractRevisionID ||
		c.contractIdentity != run.contractIdentity || c.contractIdentity != attempt.contractIdentity ||
		c.authorityGrantID != attempt.authorityGrantID || c.requestedRoot != run.candidateWorkspaceRoot ||
		!validRecordID(c.id) || c.workspacePath == "" || c.baselinePath == "" || c.sourceHash == "" ||
		!isWithin(c.workspacePath, c.candidateRoot) || !isWithin(c.baselinePath, c.candidateRoot) {
		return "", false
	}
	resolved, root, err := openDirectRoot(c.requestedRoot, false)
	if err != nil {
		return "", false
	}
	defer root.Close()
	if resolved != c.candidateRoot {
		return "", false
	}
	relative, err := filepath.Rel(resolved, c.workspacePath)
	if err != nil || filepath.IsAbs(relative) {
		return "", false
	}
	current, err := root.Lstat(relative)
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !current.IsDir() || !os.SameFile(c.workspaceInfo, current) {
		return "", false
	}
	workspaceRoot, err := root.OpenRoot(relative)
	if err != nil {
		return "", false
	}
	defer workspaceRoot.Close()
	opened, err := workspaceRoot.Stat(".")
	if err != nil || !os.SameFile(current, opened) || !os.SameFile(c.workspaceInfo, opened) {
		return "", false
	}
	hash, err := scanTree(workspaceRoot.FS(), currentFiles)
	if err != nil {
		return "", false
	}
	_, baselineRoot, err := openDirectRoot(c.baselinePath, false)
	if err != nil {
		return "", false
	}
	defer baselineRoot.Close()
	baselineHash, err := scanTree(baselineRoot.FS(), baseline)
	return hash, err == nil && baselineHash == c.sourceHash
}

func openDirectRoot(name string, create bool) (string, *os.Root, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil, fmt.Errorf("root path is required")
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", nil, err
	}
	if create {
		if err := os.MkdirAll(abs, 0o700); err != nil {
			return "", nil, err
		}
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", nil, fmt.Errorf("root must be a direct directory")
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", nil, err
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return "", nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return "", nil, fmt.Errorf("root changed while it was being opened")
	}
	return resolved, root, nil
}

func requireDirectDirectories(root *os.Root, names ...string) error {
	for _, name := range names {
		info, err := root.Lstat(name)
		if err != nil {
			return fmt.Errorf("inspect candidate directory %q: %w", name, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("candidate directory %q is a link or non-directory", name)
		}
	}
	return nil
}

func createStagingRoot(root *os.Root) (string, error) {
	for attempt := 0; attempt < 10; attempt++ {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return "", err
		}
		name := ".candidate-" + hex.EncodeToString(token[:])
		if err := root.Mkdir(name, 0o700); os.IsExist(err) {
			continue
		} else if err != nil {
			return "", fmt.Errorf("create candidate staging directory: %w", err)
		}
		return name, nil
	}
	return "", fmt.Errorf("cannot allocate candidate staging directory")
}

// stageStableSnapshot verifies the copied tree against a post-copy source read.
// Callers still own publication and authenticated identity.
func stageStableSnapshot(source fs.FS, parent *os.Root) (string, string, error) {
	name, copied, err := stageTree(source, parent)
	if err != nil {
		return "", "", err
	}
	after, err := stableTreeHashFS(source)
	if err == nil && copied != after {
		err = fmt.Errorf("snapshot does not match a stable source")
	}
	if err != nil {
		return "", "", errors.Join(err, parent.RemoveAll(name))
	}
	return name, copied, nil
}

// stageTree owns copy resources, not publication. Callers validate the copied
// digest against either the current source or an authenticated Attempt seal.
func stageTree(source fs.FS, parent *os.Root) (string, string, error) {
	name, err := createStagingRoot(parent)
	if err != nil {
		return "", "", err
	}
	cleanup := func(err error) (string, string, error) {
		return "", "", errors.Join(err, parent.RemoveAll(name))
	}
	staging, err := parent.OpenRoot(name)
	if err != nil {
		return cleanup(err)
	}
	if err := copyTree(source, staging); err != nil {
		return cleanup(errors.Join(err, staging.Close()))
	}
	copied, hashErr := stableTreeHashFS(staging.FS())
	if err := errors.Join(hashErr, staging.Close()); err != nil {
		return cleanup(err)
	}
	return name, copied, nil
}

func copyTree(source fs.FS, destination *os.Root) error {
	return walkTreeFiles(source, func(path string, info fs.FileInfo, input io.Reader) error {
		if path == "." {
			return destination.Chmod(".", info.Mode().Perm())
		}
		localPath := filepath.FromSlash(path)
		if info.IsDir() {
			if err := destination.Mkdir(localPath, info.Mode().Perm()); err != nil {
				return err
			}
			return destination.Chmod(localPath, info.Mode().Perm())
		}
		output, err := destination.OpenFile(localPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(output, input)
		syncErr := output.Sync()
		chmodErr := output.Chmod(info.Mode().Perm())
		return errors.Join(copyErr, syncErr, chmodErr, output.Close())
	})
}

func stableTreeHashFS(filesystem fs.FS) (string, error) {
	return scanTree(filesystem, nil)
}

// Optional identities are collected from the same bytes as the tree digest.
// They are local to the caller and must be discarded if validation fails.
func scanTree(filesystem fs.FS, identities map[string]fileIdentity) (string, error) {
	hash := sha256.New()
	var buffer []byte
	err := walkTreeFiles(filesystem, func(path string, info fs.FileInfo, input io.Reader) error {
		if info.IsDir() {
			if identities != nil {
				identities[path] = fileIdentity{mode: info.Mode(), directory: true}
			}
			_, err := fmt.Fprintf(hash, "D %s %04o\n", path, info.Mode().Perm())
			return err
		}
		if _, err := fmt.Fprintf(hash, "F %s %d %04o\n", path, info.Size(), info.Mode().Perm()); err != nil {
			return err
		}
		if buffer == nil {
			buffer = make([]byte, 32*1024)
		}
		// Hide WriterTo so every file uses this traversal's buffer.
		reader := struct{ io.Reader }{input}
		if identities == nil {
			_, err := io.CopyBuffer(hash, reader, buffer)
			return err
		}
		fileHash := sha256.New()
		_, err := io.CopyBuffer(io.MultiWriter(hash, fileHash), reader, buffer)
		if err == nil {
			identities[path] = fileIdentity{hash: fmt.Sprintf("sha256:%x", fileHash.Sum(nil)), mode: info.Mode()}
		}
		return err
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", hash.Sum(nil)), nil
}

// Copying, sealing and comparison share traversal and file lifetime rules.
// Callers supply an os.Root-backed FS; directories have no input stream.
func walkTreeFiles(filesystem fs.FS, visit func(string, fs.FileInfo, io.Reader) error) error {
	return fs.WalkDir(filesystem, ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic links are not allowed in candidate sources: %s", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.IsDir() {
			return visit(path, info, nil)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("irregular file is not allowed in candidate sources: %s", path)
		}
		file, err := filesystem.Open(path)
		if err != nil {
			return err
		}
		return errors.Join(visit(path, info, file), file.Close())
	})
}

func isWithin(path, parent string) bool {
	relative, err := filepath.Rel(parent, path)
	if err != nil {
		return false
	}
	return relative == "." || (relative != ".." && !filepath.IsAbs(relative) &&
		!strings.HasPrefix(relative, ".."+string(os.PathSeparator)))
}
