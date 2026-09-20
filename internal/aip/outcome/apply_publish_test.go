package outcome

import (
	"os"
	"testing"

	"reasonix/internal/aip/work"
)

func TestPublishApplicationCreateNeverReplacesConcurrentFile(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("target.txt", []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("staging.txt", []byte("candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishApplicationFile(root, "staging.txt", "target.txt", work.ChangeCreate); err == nil {
		t.Fatal("create replaced a concurrently published source file")
	}
	data, err := root.ReadFile("target.txt")
	if err != nil || string(data) != "user" {
		t.Fatalf("concurrent source bytes = %q, %v", data, err)
	}
	if _, err := root.Stat("staging.txt"); !os.IsNotExist(err) {
		t.Fatalf("failed create left staging file: %v", err)
	}
}

func TestPublishApplicationUpdateFailurePreservesSource(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("target", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("target/user.txt", []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("staging.txt", []byte("candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishApplicationFile(root, "staging.txt", "target", work.ChangeUpdate); err == nil {
		t.Fatal("update unexpectedly replaced a non-file source target")
	}
	data, err := root.ReadFile("target/user.txt")
	if err != nil || string(data) != "user" {
		t.Fatalf("source changed after failed replacement: %q, %v", data, err)
	}
	if _, err := root.Stat("staging.txt"); !os.IsNotExist(err) {
		t.Fatalf("failed update left staging file: %v", err)
	}
}

func TestGuardedUpdateRestoresSourceWhenCandidatePublicationFails(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("target.txt", []byte("baseline"), 0o600); err != nil {
		t.Fatal(err)
	}
	item := ApplicationItem{
		Path: "target.txt", Kind: work.ChangeUpdate,
		BaselineHash: digest([]byte("baseline")), BaselineMode: 0o600,
		CandidateHash: digest([]byte("candidate")), Mode: 0o600,
	}
	conflicted, err := publishGuardedExisting(root, "missing-staging.txt", "target.txt", "guard.txt", item)
	if err != nil || !conflicted {
		t.Fatalf("publication result conflicted=%v err=%v", conflicted, err)
	}
	data, err := root.ReadFile("target.txt")
	if err != nil || string(data) != "baseline" {
		t.Fatalf("source after failed publication=%q, %v", data, err)
	}
	if _, err := root.Lstat("guard.txt"); !os.IsNotExist(err) {
		t.Fatalf("restored source retained guard: %v", err)
	}
}
