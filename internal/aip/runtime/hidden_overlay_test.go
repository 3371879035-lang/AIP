package runtime

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/reflection"
)

type hiddenBlindWorker struct {
	requests []WorkerRequest
}

func (w *hiddenBlindWorker) Execute(ctx context.Context, request WorkerRequest) (WorkerResult, error) {
	w.requests = append(w.requests, request)
	return editingWorker{path: "app.txt", content: "good\n"}.Execute(ctx, request)
}

type panicChecker struct{ postCalled bool }

func frozenPatchOverlay(t *testing.T, patch []byte, item contract.BehaviorCase) FrozenHiddenOverlay {
	t.Helper()
	cases := []contract.BehaviorCase{item}
	hash, err := hiddenOverlaySHA256(patch, nil, cases)
	if err != nil {
		t.Fatal(err)
	}
	return FrozenHiddenOverlay{SHA256: hash, Paths: []string{"test.ps1"}, Patch: patch, Cases: cases}
}

func (c *panicChecker) Review(_ context.Context, input checker.Input) (contract.CheckReview, error) {
	if input.Phase == "postcheck" {
		c.postCalled = true
	}
	result := contract.CheckResult{Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID, Phase: input.Phase, Verdict: "pass"}
	return contract.CheckReview{Result: result, ActualSessionID: input.CheckerSessionID}, nil
}

func TestHiddenOverlayCatchesFalseGreenWithoutLeakingSourceToWorker(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	program := frozenTestProgram()
	program.Assertions[0].CommandID = "public"
	program.Capabilities[0].CommandIDs = []string{"public"}
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, CommandIDs: []string{"public"}, Risk: contract.ScopeLow}
	hiddenSource := "# secret hidden assertion"
	hiddenPatch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n+# secret hidden assertion\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n")
	overlay := frozenPatchOverlay(t, hiddenPatch, contract.BehaviorCase{ID: "hidden-edge", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "verified", Then: "hidden oracle passes"})
	worker := &hiddenBlindWorker{}
	checker := &panicChecker{}
	result, err := Execute(context.Background(), ExecutionRequest{
		Program: program, Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "public", Command: "git diff --exit-code -- test.ps1"}},
		Worker:   worker, Checker: checker, CheckerSessionID: "checker",
		HiddenOverlay: overlay, ArtifactsDir: filepath.Join(t.TempDir(), "evidence"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "repeated-failure" || len(result.Attempts) != 2 || result.Attempts[0].HiddenPassed {
		t.Fatalf("hidden overlay result = %+v", result)
	}
	if checker.postCalled {
		t.Fatal("checker was called before mechanical hidden verification passed")
	}
	for _, request := range worker.requests {
		encoded, _ := contract.CanonicalJSON(request)
		if strings.Contains(string(encoded), hiddenSource) {
			t.Fatalf("worker received hidden overlay source: %s", encoded)
		}
	}
}

func TestHiddenFailureFingerprintDistinguishesChangedFailureWithoutPublishingDiagnostics(t *testing.T) {
	first := hiddenFailureEvidence("hidden-verification-failed", []CommandResult{{
		ID: "hidden", ExitCode: 1, Stderr: "secret assertion alpha",
	}}, nil, []string{"hidden verification failed"})
	same := hiddenFailureEvidence("hidden-verification-failed", []CommandResult{{
		ID: "hidden", ExitCode: 1, Stderr: "secret assertion alpha",
	}}, nil, []string{"hidden verification failed"})
	changed := hiddenFailureEvidence("hidden-verification-failed", []CommandResult{{
		ID: "hidden", ExitCode: 1, Stderr: "secret assertion beta",
	}}, nil, []string{"hidden verification failed"})

	if first.Fingerprint == "" || first.Fingerprint != same.Fingerprint {
		t.Fatalf("equivalent hidden failures did not produce a stable fingerprint: %#v %#v", first, same)
	}
	if first.Fingerprint == changed.Fingerprint {
		t.Fatalf("different hidden failures collapsed to one fingerprint: %q", first.Fingerprint)
	}
	encoded, err := contract.CanonicalJSON(first)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret assertion") || len(first.Commands) != 0 {
		t.Fatalf("hidden diagnostics escaped through failure evidence: %s", encoded)
	}
}

func TestExecutionPassesAdvisoryResearchToWorker(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	worker := &hiddenBlindWorker{}
	research := []reflection.ResearchRecord{{
		Query: "official compatibility",
		Sources: []reflection.ResearchSource{{
			URL: "https://example.com/official", Title: "Official compatibility", Kind: "official-docs", License: "MIT",
		}},
		Findings: []string{"documented support exists"}, Relevance: "implementation choice",
	}}
	result, err := Execute(context.Background(), ExecutionRequest{
		Program: frozenTestProgram(), Scope: contract.ScopeProposal{
			Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256,
			WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
		},
		Workspace: workspace, Commands: []CommandSpec{{ID: "test", Command: testCommand()}},
		Worker: worker, Checker: &panicChecker{}, CheckerSessionID: "checker", Research: research,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.State != contract.StateReady || len(worker.requests) != 1 {
		t.Fatalf("research execution result=%+v worker_requests=%d", result, len(worker.requests))
	}
	if len(worker.requests[0].Research) != 1 || worker.requests[0].Research[0].Query != "official compatibility" {
		t.Fatalf("worker did not receive advisory research: %#v", worker.requests[0].Research)
	}
}

func TestHiddenOverlayUsesShortEphemeralWorkspaceWhenArtifactPathIsDeep(t *testing.T) {
	source := makeSourceRepo(t)
	hiddenPatch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n+# hidden assertion\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n")
	implementation := []byte("diff --git a/app.txt b/app.txt\n--- a/app.txt\n+++ b/app.txt\n@@ -1 +1 @@\n-bad\n+good\n")
	deepArtifacts := filepath.Join(t.TempDir(), strings.Repeat("deep-", 32))
	overlay := frozenPatchOverlay(t, hiddenPatch, contract.BehaviorCase{ID: "hidden-edge", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "verified", Then: "hidden oracle passes"})
	results, passed, err := runHiddenOverlay(context.Background(), ExecutionRequest{
		Workspace: Workspace{SourceRoot: source}, HiddenOverlay: overlay,
		Commands: []CommandSpec{{ID: "test", Command: testCommand()}}, ArtifactsDir: deepArtifacts,
	}, implementation, 1)
	if err != nil {
		t.Fatalf("deep artifact path broke isolated hidden verification: %v", err)
	}
	if !passed || len(results) != 1 || results[0].ExitCode != 0 {
		t.Fatalf("hidden verification = passed:%t results:%+v", passed, results)
	}
}

func TestHiddenOverlayClassifiesTestOnlyTracebackAsInvalid(t *testing.T) {
	results := []CommandResult{{ExitCode: 1, Stderr: `
ERROR: test_branches_correct (test_refactor.RefactoringVerification)
Traceback (most recent call last):
  File "C:\\Temp\\w\\test_refactor.py", line 121, in test_branches_correct
    n for n in ast.walk(node.orelse)
  File "C:\\Python\\lib\\ast.py", line 379, in walk
    todo.extend(iter_child_nodes(node))
AttributeError: 'list' object has no attribute '_fields'
FAILED (errors=1)
`}}
	if reason := hiddenOverlayExecutionError(results, []string{"test_refactor.py"}, []string{"csrf.py"}); reason == "" {
		t.Fatal("hidden test crash was attributed to the worker implementation")
	}
}

func TestHiddenOverlayKeepsProductionTracebackAsImplementationFailure(t *testing.T) {
	results := []CommandResult{{ExitCode: 1, Stderr: `
ERROR: test_cookie (test_refactor.RefactoringVerification)
Traceback (most recent call last):
  File "C:\\Temp\\w\\test_refactor.py", line 80, in test_cookie
    csrf._set_csrf_cookie(request, response)
  File "C:\\Temp\\w\\csrf.py", line 170, in _set_csrf_cookie
    raise RuntimeError("broken implementation")
RuntimeError: broken implementation
FAILED (errors=1)
`}}
	if reason := hiddenOverlayExecutionError(results, []string{"test_refactor.py"}, []string{"csrf.py"}); reason != "" {
		t.Fatalf("production failure was misclassified as invalid hidden test: %s", reason)
	}
}

func TestHiddenOverlayKeepsCallBoundarySignatureMismatchAsImplementationFailure(t *testing.T) {
	results := []CommandResult{{ExitCode: 1, Stderr: `
ERROR: test_lifetime (test_runtime.HiddenContract)
Traceback (most recent call last):
  File "C:\\Temp\\w\\test_hidden.py", line 42, in test_lifetime
    process = Process(lifetime_frames=2)
TypeError: Process.__init__() got an unexpected keyword argument 'lifetime_frames'
FAILED (errors=1)
`}}
	if reason := hiddenOverlayExecutionError(results, []string{"test_hidden.py"}, []string{"runtime.py"}); reason != "" {
		t.Fatalf("API signature mismatch was misclassified as invalid hidden test: %s", reason)
	}

	results[0].Stderr = `
ERROR: test_message (test_runtime.HiddenContract)
Traceback (most recent call last):
  File "C:\\Temp\\w\\test_hidden.py", line 51, in test_message
    process.send({'topic': 'observation'})
TypeError: Process.send() missing 1 required positional argument: 'message'
FAILED (errors=1)
`
	if reason := hiddenOverlayExecutionError(results, []string{"test_hidden.py"}, []string{"runtime.py"}); reason != "" {
		t.Fatalf("missing required API argument was misclassified as invalid hidden test: %s", reason)
	}
}

func TestTraceContainsPathRequiresExactTracebackBasename(t *testing.T) {
	output := `  File "C:\\Temp\\w\\test_runtime.py", line 10, in test_api`
	if traceContainsPath(output, []string{"runtime.py"}) {
		t.Fatal("test_runtime.py was treated as the production file runtime.py")
	}
	if !traceContainsPath(output, []string{"test_runtime.py"}) {
		t.Fatal("exact traceback basename was not found")
	}
}

func TestExecuteStopsInvalidHiddenTestBeforeRepairOrChecker(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fixture emits a PowerShell unittest-style traceback")
	}
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	hiddenPatch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,6 @@\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n+[Console]::Error.WriteLine('ERROR: hidden_test')\n+[Console]::Error.WriteLine('Traceback (most recent call last):')\n+[Console]::Error.WriteLine('  File \"C:\\Temp\\w\\test.ps1\", line 2, in hidden_test')\n+[Console]::Error.WriteLine('AttributeError: broken hidden test')\n+[Console]::Error.WriteLine('FAILED (errors=1)')\n+exit 1\n")
	overlay := frozenPatchOverlay(t, hiddenPatch, contract.BehaviorCase{ID: "hidden-invalid", RequirementIDs: []string{"req-001"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "verified", Then: "hidden oracle passes"})
	program := frozenTestProgram()
	scope := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, WritePaths: []string{"app.txt"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	worker := &hiddenBlindWorker{}
	checker := &panicChecker{}
	result, err := Execute(context.Background(), ExecutionRequest{
		Program: program, Scope: scope, Workspace: workspace,
		Commands: []CommandSpec{{ID: "test", Command: testCommand()}}, Worker: worker,
		Checker: checker, CheckerSessionID: "checker", HiddenOverlay: overlay,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "hidden-overlay-invalid" || len(result.Attempts) != 1 || len(worker.requests) != 1 {
		t.Fatalf("invalid hidden test entered repair loop: %+v", result)
	}
	if checker.postCalled {
		t.Fatal("checker ran after hidden test infrastructure failed")
	}
}
