//go:build windows

package state_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/state"
)

func TestStoreRejectsWindowsJunctionRunDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	runs := filepath.Join(root, "runs")
	if err := os.MkdirAll(runs, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(runs, "run-1")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Skipf("cannot create Junction fixture: %v: %s", err, output)
	}
	_, _, contract, run, attempt, grant := newRecords(t, "run-1")
	if err := state.NewStore(root).SaveInitialWork(context.Background(), contract, run, attempt, grant); err == nil {
		t.Fatal("Store followed a Windows Junction outside its state root")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("Store wrote through a Junction: %v", entries)
	}
}

func TestStoreRejectsWindowsJunctionStateRoot(t *testing.T) {
	parent := t.TempDir()
	outside := t.TempDir()
	root := filepath.Join(parent, "state-link")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", root, outside).CombinedOutput(); err != nil {
		t.Skipf("cannot create Junction fixture: %v: %s", err, output)
	}
	_, _, contract, run, attempt, grant := newRecords(t, "run-1")
	if err := state.NewStore(root).SaveInitialWork(context.Background(), contract, run, attempt, grant); err == nil {
		t.Fatal("Store accepted a Junction as its state root")
	}
}
