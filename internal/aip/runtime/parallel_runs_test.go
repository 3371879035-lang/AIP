package runtime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/contract"
)

type gatedEditingWorker struct {
	label   string
	entered chan<- string
	release <-chan struct{}
}

func (w gatedEditingWorker) Execute(ctx context.Context, request WorkerRequest) (WorkerResult, error) {
	select {
	case w.entered <- w.label:
	case <-ctx.Done():
		return WorkerResult{}, ctx.Err()
	}
	select {
	case <-w.release:
	case <-ctx.Done():
		return WorkerResult{}, ctx.Err()
	}
	err := os.WriteFile(filepath.Join(request.WorkspaceRoot, "app.txt"), []byte("good\n"), 0o644)
	return WorkerResult{SessionID: "worker-" + w.label, CallID: "call-" + w.label}, err
}

func TestIndependentRunsEnterWorkersConcurrentlyInIsolatedWorkspaces(t *testing.T) {
	source := makeSourceRepo(t)
	workspaceA, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "run-a"))
	if err != nil {
		t.Fatal(err)
	}
	workspaceB, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "run-b"))
	if err != nil {
		t.Fatal(err)
	}

	program := frozenTestProgram()
	taskView := WorkerTaskView{
		Version: "aip.worker-task-view/v1", ProgramID: program.ID,
		SemanticSHA256: "semantic-hash", GraphSHA256: "graph-hash",
	}
	viewForHash := taskView
	viewForHash.SHA256 = ""
	taskView.SHA256, _ = contract.SHA256(viewForHash)
	entered := make(chan string, 2)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()

	newRunner := func(label string, workspace Workspace) *ActivityRunner {
		scope := contract.ScopeProposal{
			Version: contract.Version, ID: "scope-" + label, ProjectRoot: workspace.Root,
			SnapshotSHA256: workspace.SourceSnapshot.SHA256,
			WritePaths:     []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
		}
		return NewActivityRunner(ExecutionRequest{
			Brief:   contract.IdeaBrief{IntentSummary: "make app good"},
			Program: program, Scope: scope, Workspace: workspace, TaskView: taskView,
			Commands: []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
			Worker:   gatedEditingWorker{label: label, entered: entered, release: release},
			Checker:  &recordingChecker{}, CheckerSessionID: "checker-" + label, BudgetUSD: 0.10,
		})
	}

	runnerA := newRunner("a", workspaceA)
	runnerB := newRunner("b", workspaceB)
	defer runnerA.Close()
	defer runnerB.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for label, runner := range map[string]*ActivityRunner{"a": runnerA, "b": runnerB} {
		if outcome, err := runner.RunPrecheck(ctx); err != nil || !outcome.Passed {
			t.Fatalf("run %s precheck outcome=%+v err=%v", label, outcome, err)
		}
	}

	type builderResult struct {
		label   string
		outcome PhaseOutcome
		err     error
	}
	results := make(chan builderResult, 2)
	go func() {
		outcome, runErr := runnerA.RunBuilderAttempt(ctx)
		results <- builderResult{label: "a", outcome: outcome, err: runErr}
	}()
	go func() {
		outcome, runErr := runnerB.RunBuilderAttempt(ctx)
		results <- builderResult{label: "b", outcome: outcome, err: runErr}
	}()

	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case label := <-entered:
			seen[label] = true
		case <-ctx.Done():
			t.Fatalf("independent Runs did not enter both Workers concurrently: entered=%v err=%v", seen, ctx.Err())
		}
	}
	close(release)
	for range 2 {
		result := <-results
		if result.err != nil || !result.outcome.Passed {
			t.Fatalf("run %s builder outcome=%+v err=%v", result.label, result.outcome, result.err)
		}
	}

	if data, err := os.ReadFile(filepath.Join(source, "app.txt")); err != nil || string(data) != "bad\n" {
		t.Fatalf("parallel candidate work modified the shared source: data=%q err=%v", data, err)
	}
	for label, root := range map[string]string{"a": workspaceA.Root, "b": workspaceB.Root} {
		if data, err := os.ReadFile(filepath.Join(root, "app.txt")); err != nil || string(data) != "good\n" {
			t.Fatalf("run %s isolated candidate data=%q err=%v", label, data, err)
		}
	}
}
