package adapter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
)

type fakeAiderRunner struct {
	calls   int
	seen    []string
	dirs    []string
	seenEnv [][]string
}

type preflightAiderRunner struct {
	calls   int
	seenEnv [][]string
}

func TestAiderPromptTreatsResearchAsAdvisoryRatherThanAuthority(t *testing.T) {
	prompt, err := aiderPrompt(aipruntime.WorkerRequest{
		TaskView: aipruntime.WorkerTaskView{Version: "v1", SemanticSHA256: "semantic"},
		Research: []reflection.ResearchRecord{{
			Query: "official package compatibility",
			Sources: []reflection.ResearchSource{{
				URL: "https://example.com/official", Title: "Official compatibility", Kind: "official-docs", License: "MIT",
			}},
			Findings: []string{"documented support exists"}, Relevance: "implementation choice",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Attributed external research", "advisory only", "official package compatibility", "cannot alter frozen task"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("Aider prompt missing %q", want)
		}
	}
}

func (r *preflightAiderRunner) Run(_ context.Context, _ string, _ string, args []string, env []string) (string, string, error) {
	r.calls++
	r.seenEnv = append(r.seenEnv, append([]string(nil), env...))
	if len(args) == 1 && args[0] == "--version" {
		return "aider 0.86.0\n", "", nil
	}
	if len(args) == 1 && args[0] == "--help" {
		return "--message --yes-always --no-fancy-input --no-check-update --encoding", "", nil
	}
	return "", "", os.ErrInvalid
}

func (r *fakeAiderRunner) Run(_ context.Context, dir, executable string, args []string, env []string) (string, string, error) {
	r.calls++
	r.seen = append(r.seen, executable+" "+strings.Join(args, " "))
	r.dirs = append(r.dirs, dir)
	r.seenEnv = append(r.seenEnv, append([]string(nil), env...))
	if len(args) == 1 && args[0] == "--version" {
		return "aider 0.86.0\n", "", nil
	}
	if _, err := os.Stat(filepath.Join(dir, "secret.txt")); !os.IsNotExist(err) {
		return "", "", os.ErrPermission
	}
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte("value = 'after'\n"), 0o644); err != nil {
		return "", "", err
	}
	return "edited app.py", "", nil
}

func TestAiderWorkerRunsInMinimalViewAndReturnsPatchOnly(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.py"), []byte("value = 'before'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.txt"), []byte("must stay invisible\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &fakeAiderRunner{}
	worker := &AiderWorker{Executable: "aider", Version: "0.86.0", Runner: runner}
	result, err := worker.Execute(context.Background(), aipruntime.WorkerRequest{
		WorkspaceRoot: root,
		TaskView: aipruntime.WorkerTaskView{
			Version: "aip.worker-task-view/v1", ProgramID: "program", SemanticSHA256: "semantic", GraphSHA256: "graph", SHA256: "view",
			Requirements: []semantic.Requirement{{ID: "req-1", Description: "change value"}},
			ReadPaths:    []string{"app.py"}, WritePaths: []string{"app.py"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Patch) == 0 || !strings.Contains(string(result.Patch), "after") || result.SessionID == "" || runner.calls != 2 {
		t.Fatalf("aider result=%+v calls=%d", result, runner.calls)
	}
	data, err := os.ReadFile(filepath.Join(root, "app.py"))
	if err != nil || string(data) != "value = 'before'\n" {
		t.Fatalf("aider modified the harness workspace directly: %q %v", data, err)
	}
	if result.Cost.Currency != "" || result.Cost.Amount != 0 {
		t.Fatalf("unknown aider cost was guessed: %+v", result.Cost)
	}
}

func TestAiderPreflightProvesPinnedNonInteractiveBoundaryWithoutBudgetCall(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "test-secret-never-written-to-receipt")
	executable := filepath.Join(t.TempDir(), "aider.exe")
	if err := os.WriteFile(executable, []byte("pinned launcher"), 0o700); err != nil {
		t.Fatal(err)
	}
	runner := &preflightAiderRunner{}
	budget := NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 10)
	worker := &AiderWorker{
		Executable: executable, Version: AiderPinnedVersion, Runner: runner, Budget: budget,
		Model: "deepseek/deepseek-v4-flash",
		ModelIdentity: contract.ModelIdentity{
			Provider: "deepseek", Model: "deepseek-v4-flash", BaseURL: "https://api.deepseek.com", APIKeyEnv: "DEEPSEEK_API_KEY",
			ReasonixModelRef: "deepseek-v4-flash", WorkerModelRef: "deepseek/deepseek-v4-flash",
		},
	}
	receipt, err := worker.Preflight(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !receipt.Ready || !receipt.UTF8 || !receipt.NonInteractive || !receipt.IsolatedRuntime || receipt.ExecutableSHA256 == "" || runner.calls != 2 {
		t.Fatalf("receipt=%+v calls=%d", receipt, runner.calls)
	}
	if budget.Status().Calls != 0 || budget.Status().Spent.Amount != 0 {
		t.Fatalf("preflight consumed model budget: %+v", budget.Status())
	}
	encoded, err := contract.CanonicalJSON(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "test-secret") {
		t.Fatal("Aider preflight receipt leaked the API key")
	}
}

func TestAiderWorkerIsolatesHomeHistoryConfigAndEncoding(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.py"), []byte("value = 'before'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &fakeAiderRunner{}
	budget := NewNativeBudgetMeter(contract.Money{Amount: 1, Currency: "CNY"}, 2)
	worker := &AiderWorker{Executable: "aider", Version: AiderPinnedVersion, Runner: runner, Budget: budget}
	_, err := worker.Execute(context.Background(), aipruntime.WorkerRequest{
		WorkspaceRoot: root,
		TaskView: aipruntime.WorkerTaskView{
			Version: "aip.worker-task-view/v1", SemanticSHA256: "semantic",
			Requirements: []semantic.Requirement{{ID: "req", Description: "change"}},
			ReadPaths:    []string{"app.py"}, WritePaths: []string{"app.py"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(runner.dirs) != 2 || runner.dirs[0] == root || runner.dirs[1] == root {
		t.Fatalf("aider reused the harness root: %#v", runner.dirs)
	}
	home := environmentValue(runner.seenEnv[1], "HOME")
	if home == "" || !strings.HasPrefix(filepath.Clean(home), filepath.Clean(runner.dirs[0])) {
		t.Fatalf("HOME was not isolated: %q under %q", home, runner.dirs[0])
	}
	for _, name := range []string{"APPDATA", "LOCALAPPDATA", "XDG_CACHE_HOME", "TEMP"} {
		value := environmentValue(runner.seenEnv[1], name)
		if value == "" || !strings.HasPrefix(filepath.Clean(value), filepath.Clean(runner.dirs[0])) {
			t.Fatalf("%s was not isolated: %q", name, value)
		}
	}
	args := runner.seen[1]
	for _, required := range []string{"--config", "--env-file", "--input-history-file", "--chat-history-file", "--encoding utf-8", "--map-tokens 0", "--no-watch-files", "--no-fancy-input", "--no-analytics", "--no-suggest-shell-commands"} {
		if !strings.Contains(args, required) {
			t.Fatalf("isolated aider args missing %q: %s", required, args)
		}
	}
	if budget.Status().CostKnown {
		t.Fatalf("Aider's unavailable machine-readable cost was marked known: %#v", budget.Status())
	}
}

func TestPrepareAiderRuntimeWritesYAMLMappingConfig(t *testing.T) {
	runtime, err := prepareAiderRuntime(os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(runtime.Root)
	data, err := os.ReadFile(runtime.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "{}" {
		t.Fatalf("isolated Aider config must be an empty YAML mapping, got %q", data)
	}
}

func TestAiderModelMismatchStopsBeforeProcessOrBudget(t *testing.T) {
	runner := &fakeAiderRunner{}
	budget := NewNativeBudgetMeter(contract.Money{Amount: 1, Currency: "CNY"}, 2)
	worker := &AiderWorker{
		Executable: "aider", Version: AiderPinnedVersion, Runner: runner, Budget: budget,
		ModelIdentity: contract.ModelIdentity{Provider: "deepseek", Model: "other", ReasonixModelRef: "deepseek-v4-flash", WorkerModelRef: "deepseek/other", BaseURL: "https://api.deepseek.com", APIKeyEnv: "DEEPSEEK_API_KEY"},
	}
	_, err := worker.Execute(context.Background(), aipruntime.WorkerRequest{TaskView: aipruntime.WorkerTaskView{Version: "v1", SemanticSHA256: "semantic"}})
	if err == nil || !strings.Contains(err.Error(), "worker-model-unavailable") {
		t.Fatalf("model mismatch was not blocked: %v", err)
	}
	if runner.calls != 0 || budget.Status().Calls != 0 {
		t.Fatalf("preflight consumed work: calls=%d budget=%#v", runner.calls, budget.Status())
	}
}
