package outcome_test

import (
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

func TestVerificationWorkspaceIsDisposableAndDoesNotChangeCandidate(t *testing.T) {
	request := inspectionRequest(t)
	factory, err := outcome.NewVerificationWorkspaceFactory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := factory.Create(request)
	if err != nil {
		t.Fatal(err)
	}
	if workspace.Path() == request.Candidate.WorkspacePath() {
		t.Fatal("verification reused the sealed candidate workspace")
	}
	if err := os.WriteFile(filepath.Join(workspace.Path(), "result.txt"), []byte("verification mutation"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(request.Candidate.WorkspacePath(), "result.txt"))
	if err != nil || string(data) != "candidate" {
		t.Fatalf("sealed candidate changed: %q %v", data, err)
	}
	if err := work.ValidateSealedCandidate(request.Run, request.Attempt, request.Candidate); err != nil {
		t.Fatal(err)
	}
	path := workspace.Path()
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}
	if err := workspace.Close(); err != nil {
		t.Fatalf("cleanup is not idempotent: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("verification copy remains after cleanup: %v", err)
	}
}

func TestVerificationWorkspaceRejectsCandidateRootOverlap(t *testing.T) {
	request := inspectionRequest(t)
	factory, err := outcome.NewVerificationWorkspaceFactory(request.Run.CandidateWorkspaceRoot())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := factory.Create(request); err == nil {
		t.Fatal("verification root overlapped candidate state")
	}
}
