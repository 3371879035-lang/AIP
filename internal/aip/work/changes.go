package work

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
	baseline, current := make(map[string]fileIdentity), make(map[string]fileIdentity)
	if err := validateSealedCandidate(run, attempt, candidate, baseline, current); err != nil {
		return nil, err
	}
	changes := make([]CandidateChange, 0)
	// Type replacements use the same removal and creation rules as other changes.
	for path, before := range baseline {
		after, exists := current[path]
		if exists && before.directory == after.directory {
			continue
		}
		if before.directory {
			changes = append(changes, CandidateChange{Path: path, Kind: ChangeDeleteDirectory, BaselineMode: uint32(before.mode.Perm())})
		} else {
			changes = append(changes, CandidateChange{Path: path, Kind: ChangeDelete, BaselineHash: before.hash, BaselineMode: uint32(before.mode.Perm()), Mode: uint32(before.mode.Perm())})
		}
	}
	for path, after := range current {
		before, hadBefore := baseline[path]
		switch {
		case !hadBefore || before.directory != after.directory:
			if after.directory {
				changes = append(changes, CandidateChange{Path: path, Kind: ChangeCreateDirectory, Mode: uint32(after.mode.Perm())})
			} else {
				changes = append(changes, CandidateChange{Path: path, Kind: ChangeCreate, CandidateHash: after.hash, Mode: uint32(after.mode.Perm())})
			}
		case before.directory:
			if before.mode.Perm() != after.mode.Perm() {
				return nil, fmt.Errorf("directory mode changes are not supported for Delivery: %s", path)
			}
		case before.hash != after.hash || before.mode.Perm() != after.mode.Perm():
			changes = append(changes, CandidateChange{Path: path, Kind: ChangeUpdate, BaselineHash: before.hash, BaselineMode: uint32(before.mode.Perm()), CandidateHash: after.hash, Mode: uint32(after.mode.Perm())})
		}
	}
	// Keep tool caches sealed and available for inspection, but don't install
	// newly tagged cache trees in the project. A tag cannot hide an existing
	// directory, the project root or a replacement of a user's file.
	var caches []string
	for _, change := range changes {
		dir, tagged := strings.CutSuffix(change.Path, "/CACHEDIR.TAG")
		if _, existed := baseline[dir]; !tagged || existed || change.Kind != ChangeCreate {
			continue
		}
		data, _, err := ReadCandidateChange(candidate, change)
		if err != nil {
			return nil, err
		}
		if bytes.HasPrefix(data, []byte("Signature: 8a477f597d28d172789f06886806bc55")) {
			caches = append(caches, dir)
		}
	}
	for _, dir := range caches {
		changes = slices.DeleteFunc(changes, func(c CandidateChange) bool {
			return c.Path == dir || strings.HasPrefix(c.Path, dir+"/")
		})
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
