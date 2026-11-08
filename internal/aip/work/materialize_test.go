package work_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/work"
)

func TestMaterializeSealedCandidatePreservesTreeAndIsolation(t *testing.T) {
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	data := []byte{0, 255, 10, 13, 128}
	if err := os.WriteFile(filepath.Join(source, "data"), data, 0600); err != nil {
		t.Fatal(err)
	}
	governor, run, attempt := newRunningAttempt(t, "run-materialize")
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	destination := filepath.Join(parent, "verification")
	path, err := work.MaterializeSealedCandidate(run, sealed, candidate, destination)
	if err != nil {
		t.Fatal(err)
	}
	if treeHash(t, path) != treeHash(t, candidate.WorkspacePath()) {
		t.Fatal("materialized tree lost file contents")
	}
	for _, name := range []string{".", "empty", "data"} {
		before, err := os.Stat(filepath.Join(candidate.WorkspacePath(), name))
		if err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(filepath.Join(path, name))
		if err != nil {
			t.Fatal(err)
		}
		if before.IsDir() != after.IsDir() || before.Mode().Perm() != after.Mode().Perm() {
			t.Fatalf("materialization changed %s type or supported permissions: %v != %v", name, before.Mode(), after.Mode())
		}
	}
	if err := os.WriteFile(filepath.Join(path, "data"), []byte("verification output"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{source, candidate.BaselinePath(), candidate.WorkspacePath()} {
		got, err := os.ReadFile(filepath.Join(root, "data"))
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("verification modified original tree %s: %q %v", root, got, err)
		}
	}
	if _, err := work.MaterializeSealedCandidate(run, sealed, candidate, destination); err == nil {
		t.Fatal("materialization overwrote an existing verification workspace")
	}
	got, err := os.ReadFile(filepath.Join(path, "data"))
	if err != nil || string(got) != "verification output" {
		t.Fatalf("existing destination changed: %q %v", got, err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 1 || entries[0].Name() != "verification" {
		t.Fatalf("materialization leaked staging: %v %v", entries, err)
	}
}

func TestMaterializeRejectsUnsealedOrChangedWorkWithoutPublishing(t *testing.T) {
	for _, kind := range []string{"unfinished", "candidate", "baseline"} {
		t.Run(kind, func(t *testing.T) {
			source := t.TempDir()
			if err := os.WriteFile(filepath.Join(source, "data"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			governor, run, attempt := newRunningAttempt(t, "run-invalid-copy")
			candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
			if err != nil {
				t.Fatal(err)
			}
			if kind != "unfinished" {
				attempt, err = governor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
				if err != nil {
					t.Fatal(err)
				}
				root := candidate.WorkspacePath()
				if kind == "baseline" {
					root = candidate.BaselinePath()
				}
				if err := os.WriteFile(filepath.Join(root, "data"), []byte("modified"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			parent := t.TempDir()
			path, err := work.MaterializeSealedCandidate(run, attempt, candidate, filepath.Join(parent, "copy"))
			if err == nil || path != "" {
				t.Fatalf("invalid work materialized: %q %v", path, err)
			}
			entries, err := os.ReadDir(parent)
			if err != nil || len(entries) != 0 {
				t.Fatalf("invalid work left files: %v %v", entries, err)
			}
		})
	}
}
