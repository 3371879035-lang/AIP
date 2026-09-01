package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	"reasonix/internal/sandbox"
)

func TestPrepareIsolatedWorkspaceEnablesLongPathsOnWindows(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "sample.py"), []byte("pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	value, err := gitOutput(workspace.Root, "config", "--get", "core.longpaths")
	if runtime.GOOS == "windows" {
		if err != nil || strings.TrimSpace(value) != "true" {
			t.Fatalf("core.longpaths = %q, err=%v", value, err)
		}
		return
	}
	if err == nil && strings.TrimSpace(value) == "true" {
		t.Fatal("core.longpaths should be Windows-only")
	}
}

func makeSourceRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.txt"), []byte("bad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "test.ps1"), []byte("if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTest(t, root, "init", "-q")
	gitTest(t, root, "config", "user.email", "test@invalid")
	gitTest(t, root, "config", "user.name", "Test")
	gitTest(t, root, "add", ".")
	gitTest(t, root, "commit", "-qm", "baseline")
	return root
}

func TestWindowsInfrastructureExitCodeClassification(t *testing.T) {
	tests := []struct {
		name string
		code int
		want bool
	}{
		{name: "access denied ntstatus", code: 3221225506, want: true},
		{name: "signed access denied ntstatus", code: -1073741790, want: true},
		{name: "ordinary test failure", code: 1, want: false},
		{name: "success", code: 0, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isWindowsInfrastructureExitCode(tt.code); got != tt.want {
				t.Fatalf("isWindowsInfrastructureExitCode(%d) = %t, want %t", tt.code, got, tt.want)
			}
		})
	}
}

func gitTest(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, output)
	}
}

func TestPrepareWorkspaceCopiesDirtyStateWithoutMovingSource(t *testing.T) {
	source := makeSourceRepo(t)
	if err := os.WriteFile(filepath.Join(source, "untracked.txt"), []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "isolated")
	workspace, err := PrepareIsolatedWorkspace(source, dest)
	if err != nil {
		t.Fatal(err)
	}
	if workspace.SourceSnapshot.SHA256 == "" || workspace.BaselineCommit == "" {
		t.Fatalf("workspace evidence missing: %+v", workspace)
	}
	if _, err := os.Stat(filepath.Join(dest, "untracked.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(source, "untracked.txt")); err != nil {
		t.Fatal("source untracked file was moved or removed")
	}
}

func TestPrepareRestrictedWorkspaceCopiesOnlyDeclaredReferences(t *testing.T) {
	source := makeSourceRepo(t)
	if err := os.WriteFile(filepath.Join(source, "private.txt"), []byte("must not be copied\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace, err := PrepareRestrictedIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"), []string{"app.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(workspace.SourceSnapshot.Files) != 1 || workspace.SourceSnapshot.Files[0].Path != "app.txt" {
		t.Fatalf("restricted snapshot = %#v", workspace.SourceSnapshot.Files)
	}
	if _, err := os.Stat(filepath.Join(workspace.Root, "app.txt")); err != nil {
		t.Fatalf("declared reference was not copied: %v", err)
	}
	for _, forbidden := range []string{"test.ps1", "private.txt"} {
		if _, err := os.Stat(filepath.Join(workspace.Root, forbidden)); !os.IsNotExist(err) {
			t.Fatalf("undeclared reference %q was copied, err=%v", forbidden, err)
		}
	}
	if _, err := os.Stat(filepath.Join(source, "private.txt")); err != nil {
		t.Fatal("source private file was changed")
	}
	hooks, err := os.ReadDir(filepath.Join(workspace.Root, ".git", "hooks"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(hooks) != 0 {
		t.Fatalf("isolated Git repository copied unnecessary template hooks: %v", hooks)
	}
}

func TestPrepareEmptyRestrictedWorkspaceCopiesNoSourceFiles(t *testing.T) {
	source := makeSourceRepo(t)
	if err := os.WriteFile(filepath.Join(source, "private.txt"), []byte("must not be copied\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace, err := PrepareEmptyRestrictedIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	if workspace.SourceSnapshot.SHA256 == "" || workspace.BaselineCommit == "" || len(workspace.SourceSnapshot.Files) != 0 {
		t.Fatalf("create-only workspace baseline = %#v", workspace)
	}
	for _, forbidden := range []string{"app.txt", "test.ps1", "private.txt"} {
		if _, err := os.Stat(filepath.Join(workspace.Root, forbidden)); !os.IsNotExist(err) {
			t.Fatalf("source file %q was copied into a create-only workspace, err=%v", forbidden, err)
		}
	}
	if status, err := gitOutput(workspace.Root, "status", "--porcelain=v1"); err != nil || strings.TrimSpace(status) != "" {
		t.Fatalf("create-only workspace is not clean: status=%q err=%v", status, err)
	}
}

func TestPrepareReusableRestrictedWorkspaceReopensOnlyDeclaredSnapshot(t *testing.T) {
	source := makeSourceRepo(t)
	if err := os.WriteFile(filepath.Join(source, "unrelated.txt"), []byte("outside the contract\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "restricted-preflight")
	first, err := PrepareReusableRestrictedIsolatedWorkspace(source, destination, []string{"app.txt"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := PrepareReusableRestrictedIsolatedWorkspace(source, destination, []string{"app.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if first.SourceSnapshot.SHA256 != second.SourceSnapshot.SHA256 || first.BaselineCommit != second.BaselineCommit {
		t.Fatalf("restricted reusable workspace changed evidence: first=%+v second=%+v", first, second)
	}
}

func TestPrepareReusableIsolatedWorkspaceReopensMatchingCleanSnapshot(t *testing.T) {
	source := makeSourceRepo(t)
	dest := filepath.Join(t.TempDir(), "preflight")
	first, err := PrepareReusableIsolatedWorkspace(source, dest)
	if err != nil {
		t.Fatal(err)
	}
	second, err := PrepareReusableIsolatedWorkspace(source, dest)
	if err != nil {
		t.Fatal(err)
	}
	if first.BaselineCommit != second.BaselineCommit || first.SourceSnapshot.SHA256 != second.SourceSnapshot.SHA256 {
		t.Fatalf("reopened workspace changed evidence: first=%+v second=%+v", first, second)
	}
}

func TestPrepareReusableIsolatedWorkspaceRejectsChangedSource(t *testing.T) {
	source := makeSourceRepo(t)
	dest := filepath.Join(t.TempDir(), "preflight")
	if _, err := PrepareReusableIsolatedWorkspace(source, dest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "app.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareReusableIsolatedWorkspace(source, dest); err == nil || !strings.Contains(err.Error(), "snapshot mismatch") {
		t.Fatalf("expected source snapshot mismatch, got %v", err)
	}
}

func TestPrepareReusableIsolatedWorkspaceRejectsNonAIPDirectory(t *testing.T) {
	source := makeSourceRepo(t)
	dest := filepath.Join(t.TempDir(), "not-an-isolation")
	if err := os.MkdirAll(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareReusableIsolatedWorkspace(source, dest); err == nil || !strings.Contains(err.Error(), "not an AIP git isolation") {
		t.Fatalf("expected isolation rejection, got %v", err)
	}
}

func TestWorkspaceApplyPatchRecountsHunkHeaderWithoutChangingContent(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	patch := []byte("--- a/app.txt\n+++ b/app.txt\n@@ -1,1 +1,9 @@\n-bad\n+good")
	if err := workspace.ApplyPatch(patch); err != nil {
		t.Fatalf("mechanically recountable patch was rejected: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(workspace.Root, "app.txt"))
	if err != nil || strings.TrimSpace(string(data)) != "good" {
		t.Fatalf("recount changed patch meaning: data=%q err=%v", data, err)
	}
}

type editingWorker struct {
	path    string
	content string
}

type noChangeWorker struct{}

func (noChangeWorker) Execute(_ context.Context, _ WorkerRequest) (WorkerResult, error) {
	return WorkerResult{SessionID: "worker-no-change", CallID: "call-no-change"}, nil
}

type runtimeArtifactWorker struct {
	editingWorker
}

func (w runtimeArtifactWorker) Execute(ctx context.Context, request WorkerRequest) (WorkerResult, error) {
	result, err := w.editingWorker.Execute(ctx, request)
	if err != nil {
		return result, err
	}
	cacheDir := filepath.Join(request.WorkspaceRoot, "__pycache__")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return result, err
	}
	err = os.WriteFile(filepath.Join(cacheDir, "app.cpython-314.pyc"), []byte("bytecode"), 0o600)
	return result, err
}

func TestWorkspaceResetRemovesIgnoredHarnessArtifacts(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	ignoredDir := filepath.Join(workspace.Root, "__pycache__")
	if err := os.MkdirAll(ignoredDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ignored := filepath.Join(ignoredDir, "module.cpython-314.pyc")
	if err := os.WriteFile(ignored, []byte("harness artifact"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.Reset(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ignored); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ignored Harness artifact survived attempt reset: %v", err)
	}
}

func TestWorkspaceRemovesOnlyKnownWorkerRuntimeArtifacts(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(workspace.Root, "pkg", "__pycache__")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pyc := filepath.Join(cacheDir, "module.cpython-314.pyc")
	for path, content := range map[string]string{
		pyc:                                 "bytecode",
		filepath.Join(cacheDir, "keep.txt"): "not bytecode",
		filepath.Join(workspace.Root, "other.pyc"): "not in pycache",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := workspace.RemoveKnownRuntimeArtifacts()
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0] != "pkg/__pycache__/module.cpython-314.pyc" {
		t.Fatalf("removed artifacts = %#v", removed)
	}
	if _, err := os.Stat(pyc); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Python bytecode survived cleanup: %v", err)
	}
	for _, path := range []string{filepath.Join(cacheDir, "keep.txt"), filepath.Join(workspace.Root, "other.pyc")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("non-runtime artifact was removed: %s: %v", path, err)
		}
	}
}

func (w editingWorker) Execute(_ context.Context, request WorkerRequest) (WorkerResult, error) {
	err := os.WriteFile(filepath.Join(request.WorkspaceRoot, w.path), []byte(w.content), 0o644)
	return WorkerResult{SessionID: "worker", CallID: "call"}, err
}

type failingWorker struct{ err error }

func (w failingWorker) Execute(_ context.Context, _ WorkerRequest) (WorkerResult, error) {
	return WorkerResult{SessionID: "worker-failed", CallID: "call-failed"}, w.err
}

type frozenAwareWorker struct{ mutateTest bool }

func (w frozenAwareWorker) Execute(_ context.Context, request WorkerRequest) (WorkerResult, error) {
	testPath := filepath.Join(request.WorkspaceRoot, "test.ps1")
	data, err := os.ReadFile(testPath)
	if err != nil {
		return WorkerResult{}, err
	}
	if !strings.Contains(string(data), "AIP-FROZEN-ACCEPTANCE") {
		return WorkerResult{}, errors.New("frozen acceptance test was not restored before worker execution")
	}
	if w.mutateTest {
		err = os.WriteFile(testPath, []byte("# worker changed the oracle\nexit 0\n"), 0o644)
	} else {
		err = os.WriteFile(filepath.Join(request.WorkspaceRoot, "app.txt"), []byte("good\n"), 0o644)
	}
	return WorkerResult{SessionID: "worker", CallID: "call"}, err
}

type passChecker struct{}

func (passChecker) Review(_ context.Context, input checker.Input) (contract.CheckReview, error) {
	result := contract.CheckResult{Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID, Phase: input.Phase, Verdict: "pass"}
	return contract.CheckReview{Result: result, ActualSessionID: input.CheckerSessionID}, nil
}

type humanReviewPostchecker struct{}

func (humanReviewPostchecker) Review(_ context.Context, input checker.Input) (contract.CheckReview, error) {
	result := contract.CheckResult{
		Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID, Phase: input.Phase,
		Verdict: "needs_human_review", Findings: []contract.CheckFinding{{
			ID: "missing-evidence", Severity: "warning", Summary: "training smoke was not executed", Reproducible: true,
		}},
	}
	return contract.CheckReview{Result: result, ActualSessionID: input.CheckerSessionID}, nil
}

type recordingChecker struct{ inputs []checker.Input }

func (c *recordingChecker) Review(_ context.Context, input checker.Input) (contract.CheckReview, error) {
	c.inputs = append(c.inputs, input)
	result := contract.CheckResult{Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID, Phase: input.Phase, Verdict: "pass"}
	return contract.CheckReview{Result: result, ActualSessionID: input.CheckerSessionID}, nil
}

type fixedBudget struct{ status contract.BudgetStatus }

func (b fixedBudget) Status() contract.BudgetStatus { return b.status }

func TestUpdateBudgetEvidenceDoesNotLabelCNYAsUSD(t *testing.T) {
	result := ExecutionResult{SpentUSD: 9.99}
	updateBudgetEvidence(&result, fixedBudget{status: contract.BudgetStatus{Spent: contract.Money{Amount: 0.04, Currency: "CNY"}}})
	if result.SpentUSD != 0 || result.Spent.Amount != 0.04 || result.Spent.Currency != "CNY" {
		t.Fatalf("native budget evidence mislabeled currency: %+v", result)
	}
}

type blockingPrecheck struct{}

type invalidVerifier struct{}

func (invalidVerifier) Prepare(context.Context, VerifierInput) (VerifierResult, error) {
	return VerifierResult{Plan: contract.AcceptancePlan{IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure}}, nil
}

type validVerifier struct{}

func (validVerifier) Prepare(context.Context, VerifierInput) (VerifierResult, error) {
	return VerifierResult{Plan: contract.AcceptancePlan{IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure, CommandID: "test", Frozen: true, Cases: []contract.BehaviorCase{{ID: "positive", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorPositive, Given: "input", When: "call", Then: "output"}, {ID: "boundary", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "call", Then: "safe"}}}}, nil
}

func TestExecuteStopsBeforeWorkerWhenVerifierDoesNotFreezeAcceptance(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	program := contract.Program{Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "change app", Requirements: []contract.Requirement{{ID: "req-001", Description: "app changes"}}, Capabilities: []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}}}, Tasks: deterministicTasks([]string{"req-001"}, "cap"), Assertions: []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "command", CommandID: "test", Description: "test"}}, FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 1, StopOnRepeat: true, StopOnScope: true, StopOnBudget: true}}
	result, err := Execute(context.Background(), ExecutionRequest{Program: program, Scope: scope, Workspace: workspace, Commands: []CommandSpec{{ID: "test", Command: "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command \"exit 0\"", EnforceSandbox: false}}, Worker: editingWorker{path: "app.txt", content: "must-not-run\n"}, Verifier: invalidVerifier{}, BudgetUSD: 0.10})
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "acceptance-not-frozen" || len(result.Attempts) != 0 {
		t.Fatalf("verifier boundary result = %+v", result)
	}
}

func TestExecuteRequiresCriticForComplexTasks(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	program := contract.Program{Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "change app", Requirements: []contract.Requirement{{ID: "req-001", Description: "app changes"}}, Capabilities: []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}}}, Tasks: deterministicTasks([]string{"req-001"}, "cap"), Assertions: []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "command", CommandID: "test", Description: "test"}}, FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 1, StopOnRepeat: true, StopOnScope: true, StopOnBudget: true}}
	result, err := Execute(context.Background(), ExecutionRequest{Program: program, Scope: scope, Workspace: workspace, Commands: []CommandSpec{{ID: "test", Command: "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command \"exit 0\""}}, Worker: editingWorker{path: "app.txt", content: "must-not-run\n"}, Verifier: validVerifier{}, Complexity: contract.ComplexityComplex, BudgetUSD: 0.10})
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "critic-required" || len(result.Attempts) != 0 {
		t.Fatalf("critic boundary result = %+v", result)
	}
}

func TestExecuteAllowsDeferredAcceptanceCriticWhenOutcomeReviewIsRequired(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	program := contract.Program{Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "change app", Requirements: []contract.Requirement{{ID: "req-001", Description: "app changes"}}, Capabilities: []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}}}, Tasks: deterministicTasks([]string{"req-001"}, "cap"), Assertions: []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "command", CommandID: "test", Description: "test"}}, FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 1, StopOnRepeat: true, StopOnScope: true, StopOnBudget: true}}
	result, err := Execute(context.Background(), ExecutionRequest{
		Program: program, Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "test", Command: "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command \"exit 0\"", EnforceSandbox: false}},
		Worker:   editingWorker{path: "app.txt", content: "changed\n"}, Verifier: validVerifier{},
		Complexity: contract.ComplexityComplex, AcceptanceCriticDeferred: true,
		OutcomeReviewRequired: true, BudgetUSD: 0.10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason == "critic-required" || len(result.Attempts) == 0 {
		t.Fatalf("deferred A3 acceptance critic did not reach bounded execution: %+v", result)
	}
}

func TestVerifierTestPatchIsRestrictedToTrustedPaths(t *testing.T) {
	paths, err := patchPaths([]byte("--- a/tests/test_app.py\n+++ b/tests/test_app.py\n@@\n+assert True\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || !allPathsWithin(paths, []string{"tests/test_app.py"}) {
		t.Fatalf("trusted test patch paths = %v", paths)
	}
	if allPathsWithin(paths, []string{"app.py"}) {
		t.Fatal("test patch escaped trusted paths")
	}
}

func (blockingPrecheck) Review(_ context.Context, input checker.Input) (contract.CheckReview, error) {
	var result contract.CheckResult
	if input.Phase == "precheck" {
		result = contract.CheckResult{Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID, Phase: input.Phase, Verdict: "needs_human_review", StopReason: "acceptance-incomplete"}
	} else {
		result = contract.CheckResult{Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID, Phase: input.Phase, Verdict: "pass"}
	}
	return contract.CheckReview{Result: result, ActualSessionID: input.CheckerSessionID}, nil
}

type mismatchedChecker struct{}

func (mismatchedChecker) Review(_ context.Context, input checker.Input) (contract.CheckReview, error) {
	result := contract.CheckResult{
		Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID,
		Phase: "postcheck", Verdict: "pass",
	}
	return contract.CheckReview{Result: result, ActualSessionID: "checker-actual"}, nil
}

func TestExecuteRunsCheckerPrecheckBeforeWorker(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, Risk: contract.ScopeLow}
	program := contract.Program{Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "change app"}
	program.Requirements = []contract.Requirement{{ID: "req-001", Description: "app changes"}}
	program.Capabilities = []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}}}
	program.Tasks = deterministicTasks([]string{"req-001"}, "cap")
	program.Assertions = []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "manual", Description: "change is reviewed"}}
	program.FailurePolicy = contract.FailurePolicy{MaxRepairRounds: 1, StopOnRepeat: true, StopOnScope: true, StopOnBudget: true}
	result, err := Execute(context.Background(), ExecutionRequest{Program: program, Scope: scope, Workspace: workspace, Worker: editingWorker{path: "app.txt", content: "should-not-run\n"}, Checker: blockingPrecheck{}, CheckerSessionID: "checker", BudgetUSD: 0.10})
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "checker-precheck-needs_human_review" || len(result.Attempts) != 0 {
		t.Fatalf("precheck result = %+v", result)
	}
	if result.NodeResults[1].Status != "blocked" {
		t.Fatalf("decide node = %+v", result.NodeResults[1])
	}
}

func TestExecuteStopsOnMismatchedCheckerResponseBoundary(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, Risk: contract.ScopeLow}
	program := contract.Program{
		Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "change app",
		Requirements:  []contract.Requirement{{ID: "req-001", Description: "app changes"}},
		Capabilities:  []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}}},
		Tasks:         deterministicTasks([]string{"req-001"}, "cap"),
		Assertions:    []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "manual", Description: "change is reviewed"}},
		FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 1},
	}
	result, err := Execute(context.Background(), ExecutionRequest{
		Program: program, Scope: scope, Workspace: workspace,
		Worker:  editingWorker{path: "app.txt", content: "should-not-run\n"},
		Checker: mismatchedChecker{}, CheckerSessionID: "checker-logical",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "checker-response-boundary-invalid" || len(result.Attempts) != 0 {
		t.Fatalf("mismatched checker response was not stopped: %+v", result)
	}
}

func testCommand() string {
	if runtime.GOOS == "windows" {
		return "powershell -NoProfile -File test.ps1"
	}
	return "test \"$(tr -d '\\r\\n' < app.txt)\" = good"
}

func TestPowerShellChildUsesProcessScopedExecutionPolicy(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell execution policy is Windows-specific")
	}
	sh := sandbox.Shell{Kind: sandbox.ShellPowerShell, Path: "powershell"}
	argv := directCommandArgs(sh, "Write-Output ok")
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command") {
		t.Fatalf("PowerShell child argv does not contain process-scoped bypass: %q", joined)
	}
	if !strings.Contains(joined, "OutputEncoding") {
		t.Fatalf("PowerShell child argv does not force UTF-8 output: %q", joined)
	}
}

func TestInfrastructureLaunchErrorExplainsPythonOverride(t *testing.T) {
	err := formatCommandInfrastructureError(
		"sandbox-unavailable",
		CommandSpec{ID: "python-unittest", Command: "python -m unittest"},
		CommandResult{Executable: `D:\python\python.exe`, ExitCode: 3221225506},
	)
	for _, want := range []string{"python-unittest", `D:\python\python.exe`, "AIP_PYTHON"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("infrastructure error %q does not contain %q", err, want)
		}
	}
}

func TestHumanPrerequisiteErrorDoesNotBlameTheInterpreter(t *testing.T) {
	err := formatCommandInfrastructureError(
		"human-prerequisite:gamecore-server-not-ready",
		CommandSpec{ID: "hok-platform-probe", Command: "python probe.py"},
		CommandResult{Executable: `D:\python\python.exe`, ExitCode: 1, Stderr: "hok gamecore connection failed: timed out"},
	)
	for _, want := range []string{"human-prerequisite:gamecore-server-not-ready", "hok-platform-probe", "local service or runtime condition"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("human prerequisite error %q does not contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "AIP_PYTHON") {
		t.Fatalf("human prerequisite error blamed the interpreter: %q", err)
	}
}

func TestVerificationStaticCommandAvoidsShell(t *testing.T) {
	sh := sandbox.Shell{Kind: sandbox.ShellPowerShell, Path: "powershell"}
	argv, err := verificationCommandArgs(sh, "go version")
	if err != nil {
		t.Fatal(err)
	}
	if len(argv) != 2 || filepath.Base(argv[0]) != executableName("go") || argv[1] != "version" {
		t.Fatalf("static verification argv = %q, want direct go invocation", argv)
	}
	wrapped, err := verificationCommandArgs(sh, "go version | Select-Object -First 1")
	if err != nil {
		t.Fatal(err)
	}
	if len(wrapped) < 2 || !strings.Contains(strings.ToLower(filepath.Base(wrapped[0])), "powershell") {
		t.Fatalf("shell verification argv = %q, want PowerShell fallback", wrapped)
	}
}

func TestVerificationCommandUsesExplicitAIPPython(t *testing.T) {
	python := filepath.Join(t.TempDir(), executableName("python"))
	if err := os.WriteFile(python, []byte("test runtime"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIP_PYTHON", python)

	argv, err := verificationCommandArgs(sandbox.Shell{Kind: sandbox.ShellPowerShell, Path: "powershell"}, "python -B -m unittest discover -v")
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Clean(argv[0]); got != filepath.Clean(python) {
		t.Fatalf("resolved python = %q, want %q", got, python)
	}
}

func TestUnsandboxedVerificationHonorsPinnedPythonOverride(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows isolated-copy execution path")
	}
	dir := t.TempDir()
	python := filepath.Join(dir, "managed-python.cmd")
	if err := os.WriteFile(python, []byte("@echo off\r\necho PINNED_PYTHON\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	result, err := runCommand(context.Background(), dir, CommandSpec{
		ID: "python-pinned", Command: "python --version", ExecutableOverride: python, EnforceSandbox: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 0 || !strings.Contains(result.Stdout, "PINNED_PYTHON") {
		t.Fatalf("unsandboxed command ignored pinned Python: %+v", result)
	}
	if filepath.Clean(result.Executable) != filepath.Clean(python) {
		t.Fatalf("recorded executable = %q, want pinned %q", result.Executable, python)
	}
}

func TestVerificationCommandRejectsInvalidExplicitAIPPython(t *testing.T) {
	t.Setenv("AIP_PYTHON", filepath.Join(t.TempDir(), "missing", executableName("python")))

	_, err := verificationCommandArgs(sandbox.Shell{Kind: sandbox.ShellPowerShell, Path: "powershell"}, "python -B -m unittest discover -v")
	if err == nil || !strings.Contains(err.Error(), "AIP_PYTHON") {
		t.Fatalf("invalid AIP_PYTHON error = %v", err)
	}
}

func TestVerificationCommandPinsWindowsBatchExecutable(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows batch invocation")
	}
	dir := t.TempDir()
	npm := filepath.Join(dir, "npm.cmd")
	if err := os.WriteFile(npm, []byte("@echo off\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	argv, err := verificationCommandArgs(sandbox.Shell{Kind: sandbox.ShellPowerShell, Path: "powershell"}, "npm test")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	if !strings.Contains(strings.ToLower(filepath.Base(argv[0])), "powershell") || !strings.Contains(joined, npm) || !strings.Contains(joined, "& '") {
		t.Fatalf("batch verification argv = %q, want pinned PowerShell invocation of %q", argv, npm)
	}
}

func TestInfrastructureStopRecognizesLocalizedCommandNotFound(t *testing.T) {
	results := []CommandResult{{
		ID: "npm-test", ExitCode: 1,
		Stderr: "无法将 npm 识别为 cmdlet\r\nFullyQualifiedErrorId : CommandNotFoundException\r\n",
	}}
	if got := commandInfrastructureStop(results); got != "verification-unavailable" {
		t.Fatalf("localized command-not-found stop = %q", got)
	}
}

func TestInfrastructureStopRecognizesHumanPrerequisitesWithoutTreatingDependenciesAsCodeFailures(t *testing.T) {
	cases := []struct {
		name   string
		result CommandResult
		want   string
	}{
		{
			name: "docker daemon is user prerequisite",
			result: CommandResult{ID: "container-smoke", Command: "docker run image", ExitCode: 1,
				Stderr: "runtime-environment-unavailable: Cannot connect to the Docker daemon at npipe:////./pipe/docker_engine. Is the docker daemon running?"},
			want: "human-prerequisite:docker-not-running",
		},
		{
			name: "gamecore service is user prerequisite",
			result: CommandResult{ID: "hok-platform-probe", Command: "python platform_probe.py", ExitCode: 1,
				Stderr: "dial tcp 127.0.0.1:23432: connection refused"},
			want: "human-prerequisite:gamecore-server-not-ready",
		},
		{
			name: "gamecore probe timeout is user prerequisite",
			result: CommandResult{ID: "hok-platform-probe", Command: "python platform_probe.py", ExitCode: 1,
				Stderr: "hok gamecore connection failed: timed out"},
			want: "human-prerequisite:gamecore-server-not-ready",
		},
		{
			name: "missing project dependency remains ordinary environment failure",
			result: CommandResult{ID: "training-smoke", Command: "python train.py", ExitCode: 1,
				Stderr: "ModuleNotFoundError: No module named 'hok.common'"},
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := commandInfrastructureStop([]CommandResult{tc.result})
			if got != tc.want {
				t.Fatalf("infrastructure stop = %q, want %q", got, tc.want)
			}
			if tc.want != "" && !IsHumanPrerequisiteStop(got) {
				t.Fatalf("human prerequisite %q was not recognized", got)
			}
		})
	}
	if !CanTransition(contract.StatePrecheck, contract.StateNeedsInput) {
		t.Fatal("precheck must be able to pause for a human prerequisite without entering Builder")
	}
}

func TestValidateExecutionCommandsRejectsContractDrift(t *testing.T) {
	program := contract.Program{
		Capabilities: []contract.Capability{{ID: "cap", CommandIDs: []string{"python-pytest"}}},
		Assertions:   []contract.Assertion{{ID: "assert", Kind: "command", CommandID: "python-pytest"}},
	}
	scope := contract.ScopeProposal{CommandIDs: []string{"python-pytest"}}
	err := ValidateExecutionCommands(program, scope, []CommandSpec{{ID: "python-unittest", Command: "python -m unittest"}})
	if err == nil || !strings.Contains(err.Error(), "command contract drift") {
		t.Fatalf("contract drift error = %v", err)
	}
}

func TestValidateExecutionCommandsAcceptsExactContract(t *testing.T) {
	program := contract.Program{
		Capabilities: []contract.Capability{{ID: "cap", CommandIDs: []string{"python-unittest"}}},
		Assertions:   []contract.Assertion{{ID: "assert", Kind: "command", CommandID: "python-unittest"}},
	}
	scope := contract.ScopeProposal{CommandIDs: []string{"python-unittest"}}
	if err := ValidateExecutionCommands(program, scope, []CommandSpec{{ID: "python-unittest", Command: "python -m unittest"}}); err != nil {
		t.Fatal(err)
	}
}

func executableName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func TestExecuteCanonicalTaskCapturesDiffAndChecksOnlyAfterVerification(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	program := contract.Program{
		Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "make app good",
		Requirements:  []contract.Requirement{{ID: "req-001", Description: "app is good"}},
		Capabilities:  []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}}},
		Tasks:         deterministicTasks([]string{"req-001"}, "cap"),
		Assertions:    []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "command", CommandID: "test", Description: "test passes"}},
		FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 2, StopOnRepeat: true, StopOnScope: true, StopOnBudget: true},
	}
	taskView := WorkerTaskView{
		Version: "aip.worker-task-view/v1", ProgramID: program.ID,
		SemanticSHA256: "semantic-hash", GraphSHA256: "graph-hash",
	}
	viewForHash := taskView
	viewForHash.SHA256 = ""
	taskView.SHA256, _ = contract.SHA256(viewForHash)
	reviewer := &recordingChecker{}
	result, err := Execute(context.Background(), ExecutionRequest{
		Brief: contract.IdeaBrief{IntentSummary: "make app good"}, Program: program, Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
		TaskView: taskView, Worker: runtimeArtifactWorker{editingWorker{path: "app.txt", content: "good\n"}}, Checker: reviewer, CheckerSessionID: "checker", BudgetUSD: 0.10,
		ArtifactsDir: filepath.Join(t.TempDir(), "artifacts"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.State != contract.StateReady || result.StopReason != "verified" || result.FinalSHA256 == "" || len(result.Attempts) != 1 || len(result.NodeResults) != 9 {
		t.Fatalf("execution result = %+v", result)
	}
	if result.NodeResults[5].Kind != "observe" || result.NodeResults[5].Status != "skipped" || result.NodeResults[8].Status != "passed" || result.Attempts[0].PatchArtifact == "" || result.Attempts[0].CommandArtifact == "" {
		t.Fatalf("node/artifact evidence missing: %+v", result)
	}
	if !slices.Equal(result.Attempts[0].RuntimeArtifacts, []string{"__pycache__/app.cpython-314.pyc"}) {
		t.Fatalf("runtime artifact receipt = %#v", result.Attempts[0].RuntimeArtifacts)
	}
	if len(reviewer.inputs) != 1 || reviewer.inputs[0].Phase != "postcheck" {
		t.Fatalf("canonical checker calls = %#v, want one postcheck after harness verification", reviewer.inputs)
	}
	for _, input := range reviewer.inputs {
		if input.Brief.IntentSummary != "make app good" {
			t.Fatalf("checker %s intent = %q, want frozen brief", input.Phase, input.Brief.IntentSummary)
		}
	}
	data, err := os.ReadFile(filepath.Join(source, "app.txt"))
	if err != nil || string(data) != "bad\n" {
		t.Fatalf("source project was modified before acceptance: %q %v", data, err)
	}
}

func TestExecuteAcceptsFrozenExistingFailureAfterWorkerFixesIt(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{
		Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root,
		SnapshotSHA256: workspace.SourceSnapshot.SHA256,
		WritePaths:     []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
	}
	program := frozenTestProgram()
	commands := []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}}
	baseline, err := RunCommands(context.Background(), workspace.Root, commands)
	if err != nil {
		t.Fatal(err)
	}
	baselineFingerprint, err := contract.SHA256(commandEvidence(baseline))
	if err != nil {
		t.Fatal(err)
	}
	plan := contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationExistingFailure,
		CommandID: "test", BaselineFingerprint: baselineFingerprint, Frozen: true,
		Cases: []contract.BehaviorCase{{
			ID: "existing-failure", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorPositive,
			Given: "the existing failing behavior", When: "the trusted command runs", Then: "the failure is fixed",
		}},
	}
	result, err := Execute(context.Background(), ExecutionRequest{
		Program: program, Scope: scope, Workspace: workspace, Commands: commands,
		Worker: editingWorker{path: "app.txt", content: "good\n"}, AcceptancePlan: &plan, CheckerMode: CheckerModeMechanicalSkip,
		FrozenBaseline: baseline,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.State != contract.StateReady || result.StopReason != "verified" {
		t.Fatalf("existing failure did not become verified after a real red-to-green transition: %+v", result)
	}
}

func TestActivityRunnerSendsHostObservedNoChangeToHarness(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{
		Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root,
		SnapshotSHA256: workspace.SourceSnapshot.SHA256,
		WritePaths:     []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
	}
	commands := []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}}
	baseline, err := RunCommands(context.Background(), workspace.Root, commands)
	if err != nil {
		t.Fatal(err)
	}
	baselineFingerprint, err := contract.SHA256(commandEvidence(baseline))
	if err != nil {
		t.Fatal(err)
	}
	plan := contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationExistingFailure,
		CommandID: "test", BaselineFingerprint: baselineFingerprint, Frozen: true,
		Cases: []contract.BehaviorCase{{
			ID: "existing-failure", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorPositive,
			Given: "the existing failing behavior", When: "the trusted command runs", Then: "the failure is fixed",
		}},
	}
	session := NewActivityRunner(ExecutionRequest{
		Program: frozenTestProgram(), Scope: scope, Workspace: workspace, Commands: commands,
		Worker: noChangeWorker{}, AcceptancePlan: &plan, CheckerMode: CheckerModeMechanicalSkip,
		FrozenBaseline: baseline,
	})
	defer session.Close()

	if outcome, err := session.RunPrecheck(context.Background()); err != nil || !outcome.Passed {
		t.Fatalf("precheck outcome=%+v err=%v", outcome, err)
	}
	build, err := session.RunBuilderAttempt(context.Background())
	if err != nil || !build.Passed || build.NeedsRepair {
		t.Fatalf("Host-observed no-change candidate bypassed Harness: outcome=%+v err=%v", build, err)
	}
	if !session.result.NoSourceChanges || session.builder.Attempt.CandidateCheckpoint == nil || len(session.builder.Attempt.ChangedPaths) != 0 {
		t.Fatalf("no-change candidate was not recorded as a Host fact: result=%+v attempt=%+v", session.result, session.builder.Attempt)
	}
	verified, err := session.VerifyAttempt(context.Background())
	if err != nil || !verified.NeedsRepair || verified.Evidence == nil || len(verified.Evidence.Commands) == 0 {
		t.Fatalf("Harness did not mechanically evaluate the unchanged candidate: outcome=%+v err=%v", verified, err)
	}
}

func TestExecuteAcceptsHostObservedNoChangeWhenFrozenAcceptanceAlreadyPasses(t *testing.T) {
	source := makeSourceRepo(t)
	if err := os.WriteFile(filepath.Join(source, "app.txt"), []byte("good\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTest(t, source, "add", "app.txt")
	gitTest(t, source, "commit", "-qm", "already-satisfied")
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{
		Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root,
		SnapshotSHA256: workspace.SourceSnapshot.SHA256,
		WritePaths:     []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
	}
	plan := contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationRegressionOnly,
		CommandID: "test", Frozen: true,
		Cases: []contract.BehaviorCase{{
			ID: "already-satisfied", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorPositive,
			Given: "the accepted project state", When: "the trusted command runs", Then: "the requirement remains satisfied",
		}},
	}
	result, err := Execute(context.Background(), ExecutionRequest{
		Program: frozenTestProgram(), Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
		Worker:   noChangeWorker{}, AcceptancePlan: &plan, CheckerMode: CheckerModeMechanicalSkip,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.State != contract.StateReady || !result.NoSourceChanges || !result.Receipt.HarnessVerified || len(result.FinalDiff) != 0 {
		t.Fatalf("verified no-change task was not delivered from mechanical evidence: %+v", result)
	}
}

func TestActivityRunnerRequiresGraphPhaseOrder(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{
		Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root,
		SnapshotSHA256: workspace.SourceSnapshot.SHA256,
		WritePaths:     []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
	}
	program := contract.Program{
		Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "make app good",
		Requirements:  []contract.Requirement{{ID: "req-001", Description: "app is good"}},
		Capabilities:  []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}}},
		Tasks:         deterministicTasks([]string{"req-001"}, "cap"),
		Assertions:    []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "command", CommandID: "test", Description: "test passes"}},
		FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 2, StopOnRepeat: true, StopOnScope: true, StopOnBudget: true},
	}
	taskView := WorkerTaskView{
		Version: "aip.worker-task-view/v1", ProgramID: program.ID,
		SemanticSHA256: "semantic-hash", GraphSHA256: "graph-hash",
	}
	viewForHash := taskView
	viewForHash.SHA256 = ""
	taskView.SHA256, _ = contract.SHA256(viewForHash)
	session := NewActivityRunner(ExecutionRequest{
		Brief: contract.IdeaBrief{IntentSummary: "make app good"}, Program: program, Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
		TaskView: taskView, Worker: editingWorker{path: "app.txt", content: "good\n"},
		Checker: &recordingChecker{}, CheckerSessionID: "checker", BudgetUSD: 0.10,
	})
	defer session.Close()

	if _, err := session.RunBuilderAttempt(context.Background()); err == nil || !strings.Contains(err.Error(), "precheck required") {
		t.Fatalf("builder ran before precheck: %v", err)
	}
	if outcome, err := session.RunPrecheck(context.Background()); err != nil || !outcome.Passed {
		t.Fatalf("precheck outcome=%+v err=%v", outcome, err)
	}
	if outcome, err := session.RunBuilderAttempt(context.Background()); err != nil || !outcome.Passed || outcome.Attempt != 1 {
		t.Fatalf("builder outcome=%+v err=%v", outcome, err)
	}
	if outcome, err := session.VerifyAttempt(context.Background()); err != nil || !outcome.Passed || outcome.NeedsRepair {
		t.Fatalf("verify outcome=%+v err=%v", outcome, err)
	}
	if outcome, err := session.RunPostcheck(context.Background()); err != nil || !outcome.Passed || outcome.NeedsRepair {
		t.Fatalf("postcheck outcome=%+v err=%v", outcome, err)
	}
	result, err := session.PrepareDelivery(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.State != contract.StatePostcheck || !result.Receipt.HarnessVerified {
		t.Fatalf("execution substrate did not return postcheck verification facts: %+v", result)
	}
}

func TestActivityRunnerPublishesCheckerHumanReviewForGraphRecovery(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	program := frozenTestProgram()
	scope := contract.ScopeProposal{
		Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root,
		SnapshotSHA256: workspace.SourceSnapshot.SHA256,
		WritePaths:     []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
	}
	taskView := WorkerTaskView{Version: "aip.worker-task-view/v1", ProgramID: program.ID, SemanticSHA256: "semantic-hash", GraphSHA256: "graph-hash"}
	viewForHash := taskView
	viewForHash.SHA256 = ""
	taskView.SHA256, _ = contract.SHA256(viewForHash)
	session := NewActivityRunner(ExecutionRequest{
		Brief: contract.IdeaBrief{IntentSummary: "make app good"}, Program: program, Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
		TaskView: taskView, Worker: editingWorker{path: "app.txt", content: "good\n"},
		Checker: humanReviewPostchecker{}, CheckerSessionID: "checker", BudgetUSD: 0.10,
	})
	defer session.Close()

	if outcome, err := session.RunPrecheck(context.Background()); err != nil || !outcome.Passed {
		t.Fatalf("precheck outcome=%+v err=%v", outcome, err)
	}
	if outcome, err := session.RunBuilderAttempt(context.Background()); err != nil || !outcome.Passed {
		t.Fatalf("builder outcome=%+v err=%v", outcome, err)
	}
	if outcome, err := session.VerifyAttempt(context.Background()); err != nil || !outcome.Passed {
		t.Fatalf("verify outcome=%+v err=%v", outcome, err)
	}
	outcome, err := session.RunPostcheck(context.Background())
	if err != nil || !outcome.NeedsRepair || outcome.Passed || outcome.Evidence == nil {
		t.Fatalf("checker feedback did not enter graph recovery: outcome=%+v err=%v", outcome, err)
	}
	if outcome.Evidence.CheckerVerdict != "needs_human_review" || outcome.Evidence.StopReason != "checker-needs_human_review" {
		t.Fatalf("checker feedback lost verdict or stop reason: %+v", outcome.Evidence)
	}
}

func TestActivityRunnerPublishesSafeWorkerFailureEvidence(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{
		Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root,
		SnapshotSHA256: workspace.SourceSnapshot.SHA256,
		WritePaths:     []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
	}
	program := contract.Program{
		Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "make app good",
		Requirements:  []contract.Requirement{{ID: "req-001", Description: "app is good"}},
		Capabilities:  []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}}},
		Tasks:         deterministicTasks([]string{"req-001"}, "cap"),
		Assertions:    []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "command", CommandID: "test", Description: "test passes"}},
		FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 2, StopOnRepeat: true, StopOnScope: true, StopOnBudget: true},
	}
	taskView := WorkerTaskView{Version: "aip.worker-task-view/v1", ProgramID: program.ID, SemanticSHA256: "semantic-hash", GraphSHA256: "graph-hash"}
	viewForHash := taskView
	viewForHash.SHA256 = ""
	taskView.SHA256, _ = contract.SHA256(viewForHash)
	session := NewActivityRunner(ExecutionRequest{
		Brief: contract.IdeaBrief{IntentSummary: "make app good"}, Program: program, Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
		TaskView: taskView, Worker: failingWorker{err: errors.New("paused after bounded tool-call rounds")},
		Checker: &recordingChecker{}, CheckerSessionID: "checker", BudgetUSD: 0.10,
	})
	defer session.Close()
	if _, err := session.RunPrecheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	outcome, err := session.RunBuilderAttempt(context.Background())
	if err == nil || outcome.StopReason != "worker-error" {
		t.Fatalf("builder failure outcome=%+v err=%v", outcome, err)
	}
	if outcome.Attempt != 1 || outcome.Evidence == nil || outcome.Evidence.Attempt != 1 {
		t.Fatalf("worker failure lost attempt evidence: %+v", outcome)
	}
	if got := strings.Join(outcome.Evidence.ScopeFindings, "\n"); !strings.Contains(got, "paused after bounded tool-call rounds") {
		t.Fatalf("worker failure detail was not safely published: %q", got)
	}
}

func TestActivityRunnerStopPreservesFailureAttempts(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{
		Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root,
		SnapshotSHA256: workspace.SourceSnapshot.SHA256,
		WritePaths:     []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
	}
	program := contract.Program{
		Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "make app good",
		Requirements: []contract.Requirement{{ID: "req-001", Description: "app is good"}},
		Capabilities: []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}}},
		Tasks:        deterministicTasks([]string{"req-001"}, "cap"),
		Assertions:   []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "command", CommandID: "test", Description: "test passes"}},
		FailurePolicy: contract.FailurePolicy{
			MaxRepairRounds: 2, StopOnRepeat: false, StopOnScope: true, StopOnBudget: true,
		},
	}
	taskView := WorkerTaskView{Version: "aip.worker-task-view/v1", ProgramID: program.ID, SemanticSHA256: "semantic-hash", GraphSHA256: "graph-hash"}
	viewForHash := taskView
	viewForHash.SHA256 = ""
	taskView.SHA256, _ = contract.SHA256(viewForHash)
	session := NewActivityRunner(ExecutionRequest{
		Brief: contract.IdeaBrief{IntentSummary: "make app good"}, Program: program, Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
		TaskView: taskView, Worker: editingWorker{path: "app.txt", content: "still-bad\n"},
		Checker: &recordingChecker{}, CheckerSessionID: "checker", BudgetUSD: 0.10,
	})
	if _, err := session.RunPrecheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	if outcome, err := session.RunBuilderAttempt(context.Background()); err != nil || outcome.Attempt != 1 {
		t.Fatalf("builder attempt outcome=%+v err=%v", outcome, err)
	}
	outcome, err := session.VerifyAttempt(context.Background())
	if err != nil || !outcome.NeedsRepair || outcome.Attempt != 1 {
		t.Fatalf("verify attempt outcome=%+v err=%v", outcome, err)
	}
	if outcome.Evidence == nil || outcome.Evidence.FailureFingerprint == "" || outcome.Evidence.StopReason != "verification-failed" {
		t.Fatalf("verify phase did not publish classified failure evidence: %+v", outcome.Evidence)
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := session.Stop(stopCtx)
	if len(result.Attempts) != 1 || len(result.Receipt.CommandResults) != 1 {
		t.Fatalf("stopped execution lost attempt evidence: attempts=%d receipt=%+v", len(result.Attempts), result.Receipt)
	}
	if result.Receipt.HarnessVerified {
		t.Fatal("stopped failing execution was marked verified")
	}
}

func TestExecuteStopsOnUnauthorizedWrite(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, Risk: contract.ScopeLow}
	program := contract.Program{
		Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "change",
		Requirements: []contract.Requirement{{ID: "req-001", Description: "change"}},
		Capabilities: []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}}}, Tasks: deterministicTasks([]string{"req-001"}, "cap"),
		Assertions:    []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "manual", Description: "review"}},
		FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 2},
	}
	result, err := Execute(context.Background(), ExecutionRequest{Program: program, Scope: scope, Workspace: workspace, Worker: editingWorker{path: "other.txt", content: "bad"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "scope-violation" || result.State != contract.StateNeedsHumanReview {
		t.Fatalf("scope violation result = %+v", result)
	}
}

func TestExecuteRestoresFrozenAcceptanceBeforeEveryWorkerAttempt(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	patch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n+# AIP-FROZEN-ACCEPTANCE\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n")
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt", "test.ps1"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	program := frozenTestProgram()
	plan := frozenTestPlan()
	result, err := Execute(context.Background(), ExecutionRequest{
		Program: program, Scope: scope, Workspace: workspace,
		Commands:          []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
		Worker:            frozenAwareWorker{},
		AcceptancePlan:    &plan,
		CheckerMode:       CheckerModeMechanicalSkip,
		FrozenPublicPatch: patch,
		FrozenTestPaths:   []string{"test.ps1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.State != contract.StateReady || result.StopReason != "verified" {
		t.Fatalf("frozen acceptance execution = %+v", result)
	}
	if len(result.Attempts) != 1 || !slices.Equal(result.Attempts[0].ChangedPaths, []string{"app.txt"}) {
		t.Fatalf("worker changes were mixed with verifier-owned acceptance paths: %+v", result.Attempts)
	}
}

func TestExecuteRejectsWorkerMutationOfFrozenAcceptance(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	patch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n+# AIP-FROZEN-ACCEPTANCE\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n")
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt", "test.ps1"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	program := frozenTestProgram()
	plan := frozenTestPlan()
	result, err := Execute(context.Background(), ExecutionRequest{
		Program: program, Scope: scope, Workspace: workspace,
		Commands:          []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}},
		Worker:            frozenAwareWorker{mutateTest: true},
		AcceptancePlan:    &plan,
		FrozenPublicPatch: patch,
		FrozenTestPaths:   []string{"test.ps1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "frozen-test-modified" || len(result.Attempts) != 1 {
		t.Fatalf("frozen test mutation result = %+v", result)
	}
}

func frozenTestProgram() contract.Program {
	return contract.Program{
		Version: contract.Version, ID: "program", State: contract.StateCompiled, Outcome: "make app good",
		Requirements:  []contract.Requirement{{ID: "req-001", Description: "app is good"}},
		Capabilities:  []contract.Capability{{ID: "cap", WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}}},
		Tasks:         deterministicTasks([]string{"req-001"}, "cap"),
		Assertions:    []contract.Assertion{{ID: "assert-001", RequirementIDs: []string{"req-001"}, Kind: "command", CommandID: "test", Description: "test passes"}},
		FailurePolicy: contract.FailurePolicy{MaxRepairRounds: 2, StopOnRepeat: true, StopOnScope: true, StopOnBudget: true},
	}
}

func frozenTestPlan() contract.AcceptancePlan {
	return contract.AcceptancePlan{
		IntentID: "intent-1", Mode: contract.VerificationGeneratedFailure, CommandID: "test", Frozen: true,
		Cases: []contract.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorPositive, Given: "bad", When: "worker runs", Then: "good"},
			{ID: "boundary", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorBoundary, Given: "already normalized", When: "worker runs", Then: "remains good"},
		},
	}
}
