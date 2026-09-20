//go:build !windows

package outcome_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/outcome"
)

func TestApplyManagerRejectsSymlinkedDestinationAncestor(t *testing.T) {
	source := t.TempDir()
	current := succeededApplyChain(t, "run-symlinked-ancestor", source, func(root string) {
		writeApplyFile(t, root, "sub/a.txt", "baseline")
		writeApplyFile(t, root, "other/a.txt", "baseline")
	}, func(candidate string) {
		writeApplyFile(t, candidate, "sub/a.txt", "candidate")
	})
	if err := os.Remove(filepath.Join(source, "sub", "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(source, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", filepath.Join(source, "sub")); err != nil {
		t.Fatal(err)
	}

	governor, delivery, grant := applyInputs(t, current)
	manager, err := outcome.NewApplyManager(t.TempDir(), &memoryDeliveryJournal{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery); err == nil {
		t.Fatal("Delivery followed a symlinked destination ancestor")
	}
	assertApplyFile(t, source, "other/a.txt", "baseline")
}
