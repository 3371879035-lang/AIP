package outcome

import (
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/work"
)

func TestSourceRelationRequiresCandidateModeAsWellAsBytes(t *testing.T) {
	rootPath := t.TempDir()
	path := filepath.Join(rootPath, "mode.txt")
	if err := os.WriteFile(path, []byte("same"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	info, err := root.Stat("mode.txt")
	if err != nil {
		t.Fatal(err)
	}
	wanted := os.FileMode(0o755)
	if info.Mode().Perm() == wanted.Perm() {
		wanted = 0o600
	}
	item := ApplicationItem{Path: "mode.txt", Kind: work.ChangeCreate, CandidateHash: digest([]byte("same")), Mode: uint32(wanted)}
	relation, err := sourceRelation(root, item)
	if err != nil {
		t.Fatal(err)
	}
	if relation == "candidate" {
		t.Fatalf("same bytes with mode %v were mistaken for requested mode %v", info.Mode().Perm(), wanted.Perm())
	}
}

func TestGuardedPublicationPreservesConcurrentWriter(t *testing.T) {
	rootPath := t.TempDir()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	baseline := []byte("baseline")
	if err := root.WriteFile("guard", baseline, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("target.txt", []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("staging", []byte("candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	conflict, err := publishGuardedExisting(root, "staging", "target.txt", "guard", ApplicationItem{
		Path: "target.txt", Kind: work.ChangeUpdate, BaselineHash: digest(baseline), BaselineMode: 0o600,
		CandidateHash: digest([]byte("candidate")), Mode: 0o600,
	})
	if err != nil || !conflict {
		t.Fatalf("conflict=%v err=%v", conflict, err)
	}
	data, err := root.ReadFile("target.txt")
	if err != nil || string(data) != "external" {
		t.Fatalf("target=%q err=%v", data, err)
	}
}

func TestNestedGuardedDeletePreservesConcurrentWriter(t *testing.T) {
	rootPath := t.TempDir()
	if err := os.Mkdir(filepath.Join(rootPath, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(filepath.Join(rootPath, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("guard", []byte("baseline"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("target.txt", []byte("concurrent user edit"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := root.Stat("guard")
	if err != nil {
		t.Fatal(err)
	}
	conflict, err := publishGuardedExisting(root, "", "target.txt", "guard", ApplicationItem{
		Path: "sub/target.txt", Kind: work.ChangeDelete,
		BaselineHash: digest([]byte("baseline")), BaselineMode: uint32(info.Mode().Perm()),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !conflict {
		t.Fatal("nested deletion reported success despite a live conflicting target")
	}
	data, err := root.ReadFile("target.txt")
	if err != nil || string(data) != "concurrent user edit" {
		t.Fatalf("concurrent target=%q err=%v", data, err)
	}
}

func TestGuardedDirectoryDeletePreservesReplacementFile(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("sub", []byte("concurrent replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	conflict, err := publishGuardedDirectoryDelete(root, "sub", "guard", ApplicationItem{
		Path: "sub", Kind: work.ChangeDeleteDirectory, BaselineMode: 0o700,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !conflict {
		t.Fatal("replacement file was reported as a successful directory deletion")
	}
	data, err := root.ReadFile("sub")
	if err != nil || string(data) != "concurrent replacement" {
		t.Fatalf("replacement file=%q err=%v", data, err)
	}
}
