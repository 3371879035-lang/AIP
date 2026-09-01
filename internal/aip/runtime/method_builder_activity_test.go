package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

type recordingMethodWorker struct {
	requests []WorkerRequest
}

func (w *recordingMethodWorker) Execute(_ context.Context, request WorkerRequest) (WorkerResult, error) {
	w.requests = append(w.requests, request)
	if request.WorkPackage == nil {
		return WorkerResult{}, errors.New("missing method work package")
	}
	switch request.WorkPackage.ID {
	case "create-helper":
		if err := os.WriteFile(filepath.Join(request.WorkspaceRoot, "helper.txt"), []byte("ready\n"), 0o644); err != nil {
			return WorkerResult{}, err
		}
	case "finish-app":
		if _, err := os.Stat(filepath.Join(request.WorkspaceRoot, "helper.txt")); err != nil {
			return WorkerResult{}, fmt.Errorf("previous package candidate missing: %w", err)
		}
		if err := os.WriteFile(filepath.Join(request.WorkspaceRoot, "app.txt"), []byte("good\n"), 0o644); err != nil {
			return WorkerResult{}, err
		}
	default:
		return WorkerResult{}, fmt.Errorf("unexpected package %q", request.WorkPackage.ID)
	}
	return WorkerResult{SessionID: "session-" + request.WorkPackage.ID, CallID: "call-" + request.WorkPackage.ID}, nil
}

func TestMethodBuilderPackagesShareOneCandidateAttempt(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	program := frozenTestProgram()
	program.Capabilities[0].CreatePaths = []string{"helper.txt"}
	scope := contract.ScopeProposal{
		Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root,
		SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"},
		CreatePaths: []string{"helper.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
	}
	taskView := WorkerTaskView{Version: "aip.worker-task-view/v1", ProgramID: program.ID, SemanticSHA256: "semantic-hash", GraphSHA256: "graph-hash"}
	viewForHash := taskView
	viewForHash.SHA256 = ""
	taskView.SHA256, _ = contract.SHA256(viewForHash)
	worker := &recordingMethodWorker{}
	authority := contract.AuthorityEnvelope{
		ProjectRoot: workspace.Root,
		Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal,
			contract.AuthorityDiscloseModel,
			contract.AuthorityWriteWorkspace,
		},
		ReadRoots: []string{"."}, WriteRoots: []string{"."}, CreateRoots: []string{"."},
	}
	authorizeAction := func(context.Context, contract.ScopeRiskFacts) (bool, error) { return true, nil }
	runner := NewActivityRunner(ExecutionRequest{
		Brief: contract.IdeaBrief{IntentSummary: "create helper then finish app"}, Program: program, Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
		TaskView: taskView, Worker: worker, Checker: &recordingChecker{}, CheckerSessionID: "checker", BudgetUSD: 0.10,
		AuthorityEnvelope: authority, AuthorizeAction: authorizeAction,
	})
	defer runner.Close()
	if outcome, err := runner.RunPrecheck(context.Background()); err != nil || !outcome.Passed {
		t.Fatalf("precheck outcome=%+v err=%v", outcome, err)
	}
	first := graph.WorkPackage{ID: "create-helper", Goal: "create the helper", Responsibility: graph.WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"helper.txt"}, VerificationRefs: []string{"acceptance"}}
	second := graph.WorkPackage{ID: "finish-app", Goal: "finish the app", Dependencies: []string{"create-helper"}, Responsibility: graph.WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"app.txt"}, VerificationRefs: []string{"acceptance"}}
	if outcome, err := runner.RunBuilderWorkPackage(context.Background(), first); err != nil || !outcome.Passed || outcome.Attempt != 1 {
		t.Fatalf("first package outcome=%+v err=%v", outcome, err)
	}
	if outcome, err := runner.RunBuilderWorkPackage(context.Background(), second); err != nil || !outcome.Passed || outcome.Attempt != 1 {
		t.Fatalf("second package outcome=%+v err=%v", outcome, err)
	}
	if outcome, err := runner.FinalizeBuilderAttempt(context.Background()); err != nil || !outcome.Passed || outcome.Attempt != 1 {
		t.Fatalf("finalize outcome=%+v err=%v", outcome, err)
	}
	if len(worker.requests) != 2 || worker.requests[0].WorkPackage.ID != first.ID || worker.requests[1].WorkPackage.ID != second.ID {
		t.Fatalf("method package calls = %+v", worker.requests)
	}
	for _, request := range worker.requests {
		if request.AuthorityEnvelope.ProjectRoot != workspace.Root || request.AuthorizeAction == nil {
			t.Fatalf("method package bypassed AIP Authority: %+v", request.AuthorityEnvelope)
		}
	}
	if got := runner.request.AttemptLedger.Snapshot(); len(got.Reservations) != 1 {
		t.Fatalf("method packages consumed %d Builder attempts: %+v", len(got.Reservations), got)
	}
	checkpoint, ok := runner.request.CandidateStore.Current()
	if !ok || checkpoint.Attempt != 1 || len(checkpoint.ChangedPaths) != 2 {
		t.Fatalf("cumulative candidate checkpoint = %+v, ok=%t", checkpoint, ok)
	}
	if outcome, err := runner.VerifyAttempt(context.Background()); err != nil || !outcome.Passed {
		t.Fatalf("verify outcome=%+v err=%v", outcome, err)
	}
}

func TestMethodBuilderPackagesResumeFromCommittedCandidate(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	program := frozenTestProgram()
	program.Capabilities[0].CreatePaths = []string{"helper.txt"}
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, CreatePaths: []string{"helper.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	taskView := WorkerTaskView{Version: "aip.worker-task-view/v1", ProgramID: program.ID, SemanticSHA256: "semantic-hash", GraphSHA256: "graph-hash"}
	viewForHash := taskView
	taskView.SHA256, _ = contract.SHA256(viewForHash)
	worker := &recordingMethodWorker{}
	request := ExecutionRequest{Brief: contract.IdeaBrief{IntentSummary: "resume method packages"}, Program: program, Scope: scope, Workspace: workspace, Commands: []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}}, TaskView: taskView, Worker: worker, Checker: &recordingChecker{}, CheckerSessionID: "checker", BudgetUSD: 0.10}
	runner := NewActivityRunner(request)
	if _, err := runner.RunPrecheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := graph.WorkPackage{ID: "create-helper", Goal: "create the helper", Responsibility: graph.WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"helper.txt"}, VerificationRefs: []string{"acceptance"}}
	second := graph.WorkPackage{ID: "finish-app", Goal: "finish the app", Dependencies: []string{"create-helper"}, Responsibility: graph.WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"app.txt"}, VerificationRefs: []string{"acceptance"}}
	if _, err := runner.RunBuilderWorkPackage(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	snapshot := runner.Snapshot()
	checkpoint, ok := runner.request.CandidateStore.Current()
	if !ok {
		t.Fatal("method package did not create a checkpoint")
	}
	request.AttemptLedger = graph.NewBuilderAttemptLedgerFromSnapshot(runner.request.AttemptLedger.Snapshot())
	request.CandidateStore = graph.NewCandidateCheckpointStoreFromSnapshot(&checkpoint)
	restored, err := RestoreActivityRunner(request, snapshot, checkpoint.CumulativePatch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restored.RunBuilderWorkPackage(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.FinalizeBuilderAttempt(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(worker.requests) != 2 || worker.requests[0].WorkPackage.ID != first.ID || worker.requests[1].WorkPackage.ID != second.ID {
		t.Fatalf("resume reran or skipped a package: %+v", worker.requests)
	}
	if got := restored.request.AttemptLedger.Snapshot(); len(got.Reservations) != 1 {
		t.Fatalf("resume changed Builder attempt count: %+v", got)
	}
}
