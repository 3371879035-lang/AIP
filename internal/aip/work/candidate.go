package work

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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
	workspacePath      string
	sourceHash         string
	workspaceInfo      fs.FileInfo
}

func (c Candidate) ID() string            { return c.id }
func (c Candidate) RunID() string         { return c.runID }
func (c Candidate) AttemptID() string     { return c.attemptID }
func (c Candidate) SourcePath() string    { return c.sourcePath }
func (c Candidate) WorkspacePath() string { return c.workspacePath }
func (c Candidate) SourceHash() string    { return c.sourceHash }

// ValidateSealedCandidate confirms that the current candidate bytes still
// match the snapshot that ended this Attempt.
func ValidateSealedCandidate(run RunRecord, attempt AttemptRecord, candidate Candidate) error {
	if attempt.Status() != AttemptSucceeded || attempt.CandidateID() != candidate.ID() {
		return fmt.Errorf("Attempt does not identify this succeeded candidate")
	}
	hash, ok := candidate.snapshotIdentity(run, attempt)
	if !ok || hash != attempt.CandidateHash() {
		return fmt.Errorf("candidate no longer matches the sealed Attempt snapshot")
	}
	return nil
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
	return f.createSnapshot(run, attempt, sourcePath, sourceRoot, statePath, stateRoot)
}

// Continue snapshots the previous failed or interrupted Attempt workspace into
// the next Attempt. It preserves work already performed while keeping each
// Attempt in a distinct immutable lineage location.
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
	if candidate, exists, err := existingContinuation(run, next, sourcePath, sourceRoot, statePath, stateRoot); err != nil || exists {
		return candidate, err
	}
	return f.createSnapshot(run, next, sourcePath, sourceRoot, statePath, stateRoot)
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
	hash, err := stableTreeHashFS(workspaceRoot.FS())
	if err != nil || hash != attempt.candidateHash {
		return Candidate{}, fmt.Errorf("sealed Candidate content does not match its Attempt")
	}
	workspacePath := filepath.Join(statePath, workspaceName)
	candidate := candidateFromSnapshot(run, attempt, workspacePath, statePath, workspacePath, hash, info)
	if err := ValidateSealedCandidate(run, attempt, candidate); err != nil {
		return Candidate{}, err
	}
	return candidate, nil
}

func existingContinuation(run RunRecord, attempt AttemptRecord, sourcePath string, sourceRoot *os.Root, statePath string, stateRoot *os.Root) (Candidate, bool, error) {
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
	return candidateFromSnapshot(run, attempt, sourcePath, statePath, filepath.Join(statePath, workspaceName), sourceHashBefore, info), true, nil
}

func validateContinuation(run RunRecord, previous, next AttemptRecord) error {
	ids := run.AttemptIDs()
	previousCanContinue := previous.status == AttemptFailed || previous.status == AttemptInterrupted
	if err := ValidateCurrentAttempt(run, next); err != nil || previous.owner != run.owner ||
		!previousCanContinue || previous.runID != run.id ||
		previous.runLineageID != run.lineageID || previous.sequence+1 != next.sequence ||
		len(ids) < 2 || ids[len(ids)-2] != previous.id || ids[len(ids)-1] != next.id ||
		previous.contractRevisionID != next.contractRevisionID ||
		previous.contractIdentity != next.contractIdentity ||
		previous.authorityGrantID != next.authorityGrantID {
		return fmt.Errorf("continuation requires the previous failed or interrupted Attempt and current next Attempt from one Run")
	}
	return nil
}

func (f CandidateFactory) createSnapshot(run RunRecord, attempt AttemptRecord, sourcePath string, sourceRoot *os.Root, statePath string, stateRoot *os.Root) (Candidate, error) {

	sourceHashBefore, err := stableTreeHashFS(sourceRoot.FS())
	if err != nil {
		return Candidate{}, fmt.Errorf("inspect candidate source: %w", err)
	}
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

	stagingName, err := createStagingRoot(parentRoot)
	if err != nil {
		return Candidate{}, err
	}
	cleanup := func(primary error) error {
		cleanupErr := parentRoot.RemoveAll(stagingName)
		if cleanupErr != nil {
			cleanupErr = fmt.Errorf("clean candidate staging directory: %w", cleanupErr)
		}
		return errors.Join(primary, cleanupErr)
	}
	stagingRoot, err := parentRoot.OpenRoot(stagingName)
	if err != nil {
		return Candidate{}, cleanup(fmt.Errorf("open candidate staging directory: %w", err))
	}
	if err := copyRoot(sourceRoot, stagingRoot); err != nil {
		_ = stagingRoot.Close()
		return Candidate{}, cleanup(fmt.Errorf("copy candidate workspace: %w", err))
	}
	candidateHash, err := stableTreeHashFS(stagingRoot.FS())
	closeErr := stagingRoot.Close()
	if err != nil || closeErr != nil {
		return Candidate{}, cleanup(errors.Join(fmt.Errorf("inspect copied candidate: %w", err), closeErr))
	}
	sourceHashAfter, err := stableTreeHashFS(sourceRoot.FS())
	if err != nil {
		return Candidate{}, cleanup(fmt.Errorf("reinspect candidate source: %w", err))
	}
	if sourceHashBefore != sourceHashAfter {
		return Candidate{}, cleanup(fmt.Errorf("candidate source changed while snapshotting"))
	}
	if candidateHash != sourceHashBefore {
		return Candidate{}, cleanup(fmt.Errorf("candidate snapshot does not match its source"))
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
	return candidateFromSnapshot(run, attempt, sourcePath, statePath, filepath.Join(statePath, parentName, "workspace"), sourceHashBefore, published), nil
}

func candidateFromSnapshot(run RunRecord, attempt AttemptRecord, sourcePath, candidateRoot, workspacePath, sourceHash string, info fs.FileInfo) Candidate {
	return Candidate{
		owner: attempt.owner, id: "candidate-" + attempt.runID + "-" + attempt.id,
		runID: attempt.runID, runLineageID: attempt.runLineageID, attemptID: attempt.id,
		contractRevisionID: attempt.contractRevisionID, contractIdentity: attempt.contractIdentity,
		authorityGrantID: attempt.authorityGrantID, requestedRoot: run.candidateWorkspaceRoot,
		candidateRoot: candidateRoot, sourcePath: sourcePath,
		workspacePath: workspacePath, sourceHash: sourceHash,
		workspaceInfo: info,
	}
}

// snapshotIdentity binds Attempt success to the exact candidate contents that
// exist when execution finishes. The workspace is intentionally mutable while
// the Worker runs; later verification must compare against this sealed digest.
func (c Candidate) snapshotIdentity(run RunRecord, attempt AttemptRecord) (string, bool) {
	if c.owner == nil || c.workspaceInfo == nil || c.owner != run.owner || c.owner != attempt.owner ||
		c.runID != run.id || c.runLineageID != run.lineageID || c.runLineageID != attempt.runLineageID ||
		c.attemptID != attempt.id || c.contractRevisionID != attempt.contractRevisionID ||
		c.contractIdentity != run.contractIdentity || c.contractIdentity != attempt.contractIdentity ||
		c.authorityGrantID != attempt.authorityGrantID || c.requestedRoot != run.candidateWorkspaceRoot ||
		!validRecordID(c.id) || c.workspacePath == "" || c.sourceHash == "" ||
		!isWithin(c.workspacePath, c.candidateRoot) {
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
	current, err := root.Stat(relative)
	if err != nil || !current.IsDir() || !os.SameFile(c.workspaceInfo, current) {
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
	hash, err := stableTreeHashFS(workspaceRoot.FS())
	return hash, err == nil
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

func copyRoot(source, destination *os.Root) error {
	return fs.WalkDir(source.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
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
		if path == "." {
			return destination.Chmod(".", info.Mode().Perm())
		}
		localPath := filepath.FromSlash(path)
		if entry.IsDir() {
			if err := destination.Mkdir(localPath, info.Mode().Perm()); err != nil {
				return err
			}
			return destination.Chmod(localPath, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("irregular file is not allowed in candidate sources: %s", path)
		}
		input, err := source.Open(localPath)
		if err != nil {
			return err
		}
		output, err := destination.OpenFile(localPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			_ = input.Close()
			return err
		}
		_, copyErr := io.Copy(output, input)
		syncErr := output.Sync()
		chmodErr := output.Chmod(info.Mode().Perm())
		return errors.Join(copyErr, syncErr, chmodErr, output.Close(), input.Close())
	})
}

func stableTreeHashFS(filesystem fs.FS) (string, error) {
	hash := sha256.New()
	err := fs.WalkDir(filesystem, ".", func(path string, entry fs.DirEntry, walkErr error) error {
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
		if entry.IsDir() {
			_, err = fmt.Fprintf(hash, "D %s %04o\n", path, info.Mode().Perm())
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("irregular file is not allowed in candidate sources: %s", path)
		}
		if _, err := fmt.Fprintf(hash, "F %s %d %04o\n", path, info.Size(), info.Mode().Perm()); err != nil {
			return err
		}
		file, err := filesystem.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(hash, file)
		return errors.Join(copyErr, file.Close())
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", hash.Sum(nil)), nil
}

func isWithin(path, parent string) bool {
	relative, err := filepath.Rel(parent, path)
	if err != nil {
		return false
	}
	return relative == "." || (relative != ".." && !filepath.IsAbs(relative) &&
		!strings.HasPrefix(relative, ".."+string(os.PathSeparator)))
}
