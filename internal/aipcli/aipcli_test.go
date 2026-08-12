package aipcli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/config"
	"reasonix/internal/event"
	"reasonix/internal/sandbox"
)

func TestRunAndSmokeResolveFrozenModelIdentityFromReasonixConfig(t *testing.T) {
	cfg := &config.Config{Providers: []config.ProviderEntry{{
		Name: "deepseek-flash", ChatURL: "https://api.deepseek.example/chat", Model: "deepseek-v4-flash",
	}}}
	for name, resolve := range map[string]func(*config.Config, runOptions) (semanticModelIdentity, error){
		"run":   runModelIdentityFromConfig,
		"smoke": smokeModelIdentityFromConfig,
	} {
		t.Run(name, func(t *testing.T) {
			identity, err := resolve(cfg, runOptions{worker: "reasonix", model: "deepseek-v4-flash"})
			if err != nil {
				t.Fatal(err)
			}
			if identity.Provider != "deepseek-flash" || identity.Model != "deepseek-v4-flash" || identity.Endpoint != "https://api.deepseek.example/chat" {
				t.Fatalf("identity = %#v", identity)
			}
		})
	}
	if mock, err := smokeModelIdentityFromConfig(nil, runOptions{worker: "mock", model: "fixture-model"}); err != nil || mock.Model != "fixture-model" || mock.Provider != "" {
		t.Fatalf("mock identity = %#v err=%v", mock, err)
	}
}

func TestParseRunOptionsRejectsGenericMockRuntime(t *testing.T) {
	var stderr bytes.Buffer
	_, code := parseRunOptions([]string{"--worker", "mock", "change a.py"}, &stderr)
	if code == 0 || !strings.Contains(stderr.String(), "fixed smoke") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestParseRunOptionsReadsUTF8PromptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "request.txt")
	want := "从零创建统一记忆驱动的多时间尺度 MoE 实验。"
	if err := os.WriteFile(path, append([]byte{0xef, 0xbb, 0xbf}, []byte(want)...), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	options, code := parseRunOptions([]string{"--prompt-file", path}, &stderr)
	if code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	if options.request != want {
		t.Fatalf("request = %q, want %q", options.request, want)
	}
}

func TestParseRunOptionsRejectsInvalidUTF8PromptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "request.txt")
	if err := os.WriteFile(path, []byte{0xff, 0xfe, 0xfd}, 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if _, code := parseRunOptions([]string{"--prompt-file", path}, &stderr); code == 0 || !strings.Contains(stderr.String(), "UTF-8") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestParseRunOptionsRejectsPromptFileAndPositionalRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "request.txt")
	if err := os.WriteFile(path, []byte("task"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if _, code := parseRunOptions([]string{"--prompt-file", path, "other task"}, &stderr); code == 0 || !strings.Contains(stderr.String(), "cannot be combined") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestCLIGraphAskAutoApprovesOnlyHostOwnedScope(t *testing.T) {
	var out bytes.Buffer
	ask := cliGraphAsk(IO{In: strings.NewReader("2\n"), Out: &out, Err: &out}, true)
	answers, err := ask(context.Background(), []event.AskQuestion{
		{ID: "aip-scope", Options: []event.AskOption{{Label: "approve"}, {Label: "reject"}}},
		{ID: "value-choice", Header: "Value", Prompt: "Choose", Options: []event.AskOption{{Label: "first"}, {Label: "second"}}},
		{ID: "aip-result", Options: []event.AskOption{{Label: "keep"}, {Label: "apply"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"approve", "second", "keep"}
	if len(answers) != len(want) {
		t.Fatalf("answers = %#v", answers)
	}
	for i := range want {
		if len(answers[i].Selected) != 1 || answers[i].Selected[0] != want[i] {
			t.Fatalf("answer %d = %#v, want %q", i, answers[i], want[i])
		}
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

func TestStandaloneWindowsIsolatedFallbackMatchesNativeHostDefault(t *testing.T) {
	t.Setenv("AIP_WINDOWS_ISOLATED_FALLBACK", "")
	if got := standaloneWindowsIsolatedFallback(true); got != (runtime.GOOS == "windows") {
		t.Fatalf("default isolated fallback = %t on %s", got, runtime.GOOS)
	}
	t.Setenv("AIP_WINDOWS_ISOLATED_FALLBACK", "false")
	if standaloneWindowsIsolatedFallback(true) {
		t.Fatal("explicit host opt-out did not disable isolated fallback")
	}
	if standaloneWindowsIsolatedFallback(false) {
		t.Fatal("disabled sandbox unexpectedly enabled isolated fallback")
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
