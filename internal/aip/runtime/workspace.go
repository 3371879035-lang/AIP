package runtime

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
)

type FileSnapshot struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
}

type ProjectSnapshot struct {
	Root   string         `json:"root"`
	Files  []FileSnapshot `json:"files"`
	SHA256 string         `json:"sha256"`
}

type Workspace struct {
	SourceRoot     string
	Root           string
	BaselineCommit string
	SourceSnapshot ProjectSnapshot
	// InputPaths is the Host-created projection of explicitly authorized task
	// inputs into this isolated workspace. Keys are stable AuthorityInput IDs;
	// values are absolute paths inside Root. It is execution metadata, not a
	// second permission policy.
	InputPaths map[string]string
}

type WorkspaceChange struct {
	Status string `json:"status"`
	Path   string `json:"path"`
}

func PrepareIsolatedWorkspace(sourceRoot, destination string) (Workspace, error) {
	files, err := projectFiles(sourceRoot)
	if err != nil {
		return Workspace{}, err
	}
	return prepareIsolatedWorkspace(sourceRoot, destination, files)
}

// PrepareRestrictedIsolatedWorkspace copies only explicitly approved source
// files into a disposable AIP workspace. It is for fixed read contracts where
// even discovery or snapshotting unrelated files would be an authority breach.
func PrepareRestrictedIsolatedWorkspace(sourceRoot, destination string, paths []string) (Workspace, error) {
	paths = contract.NormalizeStrings(paths)
	if len(paths) == 0 {
		return Workspace{}, errors.New("restricted workspace requires declared paths")
	}
	return prepareIsolatedWorkspace(sourceRoot, destination, paths)
}

// PrepareEmptyRestrictedIsolatedWorkspace creates a disposable baseline with
// no copied source files. It is valid only for a Host-validated create-only
// scope: callers must not use it as a way to widen an existing read contract.
func PrepareEmptyRestrictedIsolatedWorkspace(sourceRoot, destination string) (Workspace, error) {
	return prepareIsolatedWorkspace(sourceRoot, destination, []string{})
}

// PrepareReusableRestrictedIsolatedWorkspace reopens a preflight isolation
// only when its declared-file snapshot still matches. Unlike the general
// reusable helper, it never enumerates unrelated source or workspace files.
func PrepareReusableRestrictedIsolatedWorkspace(sourceRoot, destination string, paths []string) (Workspace, error) {
	source, err := filepath.Abs(strings.TrimSpace(sourceRoot))
	if err != nil || source == "" {
		return Workspace{}, fmt.Errorf("invalid source root: %w", err)
	}
	dest, err := filepath.Abs(strings.TrimSpace(destination))
	if err != nil || dest == "" {
		return Workspace{}, fmt.Errorf("invalid destination: %w", err)
	}
	if sameOrInside(source, dest) || sameOrInside(dest, source) {
		return Workspace{}, errors.New("source and isolated workspace must not contain one another")
	}
	paths = contract.NormalizeStrings(paths)
	if len(paths) == 0 {
		return Workspace{}, errors.New("restricted workspace requires declared paths")
	}
	if _, err := os.Stat(dest); os.IsNotExist(err) {
		return PrepareRestrictedIsolatedWorkspace(source, dest, paths)
	} else if err != nil {
		return Workspace{}, err
	}
	if err := ensureIsolationRoot(dest); err != nil {
		return Workspace{}, err
	}
	sourceSnapshot, err := SnapshotProject(source, paths)
	if err != nil {
		return Workspace{}, err
	}
	destSnapshot, err := SnapshotProject(dest, paths)
	if err != nil {
		return Workspace{}, err
	}
	if sourceSnapshot.SHA256 != destSnapshot.SHA256 {
		return Workspace{}, errors.New("restricted isolated preflight snapshot mismatch")
	}
	status, err := gitOutput(dest, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return Workspace{}, err
	}
	if strings.TrimSpace(status) != "" {
		return Workspace{}, errors.New("restricted isolated preflight workspace is not clean")
	}
	commit, err := gitOutput(dest, "rev-parse", "HEAD")
	if err != nil {
		return Workspace{}, err
	}
	return Workspace{SourceRoot: source, Root: dest, BaselineCommit: strings.TrimSpace(commit), SourceSnapshot: sourceSnapshot}, nil
}

func prepareIsolatedWorkspace(sourceRoot, destination string, files []string) (Workspace, error) {
	source, err := filepath.Abs(strings.TrimSpace(sourceRoot))
	if err != nil || source == "" {
		return Workspace{}, fmt.Errorf("invalid source root: %w", err)
	}
	dest, err := filepath.Abs(strings.TrimSpace(destination))
	if err != nil || dest == "" {
		return Workspace{}, fmt.Errorf("invalid destination: %w", err)
	}
	if sameOrInside(source, dest) || sameOrInside(dest, source) {
		return Workspace{}, errors.New("source and isolated workspace must not contain one another")
	}
	if _, err := os.Stat(dest); err == nil {
		return Workspace{}, fmt.Errorf("isolated workspace already exists: %s", dest)
	} else if !os.IsNotExist(err) {
		return Workspace{}, err
	}
	files = contract.NormalizeStrings(files)
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return Workspace{}, err
	}
	for _, rel := range files {
		if err := copyProjectFile(source, dest, rel); err != nil {
			return Workspace{}, err
		}
	}
	snapshot, err := SnapshotProject(source, files)
	if err != nil {
		return Workspace{}, err
	}
	// The disposable repository does not use Git hook templates. Omitting them
	// also avoids Windows MAX_PATH failures in deeply nested AIP session homes.
	if err := git(dest, "init", "-q", "--template="); err != nil {
		return Workspace{}, err
	}
	if err := git(dest, "config", "user.email", "aip-runtime@local.invalid"); err != nil {
		return Workspace{}, err
	}
	if err := git(dest, "config", "user.name", "AIP Runtime"); err != nil {
		return Workspace{}, err
	}
	if err := git(dest, "config", "core.autocrlf", "false"); err != nil {
		return Workspace{}, err
	}
	if runtime.GOOS == "windows" {
		// Windows workspaces may contain deeply nested project paths. This affects
		// only the disposable AIP repository, never the user source tree.
		if err := git(dest, "config", "core.longpaths", "true"); err != nil {
			return Workspace{}, err
		}
	}
	if err := git(dest, "add", "-A"); err != nil {
		return Workspace{}, err
	}
	if err := git(dest, "commit", "--allow-empty", "-qm", "AIP frozen baseline"); err != nil {
		return Workspace{}, err
	}
	commit, err := gitOutput(dest, "rev-parse", "HEAD")
	if err != nil {
		return Workspace{}, err
	}
	return Workspace{SourceRoot: source, Root: dest, BaselineCommit: strings.TrimSpace(commit), SourceSnapshot: snapshot}, nil
}

// MaterializeAuthorizedInputs copies user-supplied local inputs into an
// existing isolated workspace and commits them into its frozen baseline.
// Project-local inputs retain their relative path; external inputs receive a
// generated internal path. The caller still owns disclosure and write policy.
func MaterializeAuthorizedInputs(workspace Workspace, authority contract.AuthorityEnvelope) (Workspace, error) {
	if err := ensureIsolationRoot(workspace.Root); err != nil {
		return Workspace{}, err
	}
	workspace.InputPaths = make(map[string]string)
	changed := false
	for _, input := range authority.Inputs {
		if !hasAuthorityCapability(authority.Capabilities, contract.AuthorityReadLocal) ||
			!hasAuthorityCapability(input.Capabilities, contract.AuthorityReadLocal) ||
			strings.TrimSpace(input.LocalPath) == "" {
			continue
		}
		source, err := filepath.Abs(input.LocalPath)
		if err != nil {
			return Workspace{}, fmt.Errorf("resolve authorized input %q: %w", input.DisplayName, err)
		}
		info, err := os.Lstat(source)
		if err != nil {
			return Workspace{}, fmt.Errorf("inspect authorized input %q: %w", input.DisplayName, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return Workspace{}, fmt.Errorf("authorized input cannot be a symbolic link: %s", input.DisplayName)
		}
		relative, projectLocal := relativeInside(workspace.SourceRoot, source)
		if !projectLocal {
			relative = filepath.Join(".aip-inputs", safeInputComponent(input.ID, source), filepath.Base(source))
		}
		destination, err := resolveInside(workspace.Root, relative)
		if err != nil {
			return Workspace{}, err
		}
		copied, err := copyAuthorizedInput(source, destination)
		if err != nil {
			return Workspace{}, fmt.Errorf("materialize authorized input %q: %w", input.DisplayName, err)
		}
		changed = changed || copied
		workspace.InputPaths[input.ID] = destination
	}
	if changed {
		if err := git(workspace.Root, "add", "-A"); err != nil {
			return Workspace{}, err
		}
		if err := git(workspace.Root, "commit", "--allow-empty", "-qm", "AIP authorized inputs"); err != nil {
			return Workspace{}, err
		}
		commit, err := gitOutput(workspace.Root, "rev-parse", "HEAD")
		if err != nil {
			return Workspace{}, err
		}
		workspace.BaselineCommit = strings.TrimSpace(commit)
	}
	return workspace, nil
}

func copyAuthorizedInput(source, destination string) (bool, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("symbolic links are not allowed: %s", source)
	}
	if info.IsDir() {
		changed := false
		err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("symbolic links are not allowed: %s", path)
			}
			if entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(source, path)
			if err != nil || !filepath.IsLocal(rel) {
				return fmt.Errorf("authorized input path escapes its directory: %s", path)
			}
			copied, err := copyAuthorizedInputFile(path, filepath.Join(destination, rel))
			changed = changed || copied
			return err
		})
		return changed, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("authorized input is not a regular file or directory: %s", source)
	}
	return copyAuthorizedInputFile(source, destination)
}

func copyAuthorizedInputFile(source, destination string) (bool, error) {
	if existing, err := os.Stat(destination); err == nil {
		if existing.IsDir() {
			return false, fmt.Errorf("authorized input collides with directory: %s", destination)
		}
		same, err := filesEqual(source, destination)
		if err != nil || !same {
			return false, fmt.Errorf("authorized input collides with project file: %s", destination)
		}
		return false, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	info, err := os.Stat(source)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return false, err
	}
	in, err := os.Open(source)
	if err != nil {
		return false, err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return false, err
	}
	return true, out.Close()
}

func filesEqual(left, right string) (bool, error) {
	leftData, err := os.ReadFile(left)
	if err != nil {
		return false, err
	}
	rightData, err := os.ReadFile(right)
	if err != nil {
		return false, err
	}
	return bytes.Equal(leftData, rightData), nil
}

func relativeInside(root, path string) (string, bool) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(root, path)
	return filepath.ToSlash(rel), err == nil && (rel == "." || filepath.IsLocal(rel))
}

func safeInputComponent(id, source string) string {
	var b strings.Builder
	for _, value := range id {
		if value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9' || value == '-' || value == '_' {
			b.WriteRune(value)
		}
	}
	if b.Len() > 0 {
		return b.String()
	}
	sum := sha256.Sum256([]byte(source))
	return "input-" + hex.EncodeToString(sum[:6])
}

func hasAuthorityCapability(values []contract.AuthorityCapability, capability contract.AuthorityCapability) bool {
	for _, value := range values {
		if value == capability {
			return true
		}
	}
	return false
}

// PrepareReusableIsolatedWorkspace reopens a preflight copy only when it is
// still an untouched AIP isolation of the current source snapshot. Normal
// builder workspaces must remain single-use and continue using
// PrepareIsolatedWorkspace directly.
func PrepareReusableIsolatedWorkspace(sourceRoot, destination string) (Workspace, error) {
	source, err := filepath.Abs(strings.TrimSpace(sourceRoot))
	if err != nil || source == "" {
		return Workspace{}, fmt.Errorf("invalid source root: %w", err)
	}
	dest, err := filepath.Abs(strings.TrimSpace(destination))
	if err != nil || dest == "" {
		return Workspace{}, fmt.Errorf("invalid destination: %w", err)
	}
	if sameOrInside(source, dest) || sameOrInside(dest, source) {
		return Workspace{}, errors.New("source and isolated workspace must not contain one another")
	}
	if _, err := os.Stat(dest); os.IsNotExist(err) {
		return PrepareIsolatedWorkspace(source, dest)
	} else if err != nil {
		return Workspace{}, err
	}
	if err := ensureIsolationRoot(dest); err != nil {
		return Workspace{}, err
	}

	sourceFiles, err := projectFiles(source)
	if err != nil {
		return Workspace{}, err
	}
	sourceSnapshot, err := SnapshotProject(source, sourceFiles)
	if err != nil {
		return Workspace{}, err
	}
	destFiles, err := projectFiles(dest)
	if err != nil {
		return Workspace{}, err
	}
	destSnapshot, err := SnapshotProject(dest, destFiles)
	if err != nil {
		return Workspace{}, err
	}
	if sourceSnapshot.SHA256 != destSnapshot.SHA256 {
		return Workspace{}, errors.New("isolated preflight snapshot mismatch")
	}
	status, err := gitOutput(dest, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return Workspace{}, err
	}
	if strings.TrimSpace(status) != "" {
		return Workspace{}, errors.New("isolated preflight workspace is not clean")
	}
	commit, err := gitOutput(dest, "rev-parse", "HEAD")
	if err != nil {
		return Workspace{}, err
	}
	return Workspace{SourceRoot: source, Root: dest, BaselineCommit: strings.TrimSpace(commit), SourceSnapshot: sourceSnapshot}, nil
}

func SnapshotProject(root string, paths []string) (ProjectSnapshot, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return ProjectSnapshot{}, err
	}
	if paths == nil {
		paths, err = projectFiles(abs)
		if err != nil {
			return ProjectSnapshot{}, err
		}
	}
	files := make([]FileSnapshot, 0, len(paths))
	for _, rel := range paths {
		full, err := resolveInside(abs, rel)
		if err != nil {
			return ProjectSnapshot{}, err
		}
		info, err := os.Lstat(full)
		if err != nil {
			return ProjectSnapshot{}, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return ProjectSnapshot{}, fmt.Errorf("symbolic links are not allowed in an AIP snapshot: %s", rel)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return ProjectSnapshot{}, err
		}
		sum := sha256.Sum256(data)
		files = append(files, FileSnapshot{Path: filepath.ToSlash(filepath.Clean(rel)), SHA256: hex.EncodeToString(sum[:]), Mode: uint32(info.Mode().Perm())})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	hash, err := canonicalSnapshotHash(files)
	if err != nil {
		return ProjectSnapshot{}, err
	}
	return ProjectSnapshot{Root: filepath.Clean(abs), Files: files, SHA256: hash}, nil
}

func (w Workspace) Reset() error {
	if err := ensureIsolationRoot(w.Root); err != nil {
		return err
	}
	if err := git(w.Root, "reset", "--hard", w.BaselineCommit); err != nil {
		return err
	}
	// Verification commands may create ignored caches, coverage files or build
	// products. They belong to Harness execution, not the next Worker attempt.
	// This workspace is an AIP-owned isolated copy, so remove ignored artifacts
	// as well before reapplying the frozen public acceptance patch.
	return git(w.Root, "clean", "-fdx")
}

// RemoveKnownRuntimeArtifacts removes only untracked Python bytecode files
// created inside __pycache__ directories. A Worker may legitimately execute
// its own code while developing, but those interpreter products are not part
// of the requested patch. All other files remain for normal scope validation.
func (w Workspace) RemoveKnownRuntimeArtifacts() ([]string, error) {
	if err := ensureIsolationRoot(w.Root); err != nil {
		return nil, err
	}
	raw, err := gitOutputBytes(w.Root, "-c", "core.quotepath=false", "ls-files", "--others", "-z")
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, entry := range bytes.Split(raw, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		rel := filepath.ToSlash(filepath.Clean(string(entry)))
		parts := strings.Split(rel, "/")
		ext := strings.ToLower(filepath.Ext(rel))
		if len(parts) < 2 || parts[len(parts)-2] != "__pycache__" || (ext != ".pyc" && ext != ".pyo") {
			continue
		}
		full, err := resolveInside(w.Root, rel)
		if err != nil {
			return nil, err
		}
		info, err := os.Lstat(full)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(full); err != nil {
			return nil, err
		}
		removed = append(removed, rel)
		_ = os.Remove(filepath.Dir(full))
	}
	sort.Strings(removed)
	return removed, nil
}

func (w Workspace) Changes() ([]WorkspaceChange, error) {
	raw, err := gitOutputBytes(w.Root, "-c", "core.quotepath=false", "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	parts := bytes.Split(raw, []byte{0})
	changes := make([]WorkspaceChange, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		entry := string(parts[i])
		if entry == "" {
			continue
		}
		if len(entry) < 4 {
			return nil, fmt.Errorf("unexpected git status entry %q", entry)
		}
		status := entry[:2]
		path := filepath.ToSlash(strings.TrimSpace(entry[3:]))
		if strings.Contains(status, "R") || strings.Contains(status, "C") {
			i++ // porcelain -z stores the second rename path as the next entry
		}
		changes = append(changes, WorkspaceChange{Status: status, Path: path})
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	return changes, nil
}

func (w Workspace) CanonicalDiff() ([]byte, string, error) {
	if err := ensureIsolationRoot(w.Root); err != nil {
		return nil, "", err
	}
	if err := git(w.Root, "add", "-N", "."); err != nil {
		return nil, "", err
	}
	numstat, err := gitOutput(w.Root, "diff", "--numstat", "--no-ext-diff")
	if err != nil {
		return nil, "", err
	}
	for _, line := range strings.Split(strings.TrimSpace(numstat), "\n") {
		if strings.HasPrefix(line, "-\t-\t") {
			return nil, "", errors.New("binary modifications are not allowed")
		}
	}
	diff, err := gitOutputBytes(w.Root, "diff", "--no-ext-diff", "--no-color", "--binary")
	if err != nil {
		return nil, "", err
	}
	diff = bytes.ReplaceAll(diff, []byte("\r\n"), []byte("\n"))
	if len(bytes.TrimSpace(diff)) == 0 {
		return nil, "", errors.New("worker produced no change")
	}
	sum := sha256.Sum256(diff)
	return diff, hex.EncodeToString(sum[:]), nil
}

func (w Workspace) ApplyPatch(patch []byte) error {
	if err := ensureIsolationRoot(w.Root); err != nil {
		return err
	}
	patch = normalizeGitPatch(patch)
	check := exec.Command("git", "apply", "--check", "--recount", "--whitespace=nowarn", "-")
	check.Dir = w.Root
	check.Stdin = bytes.NewReader(patch)
	if output, err := check.CombinedOutput(); err != nil {
		return fmt.Errorf("git apply --check: %w: %s", err, strings.TrimSpace(string(output)))
	}
	apply := exec.Command("git", "apply", "--recount", "--whitespace=nowarn", "-")
	apply.Dir = w.Root
	apply.Stdin = bytes.NewReader(patch)
	if output, err := apply.CombinedOutput(); err != nil {
		return fmt.Errorf("git apply: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func normalizeGitPatch(patch []byte) []byte {
	normalized := bytes.ReplaceAll(append([]byte(nil), patch...), []byte("\r\n"), []byte("\n"))
	if len(normalized) > 0 && normalized[len(normalized)-1] != '\n' {
		normalized = append(normalized, '\n')
	}
	return normalized
}

func projectFiles(root string) ([]string, error) {
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		raw, err := gitOutputBytes(root, "-c", "core.quotepath=false", "ls-files", "--cached", "--others", "--exclude-standard", "-z")
		if err == nil {
			parts := bytes.Split(raw, []byte{0})
			var files []string
			for _, part := range parts {
				if len(part) > 0 {
					files = append(files, filepath.ToSlash(string(part)))
				}
			}
			sort.Strings(files)
			return files, nil
		}
	}
	var files []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if rel != "." && (entry.Name() == ".git" || entry.Name() == "node_modules" || entry.Name() == "__pycache__" || entry.Name() == ".pytest_cache") {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic links are not allowed in an AIP snapshot: %s", rel)
		}
		if entry.Type().IsRegular() {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	return files, err
}

func copyProjectFile(source, dest, rel string) error {
	from, err := resolveInside(source, rel)
	if err != nil {
		return err
	}
	to, err := resolveInside(dest, rel)
	if err != nil {
		return err
	}
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symbolic links are not allowed in an AIP workspace: %s", rel)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func resolveInside(root, relative string) (string, error) {
	if filepath.IsAbs(relative) {
		return "", fmt.Errorf("absolute path is outside AIP workspace: %s", relative)
	}
	clean := filepath.Clean(relative)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes AIP workspace: %s", relative)
	}
	full := filepath.Join(root, clean)
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes AIP workspace: %s", relative)
	}
	return full, nil
}

func sameOrInside(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

func ensureIsolationRoot(root string) error {
	root = filepath.Clean(strings.TrimSpace(root))
	if root == "" || root == "." || filepath.Dir(root) == root {
		return fmt.Errorf("refusing unsafe isolation root %q", root)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return fmt.Errorf("workspace is not an AIP git isolation root: %w", err)
	}
	return nil
}

func canonicalSnapshotHash(files []FileSnapshot) (string, error) {
	data, err := contractCanonical(files)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func contractCanonical(value any) ([]byte, error) {
	return contractCanonicalJSON(value)
}

func git(root string, args ...string) error {
	_, err := gitOutputBytes(root, args...)
	return err
}

func gitOutput(root string, args ...string) (string, error) {
	data, err := gitOutputBytes(root, args...)
	return string(data), err
}

func gitOutputBytes(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return output, nil
}
