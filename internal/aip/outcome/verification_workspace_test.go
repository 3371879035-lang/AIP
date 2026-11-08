package outcome_test

import (
	"os"
	"path/filepath"
	"reflect"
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
	for _, location := range []string{"candidate", "workspace", "candidate_child", "candidate_parent", "source", "source_child", "source_parent"} {
		t.Run(location, func(t *testing.T) {
			request := inspectionRequest(t)
			root := request.Run.CandidateWorkspaceRoot()
			switch location {
			case "workspace":
				root = request.Candidate.WorkspacePath()
			case "candidate_child":
				root = filepath.Join(root, "inspection")
			case "candidate_parent":
				root = filepath.Dir(root)
			case "source":
				root = request.Candidate.SourcePath()
			case "source_child":
				root = filepath.Join(request.Candidate.SourcePath(), "inspection")
			case "source_parent":
				root = filepath.Dir(request.Candidate.SourcePath())
			}
			factory, err := outcome.NewVerificationWorkspaceFactory(root)
			if err != nil {
				t.Fatal(err)
			}
			before, err := filepath.Glob(filepath.Join(root, "*"))
			if err != nil {
				t.Fatal(err)
			}
			if workspace, err := factory.Create(request); err == nil || workspace != nil {
				t.Fatalf("verification root overlapped protected tree: %v, %v", workspace, err)
			}
			after, err := filepath.Glob(filepath.Join(root, "*"))
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatalf("overlap rejection changed destination entries: %v, %v", after, err)
			}
		})
	}
}

func TestVerificationWorkspaceRetainsRequestAndCandidateValidation(t *testing.T) {
	for _, fault := range []string{"contract", "authority", "attempt", "candidate", "candidate_bytes", "reference_input"} {
		t.Run(fault, func(t *testing.T) {
			inputPath := filepath.Join(t.TempDir(), "reference.txt")
			if err := os.WriteFile(inputPath, []byte("reference"), 0o600); err != nil {
				t.Fatal(err)
			}
			inputs, err := work.RegisterInputs([]work.InputSpec{{Path: inputPath}})
			if err != nil {
				t.Fatal(err)
			}
			r := inspectionRequestWithInputs(t, inputs)
			other := inspectionRequest(t)
			switch fault {
			case "contract":
				r.Contract = other.Contract
			case "authority":
				r.Authority = other.Authority
			case "attempt":
				r.Attempt = other.Attempt
			case "candidate":
				r.Candidate = other.Candidate
			case "candidate_bytes":
				err = os.WriteFile(filepath.Join(r.Candidate.WorkspacePath(), "result.txt"), []byte("changed"), 0o600)
			case "reference_input":
				err = os.WriteFile(inputPath, []byte("changed"), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			factory, err := outcome.NewVerificationWorkspaceFactory(root)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Validate(); err == nil {
				t.Fatal("invalid fixture passed standalone validation")
			}
			if workspace, err := factory.Create(r); err == nil || workspace != nil {
				t.Fatalf("invalid request produced verification workspace: %v, %v", workspace, err)
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 0 {
				t.Fatalf("rejected request left a copy: %v, %v", entries, err)
			}
		})
	}
}
