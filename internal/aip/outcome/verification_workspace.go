package outcome

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"reasonix/internal/aip/work"
)

// VerificationWorkspaceFactory owns disposable copies used by the independent
// Harness. It has no model, command, Acceptance, Delivery, or Run transition
// authority.
type VerificationWorkspaceFactory struct {
	root string
}

func NewVerificationWorkspaceFactory(root string) (*VerificationWorkspaceFactory, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, fmt.Errorf("verification workspace root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	abs = filepath.Clean(abs)
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("verification workspace root must be a direct directory")
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	return &VerificationWorkspaceFactory{root: filepath.Clean(resolved)}, nil
}

func (f *VerificationWorkspaceFactory) Create(request VerifyRequest) (*VerificationWorkspace, error) {
	if f == nil || f.root == "" {
		return nil, fmt.Errorf("verification workspace factory is required")
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	if overlaps(f.root, request.Candidate.WorkspacePath()) ||
		overlaps(f.root, request.Candidate.SourcePath()) ||
		overlaps(f.root, request.Run.CandidateWorkspaceRoot()) {
		return nil, fmt.Errorf("verification workspace must not overlap source or candidate roots")
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	name := "verify-" + hex.EncodeToString(token[:])
	path, err := work.MaterializeSealedCandidate(request.Run, request.Attempt, request.Candidate, filepath.Join(f.root, name))
	if err != nil {
		return nil, err
	}
	return &VerificationWorkspace{
		root: f.root, path: path, runID: request.Run.ID(), attemptID: request.Attempt.ID(),
		candidateID: request.Candidate.ID(), candidateHash: request.Attempt.CandidateHash(),
	}, nil
}

type VerificationWorkspace struct {
	mu            sync.Mutex
	root          string
	path          string
	runID         string
	attemptID     string
	candidateID   string
	candidateHash string
	closed        bool
}

func (w *VerificationWorkspace) Path() string {
	if w == nil {
		return ""
	}
	return w.path
}

func (w *VerificationWorkspace) Close() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	if w.root == "" || w.path == "" || !within(w.path, w.root) || filepath.Dir(w.path) != w.root {
		return fmt.Errorf("verification workspace identity is invalid")
	}
	root, err := os.OpenRoot(w.root)
	if err != nil {
		return err
	}
	err = root.RemoveAll(filepath.Base(w.path))
	closeErr := root.Close()
	if err == nil && closeErr == nil {
		w.closed = true
	}
	if err != nil {
		return err
	}
	return closeErr
}

func overlaps(left, right string) bool {
	leftAbs, leftErr := filepath.Abs(left)
	rightAbs, rightErr := filepath.Abs(right)
	return leftErr == nil && rightErr == nil && (within(leftAbs, rightAbs) || within(rightAbs, leftAbs))
}

func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && (rel == "." || (filepath.IsLocal(rel) && rel != ".."))
}
