package work

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestStageTreeReturnsCopiedIdentityWithoutRereadingSource(t *testing.T) {
	sourcePath, parentPath := t.TempDir(), t.TempDir()
	data := []byte("original")
	if err := os.WriteFile(filepath.Join(sourcePath, "data"), data, 0600); err != nil {
		t.Fatal(err)
	}
	parent, err := os.OpenRoot(parentPath)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	source := &snapshotReadFS{FS: os.DirFS(sourcePath)}
	name, digest, err := stageTree(source, parent)
	if err != nil || name == "" || digest == "" {
		t.Fatalf("stage tree: %q %q %v", name, digest, err)
	}
	if source.bytes != int64(len(data)) {
		t.Fatalf("copy repeated source reads: %d", source.bytes)
	}
	staged, err := parent.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Close()
	actual, err := stableTreeHashFS(staged.FS())
	if err != nil || actual != digest {
		t.Fatalf("staged identity: %q != %q, %v", digest, actual, err)
	}
	entries, err := os.ReadDir(parentPath)
	if err != nil || len(entries) != 1 || entries[0].Name() != name {
		t.Fatalf("unexpected published paths: %v %v", entries, err)
	}
}

func TestStageTreePropagatesCopyFailuresAndCleansPartialTree(t *testing.T) {
	for _, failRead := range []bool{false, true} {
		t.Run(map[bool]string{false: "close", true: "read-and-close"}[failRead], func(t *testing.T) {
			parentPath := t.TempDir()
			parent, err := os.OpenRoot(parentPath)
			if err != nil {
				t.Fatal(err)
			}
			defer parent.Close()
			closeErr := errors.New("source close failed")
			readErr := errors.New("source read failed")
			source := &failingTreeFS{
				MapFS:    fstest.MapFS{"data": {Data: []byte("content"), Mode: fs.FileMode(0600)}},
				closeErr: closeErr,
			}
			if failRead {
				source.readErr = readErr
			}
			name, digest, err := stageTree(source, parent)
			if name != "" || digest != "" || !errors.Is(err, closeErr) || (failRead && !errors.Is(err, readErr)) || source.closed != 1 {
				t.Fatalf("copy failure lost: name=%q digest=%q err=%v closes=%d", name, digest, err, source.closed)
			}
			entries, err := os.ReadDir(parentPath)
			if err != nil || len(entries) != 0 {
				t.Fatalf("partial staging remained: %v %v", entries, err)
			}
		})
	}
}
