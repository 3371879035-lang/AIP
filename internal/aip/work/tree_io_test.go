package work

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestSealedTreeDigestKeepsHistoricalEncoding(t *testing.T) {
	tree := fstest.MapFS{
		".":        {Mode: fs.ModeDir | 0755},
		"empty":    {Mode: fs.ModeDir | 0700},
		"a.txt":    {Data: []byte("a\x00\n"), Mode: 0600},
		"z":        {Mode: fs.ModeDir | 0750},
		"z/\u6587": {Data: []byte("payload"), Mode: 0644},
	}
	wire := "D . 0755\nF a.txt 3 0600\na\x00\nD empty 0700\nD z 0750\nF z/\u6587 7 0644\npayload"
	want := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(wire)))
	got, err := stableTreeHashFS(tree)
	if err != nil || got != want {
		t.Fatalf("historical seal encoding changed: got %q, want %q, err=%v", got, want, err)
	}
	got, err = scanTree(tree, make(map[string]fileIdentity))
	if err != nil || got != want {
		t.Fatalf("identity collection changed historical encoding: got %q, want %q, err=%v", got, want, err)
	}
}

func TestTreeCopyAndIdentitiesRetainEmptyDirectoriesAndBinaryFiles(t *testing.T) {
	sourcePath, destinationPath := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(sourcePath, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte{0, 255, 10, 13, 128}
	if err := os.WriteFile(filepath.Join(sourcePath, "data.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	source, err := os.OpenRoot(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	destination, err := os.OpenRoot(destinationPath)
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if err := copyTree(source.FS(), destination); err != nil {
		t.Fatal(err)
	}
	before, err := stableTreeHashFS(source.FS())
	if err != nil {
		t.Fatal(err)
	}
	after, err := stableTreeHashFS(destination.FS())
	if err != nil || before != after {
		t.Fatalf("copy changed content or metadata: %q != %q, %v", before, after, err)
	}
	identities := make(map[string]fileIdentity)
	_, err = scanTree(destination.FS(), identities)
	if err != nil || len(identities) != 3 || !identities["empty"].directory || identities["data.bin"].hash != hashBytes(data) {
		t.Fatalf("comparison identities changed: %+v, %v", identities, err)
	}
}

func TestTreeHashPropagatesReadAndCloseFailure(t *testing.T) {
	readErr, closeErr := errors.New("read interrupted"), errors.New("close interrupted")
	tree := &failingTreeFS{MapFS: fstest.MapFS{"data": {Data: []byte("content"), Mode: 0600}}, readErr: readErr, closeErr: closeErr}
	hash, err := stableTreeHashFS(tree)
	if hash != "" || !errors.Is(err, readErr) || !errors.Is(err, closeErr) || tree.closed != 1 {
		t.Fatalf("failed read became a seal or leaked a file: hash=%q err=%v closes=%d", hash, err, tree.closed)
	}
}

func TestStagedSnapshotPreservesTreeWithoutPublishing(t *testing.T) {
	sourcePath, parentPath := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(sourcePath, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourcePath, "data"), []byte{0, 255, 10}, 0600); err != nil {
		t.Fatal(err)
	}
	source, err := os.OpenRoot(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	parent, err := os.OpenRoot(parentPath)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	name, hash, err := stageStableSnapshot(source.FS(), parent)
	if err != nil {
		t.Fatal(err)
	}
	want, err := stableTreeHashFS(source.FS())
	if err != nil || hash != want {
		t.Fatalf("source identity changed: %q, %q, %v", hash, want, err)
	}
	copy, err := parent.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	got, err := stableTreeHashFS(copy.FS())
	if err != nil || got != want {
		t.Fatalf("snapshot differs: %q, %q, %v", got, want, err)
	}
	entries, err := os.ReadDir(parentPath)
	if err != nil || len(entries) != 1 || entries[0].Name() != name {
		t.Fatalf("snapshot published extra paths: %v, %v", entries, err)
	}
}

func TestSnapshotPreparationReadsSourceOnlyForCopyAndVerification(t *testing.T) {
	sourcePath, parentPath := t.TempDir(), t.TempDir()
	data := make([]byte, 1024*1024)
	if err := os.WriteFile(filepath.Join(sourcePath, "data"), data, 0600); err != nil {
		t.Fatal(err)
	}
	parent, err := os.OpenRoot(parentPath)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	source := &snapshotReadFS{FS: os.DirFS(sourcePath)}
	name, digest, err := stageStableSnapshot(source, parent)
	if err != nil || name == "" || digest == "" {
		t.Fatalf("snapshot: name=%q digest=%q err=%v", name, digest, err)
	}
	t.Logf("source bytes read: %d for %d bytes of project data", source.bytes, len(data))
	if source.bytes != int64(2*len(data)) {
		t.Fatalf("snapshot preparation reread source unnecessarily: %d bytes", source.bytes)
	}
	copy, err := parent.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	actual, err := stableTreeHashFS(copy.FS())
	if err != nil || actual != digest {
		t.Fatalf("published identity differs from copied bytes: %q != %q, %v", actual, digest, err)
	}
}

func TestSnapshotRejectsSourceChangesDuringCopy(t *testing.T) {
	for _, change := range []string{"content", "addition", "deletion"} {
		t.Run(change, func(t *testing.T) {
			sourcePath, parentPath := t.TempDir(), t.TempDir()
			dataPath := filepath.Join(sourcePath, "data")
			if err := os.WriteFile(dataPath, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			parent, err := os.OpenRoot(parentPath)
			if err != nil {
				t.Fatal(err)
			}
			defer parent.Close()
			changed := false
			source := &snapshotReadFS{FS: os.DirFS(sourcePath), afterRead: func() error {
				entries, err := os.ReadDir(parentPath)
				if err != nil || changed {
					return err
				}
				// Inject only after the copier has opened its destination file.
				if len(entries) == 0 {
					return nil
				}
				if _, err := os.Stat(filepath.Join(parentPath, entries[0].Name(), "data")); os.IsNotExist(err) {
					return nil
				} else if err != nil {
					return err
				}
				var changeErr error
				switch change {
				case "content":
					changeErr = os.WriteFile(dataPath, []byte("modified"), 0600)
				case "addition":
					changeErr = os.WriteFile(filepath.Join(sourcePath, "added"), []byte("new"), 0600)
				default:
					changeErr = os.Remove(dataPath)
				}
				changed = changeErr == nil
				return changeErr
			}}
			if change == "deletion" {
				// Windows cannot remove the open input; delete after copy closes it,
				// before the post-copy source traversal.
				source.afterClose, source.afterRead = source.afterRead, nil
			}
			name, digest, err := stageStableSnapshot(source, parent)
			if !changed || err == nil || name != "" || digest != "" {
				t.Fatalf("changed source accepted: changed=%v name=%q digest=%q err=%v", changed, name, digest, err)
			}
			entries, err := os.ReadDir(parentPath)
			if err != nil || len(entries) != 0 {
				t.Fatalf("failed snapshot left a partial workspace: %v %v", entries, err)
			}
		})
	}
}

func TestSnapshotUsesBytesAvailableWhenCopyStarts(t *testing.T) {
	sourcePath, parentPath := t.TempDir(), t.TempDir()
	dataPath := filepath.Join(sourcePath, "data")
	if err := os.WriteFile(dataPath, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	parent, err := os.OpenRoot(parentPath)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	changed := false
	source := &snapshotReadFS{FS: os.DirFS(sourcePath), beforeOpen: func() error {
		entries, err := os.ReadDir(parentPath)
		if err != nil || len(entries) == 0 || changed {
			return err
		}
		changed = true
		return os.WriteFile(dataPath, []byte("modified"), 0600)
	}}
	name, digest, err := stageStableSnapshot(source, parent)
	if err != nil || !changed {
		t.Fatalf("stable copy-time source was rejected: changed=%v err=%v", changed, err)
	}
	data, err := parent.ReadFile(filepath.Join(name, "data"))
	if err != nil || string(data) != "modified" {
		t.Fatalf("snapshot did not capture copy-time bytes: %q %v", data, err)
	}
	want, err := stableTreeHashFS(os.DirFS(sourcePath))
	if err != nil || digest != want {
		t.Fatalf("snapshot identity differs from final source: %q != %q, %v", digest, want, err)
	}
}

func TestSnapshotRejectsCopyCloseFailureAndStagedCorruption(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("corrupt-%v", corrupt), func(t *testing.T) {
			sourcePath, parentPath := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(sourcePath, "data"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			parent, err := os.OpenRoot(parentPath)
			if err != nil {
				t.Fatal(err)
			}
			defer parent.Close()
			failure := errors.New("copy source close failed")
			injected := false
			source := &snapshotReadFS{FS: os.DirFS(sourcePath), afterClose: func() error {
				entries, err := os.ReadDir(parentPath)
				if err != nil || injected || len(entries) == 0 {
					return err
				}
				if corrupt {
					err := os.WriteFile(filepath.Join(parentPath, entries[0].Name(), "data"), []byte("corrupt!"), 0600)
					injected = err == nil
					return err
				}
				injected = true
				return failure
			}}
			name, digest, err := stageStableSnapshot(source, parent)
			if !injected || err == nil || name != "" || digest != "" || (!corrupt && !errors.Is(err, failure)) {
				t.Fatalf("failed copy accepted: injected=%v name=%q digest=%q err=%v", injected, name, digest, err)
			}
			entries, err := os.ReadDir(parentPath)
			if err != nil || len(entries) != 0 {
				t.Fatalf("failed staging left files: %v %v", entries, err)
			}
		})
	}
}

type snapshotReadFS struct {
	fs.FS
	bytes      int64
	beforeOpen func() error
	afterRead  func() error
	afterClose func() error
}

func (s *snapshotReadFS) Open(name string) (fs.File, error) {
	if s.beforeOpen != nil {
		if err := s.beforeOpen(); err != nil {
			return nil, err
		}
	}
	file, err := s.FS.Open(name)
	if err != nil || name != "data" {
		return file, err
	}
	return &snapshotReadFile{File: file, owner: s}, nil
}

type snapshotReadFile struct {
	fs.File
	owner *snapshotReadFS
}

func (f *snapshotReadFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	f.owner.bytes += int64(n)
	if n > 0 && f.owner.afterRead != nil {
		err = errors.Join(err, f.owner.afterRead())
	}
	return n, err
}

func (f *snapshotReadFile) Close() error {
	err := f.File.Close()
	if f.owner.afterClose != nil {
		err = errors.Join(err, f.owner.afterClose())
	}
	return err
}

func TestStagedSnapshotRejectsUnstableOrUnreadableSourceAndCleansUp(t *testing.T) {
	// Source opens now belong to the copy and its final source verification.
	for _, phase := range []int{1, 2} {
		for _, change := range []bool{false, true} {
			if phase == 1 && change {
				continue
			}
			t.Run(fmt.Sprintf("phase-%d/change-%t", phase, change), func(t *testing.T) {
				sourcePath, alternatePath, parentPath := t.TempDir(), t.TempDir(), t.TempDir()
				for path, text := range map[string]string{sourcePath: "original", alternatePath: "modified"} {
					if err := os.WriteFile(filepath.Join(path, "data"), []byte(text), 0600); err != nil {
						t.Fatal(err)
					}
				}
				parent, err := os.OpenRoot(parentPath)
				if err != nil {
					t.Fatal(err)
				}
				defer parent.Close()
				failure := errors.New("injected snapshot read failure")
				tree := &snapshotSourceFS{FS: os.DirFS(sourcePath), alternate: os.DirFS(alternatePath), phase: phase, change: change, failure: failure}
				name, hash, err := stageStableSnapshot(tree, parent)
				if err == nil || name != "" || hash != "" {
					t.Fatalf("invalid snapshot accepted: %q %q %v", name, hash, err)
				}
				if !change && !errors.Is(err, failure) {
					t.Fatalf("read error lost: %v", err)
				}
				entries, err := os.ReadDir(parentPath)
				if err != nil || len(entries) != 0 {
					t.Fatalf("failed staging left files: %v %v", entries, err)
				}
			})
		}
	}
}

type snapshotSourceFS struct {
	fs.FS
	alternate    fs.FS
	phase, reads int
	change       bool
	failure      error
}

func (s *snapshotSourceFS) Open(name string) (fs.File, error) {
	if name == "data" {
		s.reads++
		if s.reads >= s.phase {
			if s.change {
				return s.alternate.Open(name)
			}
			return nil, s.failure
		}
	}
	return s.FS.Open(name)
}

func TestTreeTraversalClosesInputAfterConsumerFailure(t *testing.T) {
	consumerErr, closeErr := errors.New("consumer failed"), errors.New("close failed")
	tree := &failingTreeFS{MapFS: fstest.MapFS{"data": {Data: []byte("content"), Mode: 0600}}, closeErr: closeErr}
	err := walkTreeFiles(tree, func(_ string, info fs.FileInfo, _ io.Reader) error {
		if info.IsDir() {
			return nil
		}
		return consumerErr
	})
	if !errors.Is(err, consumerErr) || !errors.Is(err, closeErr) || tree.closed != 1 {
		t.Fatalf("consumer error lost or input leaked: %v, closes=%d", err, tree.closed)
	}
}

func TestTreeTraversalRejectsLinksAndIrregularEntries(t *testing.T) {
	for _, mode := range []fs.FileMode{fs.ModeSymlink, fs.ModeNamedPipe, fs.ModeDevice} {
		t.Run(mode.String(), func(t *testing.T) {
			visited := false
			err := walkTreeFiles(fstest.MapFS{"unsafe": {Mode: mode | 0600}}, func(path string, _ fs.FileInfo, _ io.Reader) error {
				visited = visited || path == "unsafe"
				return nil
			})
			if err == nil || visited {
				t.Fatalf("unsafe entry reached consumer: visited=%v, err=%v", visited, err)
			}
		})
	}
}

type failingTreeFS struct {
	fstest.MapFS
	readErr, closeErr error
	closed            int
}

func (f *failingTreeFS) Open(path string) (fs.File, error) {
	file, err := f.MapFS.Open(path)
	if err != nil || path != "data" {
		return file, err
	}
	return &failingTreeFile{File: file, owner: f}, nil
}

type failingTreeFile struct {
	fs.File
	owner *failingTreeFS
}

func (f *failingTreeFile) Read(p []byte) (int, error) {
	if f.owner.readErr != nil {
		return 0, f.owner.readErr
	}
	return f.File.Read(p)
}
func (f *failingTreeFile) Close() error {
	f.owner.closed++
	return errors.Join(f.File.Close(), f.owner.closeErr)
}
