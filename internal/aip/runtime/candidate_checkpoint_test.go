package runtime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

type stagedPatchWorker struct{}

func (stagedPatchWorker) Execute(_ context.Context, request WorkerRequest) (WorkerResult, error) {
	switch request.Attempt {
	case 1:
		return WorkerResult{Patch: []byte("--- a/app.txt\n+++ b/app.txt\n@@ -1 +1 @@\n-bad\n+partial\n"), SessionID: "worker-1", CallID: "call-1"}, nil
	case 2:
		// This patch only applies when the first candidate is restored. If the
		// Harness resets to the original baseline, git apply rejects it.
		return WorkerResult{Patch: []byte("--- a/app.txt\n+++ b/app.txt\n@@ -1 +1 @@\n-partial\n+good\n"), SessionID: "worker-2", CallID: "call-2"}, nil
	default:
		return WorkerResult{}, nil
	}
}

func TestExecuteRestoresCumulativeCandidateBeforeRepair(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{
		Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256,
		WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
	}
	program := frozenTestProgram()
	program.FailurePolicy.MaxRepairRounds = 1
	result, err := Execute(context.Background(), ExecutionRequest{
		Program: program, Scope: scope, Workspace: workspace, Worker: stagedPatchWorker{},
		Commands:    []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
		CheckerMode: CheckerModeMechanicalSkip,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.State != contract.StateReady || len(result.Attempts) != 2 || len(result.CandidateCheckpoints) != 2 {
		t.Fatalf("repair did not retain its candidate checkpoint: %+v", result)
	}
	if result.BuilderAttemptLedger.Limit != 2 || len(result.BuilderAttemptLedger.Reservations) != 2 {
		t.Fatalf("attempt ledger = %+v", result.BuilderAttemptLedger)
	}
	data, err := os.ReadFile(filepath.Join(workspace.Root, "app.txt"))
	if err != nil || string(data) != "good\n" {
		t.Fatalf("final cumulative candidate = %q, err=%v", data, err)
	}
}

func TestTargetLifecycleDistinguishesExpectedCreateFromRegression(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{CreatePaths: []string{"feature.txt"}, WritePaths: []string{"app.txt"}}
	baseline, err := buildTargetLifecycle(workspace.Root, scope)
	if err != nil {
		t.Fatal(err)
	}
	if baseline[1].BaselineStatus != graph.TargetExpectedAbsentAtBaseline {
		t.Fatalf("new feature baseline was treated as a regression: %+v", baseline)
	}
	states, err := updateTargetLifecycle(workspace.Root, baseline, graph.NewCandidateCheckpointStore())
	if err != nil {
		t.Fatal(err)
	}
	if states[1].CurrentStatus != graph.TargetCreationMissingAfterBuilder {
		t.Fatalf("missing new feature lifecycle = %+v", states)
	}
	if err := os.WriteFile(filepath.Join(workspace.Root, "feature.txt"), []byte("created\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	states, err = updateTargetLifecycle(workspace.Root, baseline, graph.NewCandidateCheckpointStore())
	if err != nil || states[1].CurrentStatus != graph.TargetCandidatePresent {
		t.Fatalf("created target lifecycle = %+v, err=%v", states, err)
	}
	if err := os.Remove(filepath.Join(workspace.Root, "feature.txt")); err != nil {
		t.Fatal(err)
	}
	checkpoints := graph.NewCandidateCheckpointStore()
	checkpoints.Save(graph.CandidateCheckpoint{TargetLifecycle: states})
	states, err = updateTargetLifecycle(workspace.Root, baseline, checkpoints)
	if err != nil || states[1].CurrentStatus != graph.TargetCandidateDisappeared {
		t.Fatalf("disappeared target lifecycle = %+v, err=%v", states, err)
	}
}
