package aipcli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/sandbox"
)

func TestApplySmokeVerificationCommandsSynchronizesContract(t *testing.T) {
	discovery := aipruntime.Discovery{
		Trusted:   scope.TrustedContract{Commands: []scope.TrustedCommand{{ID: "python-pytest", Command: "python -m pytest"}}},
		Candidate: scope.Candidate{CommandIDs: []string{"python-pytest"}},
		Commands:  []aipruntime.CommandSpec{{ID: "python-pytest", Command: "python -m pytest"}},
	}
	applySmokeVerificationCommands(&discovery)

	if len(discovery.Commands) != 1 || discovery.Commands[0].ID != "python-unittest" {
		t.Fatalf("execution commands = %+v", discovery.Commands)
	}
	if len(discovery.Trusted.Commands) != 1 || discovery.Trusted.Commands[0].ID != "python-unittest" {
		t.Fatalf("trusted commands = %+v", discovery.Trusted.Commands)
	}
	if len(discovery.Candidate.CommandIDs) != 1 || discovery.Candidate.CommandIDs[0] != "python-unittest" {
		t.Fatalf("candidate command ids = %+v", discovery.Candidate.CommandIDs)
	}
}

func TestMechanicalCheckerDoesNotPassFailedVerification(t *testing.T) {
	review, err := (mechanicalChecker{}).Review(context.Background(), checker.Input{
		CheckerSessionID: "checker-1", CallID: "postcheck-1", Phase: "postcheck",
		TestOutput: "[python-pytest] exit=1 timed_out=false\nfailed\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if review.Result.Verdict != "repair" || len(review.Result.Findings) != 1 {
		t.Fatalf("failed verification review = %+v, want reproducible repair", review.Result)
	}
}

func TestRunRegistersWindowsSandboxHelperBeforeEarlyReturn(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"--help"}, "test", IO{Out: &stdout, Err: &stderr}); code != 0 {
		t.Fatalf("help code=%d stderr=%s", code, stderr.String())
	}
	if !sandbox.HelperDispatchRegistered() {
		t.Fatal("aipcli.Run returned before registering the Windows sandbox helper")
	}
}

func TestRunDispatchesWindowsSandboxHelperInsteadOfNormalCLI(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{sandbox.WindowsHelperCommand, "invalid-payload", "--", "echo", "ok"}, "test", IO{Out: &stdout, Err: &stderr})
	if code == 0 {
		t.Fatal("sandbox helper returned success for an invalid payload")
	}
	if strings.Contains(stderr.String(), "unknown command") {
		t.Fatalf("sandbox helper was routed through the normal CLI: %s", stderr.String())
	}
}

func TestPersistRunEvidenceKeepsFailedAlignmentCostAndTranscript(t *testing.T) {
	home := t.TempDir()
	store, err := aipruntime.NewSessionStore(home, "request", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 1, Currency: "CNY"}, 8)
	if err := budget.BeginCall(); err != nil {
		t.Fatal(err)
	}
	if err := budget.AddMoney(contract.Money{Amount: 0.03, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}
	const transcript = "{\"kind\":6,\"cost\":0.03}\n"
	if err := persistRunEvidence(store, budget, "alignment-transcript.jsonl", []byte(transcript)); err != nil {
		t.Fatal(err)
	}

	reopened, err := aipruntime.OpenSessionStore(home, store.Status.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Status.Budget.Calls != 1 || reopened.Status.Budget.Spent.Amount != 0.03 || reopened.Status.Budget.Spent.Currency != "CNY" {
		t.Fatalf("persisted budget = %+v", reopened.Status.Budget)
	}
	data, err := os.ReadFile(store.Dir + "/alignment-transcript.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != transcript {
		t.Fatalf("transcript = %q, want %q", data, transcript)
	}
}

func TestSmokeMockRunsNativePipelineWithoutWritingSource(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AIP_REASONIX_HOME", home)
	var stdout, stderr bytes.Buffer
	code := Run([]string{"smoke", "004", "--worker", "mock", "--checker", "mechanical", "--yes", "--sandbox=false"}, "test", IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr})
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	id, err := aipruntime.LatestSessionID(home)
	if err != nil {
		t.Fatal(err)
	}
	store, err := aipruntime.OpenSessionStore(home, id)
	if err != nil {
		t.Fatal(err)
	}
	if store.Status.State != contract.StateReady || store.Status.PatchSHA256 == "" {
		t.Fatalf("status = %+v", store.Status)
	}
	if _, err := os.Stat(filepath.Join(store.Dir, "graph-state.json")); err != nil {
		t.Fatalf("smoke did not persist GraphRunner state: %v", err)
	}
	if manifest := readModelCallManifest(store.Dir); len(manifest.Calls) == 0 || !manifest.Synthetic {
		t.Fatalf("smoke model manifest = %+v", manifest)
	}
	if _, err := os.Stat(store.Status.ProjectRoot); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "Source project modified: no") {
		t.Fatalf("missing safety statement: %s", stdout.String())
	}
}

func TestDiscoverToolchainsDirFindsManagedPythonForDevelopmentBuild(t *testing.T) {
	dir := discoverToolchainsDir()
	if dir == "" {
		t.Fatal("development CLI could not discover the isolated toolchains directory")
	}
	python := filepath.Join(dir, "python-3.12-standalone", "python", "python.exe")
	if _, err := os.Stat(python); err != nil {
		t.Fatalf("discovered toolchains directory %q lacks managed Python %q: %v", dir, python, err)
	}
}

func TestSmokeAcceptAndRollbackWriteOnlyAfterExplicitAcceptance(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AIP_REASONIX_HOME", home)
	streams := IO{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	if code := Run([]string{"smoke", "004", "--worker", "mock", "--checker", "mechanical", "--yes", "--sandbox=false"}, "test", streams); code != 0 {
		t.Fatalf("smoke code=%d", code)
	}
	id, err := aipruntime.LatestSessionID(home)
	if err != nil {
		t.Fatal(err)
	}
	store, err := aipruntime.OpenSessionStore(home, id)
	if err != nil {
		t.Fatal(err)
	}
	sourceFile := store.Status.ProjectRoot + "/string_tools.py"
	before, err := os.ReadFile(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(before), "import re") {
		t.Fatal("isolated smoke modified source before acceptance")
	}
	if code := Run([]string{"accept", id}, "test", streams); code != 0 {
		t.Fatalf("accept code=%d", code)
	}
	after, err := os.ReadFile(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "import re") {
		t.Fatalf("accepted source does not contain delivery: %s", after)
	}
	if code := Run([]string{"rollback", id}, "test", streams); code != 0 {
		t.Fatalf("rollback code=%d", code)
	}
	restored, err := os.ReadFile(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != string(before) {
		t.Fatalf("rollback mismatch\nbefore=%q\nafter=%q", before, restored)
	}
	store, err = aipruntime.OpenSessionStore(home, id)
	if err != nil {
		t.Fatal(err)
	}
	if store.Status.State != contract.StateRolledBack {
		t.Fatalf("state = %s", store.Status.State)
	}
}

func TestRunNeedsExactScope(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	if err := os.WriteFile(project+"/a.py", []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIP_REASONIX_HOME", home)
	var stdout, stderr bytes.Buffer
	code := Run([]string{"run", "--dir", project, "--worker", "mock", "--checker", "mechanical", "--yes", "make it better"}, "test", IO{Out: &stdout, Err: &stderr})
	if code == 0 || !strings.Contains(stderr.String(), "safe exact write scope") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}
