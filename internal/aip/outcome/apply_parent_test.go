package outcome

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestApplicationParentOwnsDirectoryResolution(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll("nested/deeper", 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"report.txt", "nested/report.txt", "nested/deeper/report.txt"} {
		t.Run(path, func(t *testing.T) {
			parent, leaf, closeParent, err := openDirectApplicationParent(root, path)
			if err != nil {
				t.Fatal(err)
			}
			defer closeParent()
			if leaf != "report.txt" || filepath.Dir(leaf) != "." {
				t.Fatalf("publication received non-leaf path %q", leaf)
			}
			if err := parent.WriteFile(leaf, []byte(path), 0o600); err != nil {
				t.Fatal(err)
			}
			if data, err := root.ReadFile(path); err != nil || string(data) != path {
				t.Fatalf("wrong publication parent: %q, %v", data, err)
			}
		})
	}
	for _, path := range []string{"missing/deeper/report.txt", "report.txt/child.txt", "../escape.txt"} {
		t.Run(path, func(t *testing.T) {
			_, _, closeParent, err := openDirectApplicationParent(root, path)
			defer closeParent()
			if err == nil {
				t.Fatal("invalid parent accepted")
			}
			if path == "missing/deeper/report.txt" && !errors.Is(err, errApplicationAncestorMissing) {
				t.Fatalf("missing parent lost conflict classification: %v", err)
			}
		})
	}
	if _, err := root.Stat("missing"); !os.IsNotExist(err) {
		t.Fatalf("parent resolution silently created a directory: %v", err)
	}
}
