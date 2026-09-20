package work

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type ChangeKind string

const (
	ChangeCreate          ChangeKind = "create"
	ChangeUpdate          ChangeKind = "update"
	ChangeDelete          ChangeKind = "delete"
	ChangeCreateDirectory ChangeKind = "create_directory"
	ChangeDeleteDirectory ChangeKind = "delete_directory"
)

type CandidateChange struct {
	Path          string     `json:"path"`
	Kind          ChangeKind `json:"kind"`
	BaselineHash  string     `json:"baseline_hash,omitempty"`
	BaselineMode  uint32     `json:"baseline_mode,omitempty"`
	CandidateHash string     `json:"candidate_hash,omitempty"`
	Mode          uint32     `json:"mode,omitempty"`
}

// CandidateChanges derives a deterministic file-level change set from the
// authenticated Run baseline and sealed Candidate. It follows no links and
// assigns no Delivery or conflict meaning.
func CandidateChanges(run RunRecord, attempt AttemptRecord, candidate Candidate) ([]CandidateChange, error) {
	if err := ValidateSealedCandidate(run, attempt, candidate); err != nil {
		return nil, err
	}
	_, baselineRoot, err := openDirectRoot(candidate.baselinePath, false)
	if err != nil {
		return nil, err
	}
	defer baselineRoot.Close()
	_, candidateRoot, err := openDirectRoot(candidate.workspacePath, false)
	if err != nil {
		return nil, err
	}
	defer candidateRoot.Close()
	baseline, err := treeIdentities(baselineRoot)
	if err != nil {
		return nil, err
	}
	current, err := treeIdentities(candidateRoot)
	if err != nil {
		return nil, err
	}
	paths := make(map[string]struct{}, len(baseline)+len(current))
	for path := range baseline {
		paths[path] = struct{}{}
	}
	for path := range current {
		paths[path] = struct{}{}
	}
	ordered := make([]string, 0, len(paths))
	for path := range paths {
		ordered = append(ordered, path)
	}
	changes := make([]CandidateChange, 0)
	for _, path := range ordered {
		before, hadBefore := baseline[path]
		after, hasAfter := current[path]
		switch {
		case !hadBefore && hasAfter:
			if after.directory {
				changes = append(changes, CandidateChange{Path: path, Kind: ChangeCreateDirectory, Mode: uint32(after.mode.Perm())})
			} else {
				changes = append(changes, CandidateChange{Path: path, Kind: ChangeCreate, CandidateHash: after.hash, Mode: uint32(after.mode.Perm())})
			}
		case hadBefore && !hasAfter:
			if before.directory {
				changes = append(changes, CandidateChange{Path: path, Kind: ChangeDeleteDirectory, BaselineMode: uint32(before.mode.Perm())})
			} else {
				changes = append(changes, CandidateChange{Path: path, Kind: ChangeDelete, BaselineHash: before.hash, BaselineMode: uint32(before.mode.Perm()), Mode: uint32(before.mode.Perm())})
			}
		case before.directory != after.directory:
			if before.directory {
				changes = append(changes,
					CandidateChange{Path: path, Kind: ChangeDeleteDirectory, BaselineMode: uint32(before.mode.Perm())},
					CandidateChange{Path: path, Kind: ChangeCreate, CandidateHash: after.hash, Mode: uint32(after.mode.Perm())})
			} else {
				changes = append(changes,
					CandidateChange{Path: path, Kind: ChangeDelete, BaselineHash: before.hash, BaselineMode: uint32(before.mode.Perm()), Mode: uint32(before.mode.Perm())},
					CandidateChange{Path: path, Kind: ChangeCreateDirectory, Mode: uint32(after.mode.Perm())})
			}
		case before.directory:
			if before.mode.Perm() != after.mode.Perm() {
				return nil, fmt.Errorf("directory mode changes are not supported for Delivery: %s", path)
			}
		case before.hash != after.hash || before.mode.Perm() != after.mode.Perm():
			changes = append(changes, CandidateChange{Path: path, Kind: ChangeUpdate, BaselineHash: before.hash, BaselineMode: uint32(before.mode.Perm()), CandidateHash: after.hash, Mode: uint32(after.mode.Perm())})
		}
	}
	sort.SliceStable(changes, func(i, j int) bool { return changeLess(changes[i], changes[j]) })
	if err := ValidateSealedCandidate(run, attempt, candidate); err != nil {
		return nil, fmt.Errorf("candidate changed while deriving Delivery changes: %w", err)
	}
	return changes, nil
}

func ReadCandidateChange(candidate Candidate, change CandidateChange) ([]byte, fs.FileMode, error) {
	if change.Kind == ChangeDelete || !filepath.IsLocal(change.Path) {
		return nil, 0, fmt.Errorf("change has no candidate file")
	}
	_, root, err := openDirectRoot(candidate.workspacePath, false)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	info, err := root.Lstat(filepath.FromSlash(change.Path))
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, 0, fmt.Errorf("candidate change is not a direct regular file")
	}
	data, err := root.ReadFile(filepath.FromSlash(change.Path))
	if err != nil {
		return nil, 0, err
	}
	if hashBytes(data) != change.CandidateHash || uint32(info.Mode().Perm()) != change.Mode {
		return nil, 0, fmt.Errorf("candidate change bytes no longer match the sealed change set")
	}
	return data, info.Mode().Perm(), nil
}

type fileIdentity struct {
	hash      string
	mode      fs.FileMode
	directory bool
}

func treeIdentities(root *os.Root) (map[string]fileIdentity, error) {
	result := make(map[string]fileIdentity)
	err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic links are not allowed in candidate trees: %s", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			result[path] = fileIdentity{mode: info.Mode(), directory: true}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("irregular file is not allowed in candidate trees: %s", path)
		}
		file, err := root.Open(filepath.FromSlash(path))
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, copyErr := io.Copy(hash, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		result[path] = fileIdentity{hash: fmt.Sprintf("sha256:%x", hash.Sum(nil)), mode: info.Mode()}
		return nil
	})
	return result, err
}

func changeLess(left, right CandidateChange) bool {
	rank := func(kind ChangeKind) int {
		switch kind {
		case ChangeDelete:
			return 0
		case ChangeDeleteDirectory:
			return 1
		case ChangeCreateDirectory:
			return 2
		default:
			return 3
		}
	}
	lr, rr := rank(left.Kind), rank(right.Kind)
	if lr != rr {
		return lr < rr
	}
	ld, rd := strings.Count(filepath.ToSlash(left.Path), "/"), strings.Count(filepath.ToSlash(right.Path), "/")
	if left.Kind == ChangeDeleteDirectory && ld != rd {
		return ld > rd
	}
	if left.Kind == ChangeCreateDirectory && ld != rd {
		return ld < rd
	}
	return left.Path < right.Path
}

func hashBytes(data []byte) string {
	digest := sha256.Sum256(data)
	return fmt.Sprintf("sha256:%x", digest[:])
}
