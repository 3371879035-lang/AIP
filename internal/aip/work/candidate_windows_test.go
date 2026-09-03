//go:build windows

package work_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/work"
)

func TestCandidateFactoryRejectsWindowsJunctionParent(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	stateRoot := filepath.Join(root, "state")
	outside := filepath.Join(root, "outside")
	for _, path := range []string{source, stateRoot, outside} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(stateRoot, "candidates")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Skipf("cannot create Junction fixture: %v: %s", err, output)
	}
	_, run, attempt := newRunningAttemptAt(t, "run-1", stateRoot)
	if _, err := work.NewCandidateFactory().Create(run, attempt, source); err == nil {
		t.Fatal("CandidateFactory followed a Windows Junction outside its state root")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("CandidateFactory wrote through a Junction: %v", entries)
	}
}

func TestCandidateFactoryRejectsWindowsJunctionRoots(t *testing.T) {
	root := t.TempDir()
	sourceTarget := filepath.Join(root, "source-target")
	stateTarget := filepath.Join(root, "state-target")
	for _, path := range []string{sourceTarget, stateTarget} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sourceLink := filepath.Join(root, "source-link")
	stateLink := filepath.Join(root, "state-link")
	for link, target := range map[string]string{sourceLink: sourceTarget, stateLink: stateTarget} {
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Skipf("cannot create Junction fixture: %v: %s", err, output)
		}
	}
	_, run, attempt := newRunningAttemptAt(t, "run-1", stateTarget)
	if _, err := work.NewCandidateFactory().Create(run, attempt, sourceLink); err == nil {
		t.Fatal("CandidateFactory accepted a Junction as its source root")
	}
	_, linkedRun, linkedAttempt := newRunningAttemptAt(t, "run-2", stateLink)
	if _, err := work.NewCandidateFactory().Create(linkedRun, linkedAttempt, sourceTarget); err == nil {
		t.Fatal("CandidateFactory accepted a Junction as its state root")
	}
}
