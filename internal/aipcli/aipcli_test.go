package aipcli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/config"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/sandbox"
)

func TestRunRejectsMechanicalCheckerOutsideSmoke(t *testing.T) {
	var stderr bytes.Buffer
	code := runAIP(context.Background(), t.TempDir(), runOptions{checker: "mechanical"}, IO{Err: &stderr})
	if code != 2 {
		t.Fatalf("code = %d, want 2; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "deterministic smoke fixtures") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestAIPVersionAndHelpUseIndependentBrand(t *testing.T) {
	var out bytes.Buffer
	if code := Run([]string{"version"}, "v1.0.0-alpha", IO{Out: &out}); code != 0 {
		t.Fatalf("version exit code = %d", code)
	}
	if got := out.String(); !strings.Contains(got, "aip v1.0.0-alpha") || strings.Contains(got, "aip-reasonix") {
		t.Fatalf("version output = %q", got)
	}
	out.Reset()
	if code := Run([]string{"help"}, "v1.0.0-alpha", IO{Out: &out}); code != 0 {
		t.Fatalf("help exit code = %d", code)
	}
	if got := out.String(); !strings.Contains(got, "AIP 人-AI协作编程工具") || !strings.Contains(got, "aip run") || strings.Contains(got, "aip-reasonix run") {
		t.Fatalf("help output = %q", got)
	}
}

func TestNativeRunBootOptionsForceTheStandardReasonixAIPRoute(t *testing.T) {
	fallback := false
	budget := contract.Money{Amount: 2, Currency: "CNY"}
	opts := nativeRunBootOptions(
		t.TempDir(), t.TempDir(), runOptions{model: "deepseek-v4-flash", budget: budget, sandbox: true},
		event.Discard, control.ToolApprovalAuto, fallback, io.Discard,
	)
	if !opts.ForceNativeAIP {
		t.Fatal("production CLI did not force the standard native AIP route")
	}
	if opts.NativeAIPRunOptions == nil {
		t.Fatal("production CLI omitted host-owned native AIP run bounds")
	}
	if opts.NativeAIPRunOptions.Budget != budget || opts.NativeAIPRunOptions.MaxModelCalls != 24 {
		t.Fatalf("native bounds = %+v", opts.NativeAIPRunOptions)
	}
	if opts.NativeAIPRunOptions.DisableSandbox {
		t.Fatal("sandbox request was not preserved")
	}
	if opts.NativeAIPRunOptions.WindowsIsolatedFallback == nil || *opts.NativeAIPRunOptions.WindowsIsolatedFallback {
		t.Fatalf("isolated fallback = %+v, want explicit false", opts.NativeAIPRunOptions.WindowsIsolatedFallback)
	}
	if opts.SessionDir == "" || opts.WorkspaceRoot == "" || opts.Stderr == nil {
		t.Fatalf("incomplete standard boot options: %+v", opts)
	}
}

func TestParseRunOptionsSupportsOuterYoloWithoutChangingAIPAuthority(t *testing.T) {
	var stderr bytes.Buffer
	options, code := parseRunOptions([]string{"--yolo", "--dir", t.TempDir(), "create an isolated project task"}, &stderr)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if !options.yolo || headlessApprovalFor(options) != control.ToolApprovalYolo {
		t.Fatalf("outer YOLO option = %+v approval=%q", options, headlessApprovalFor(options))
	}
	if got := headlessApprovalFor(runOptions{yes: true}); got != control.ToolApprovalAuto {
		t.Fatalf("--yes approval = %q, want auto", got)
	}
	if got := headlessApprovalFor(runOptions{}); got != control.ToolApprovalDontAsk {
		t.Fatalf("default approval = %q, want dont-ask", got)
	}
}

func TestAIPCommandHomeUsesAIPSessionsForProductionAndArtifactsForSmoke(t *testing.T) {
	aipHome := t.TempDir()
	aipState := t.TempDir()
	diagnosticHome := t.TempDir()
	t.Setenv("AIP_HOME", aipHome)
	t.Setenv("AIP_STATE_HOME", aipState)
	t.Setenv("AIP_REASONIX_HOME", diagnosticHome)

	production, err := aipCommandHome("run")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(aipState, "sessions"); filepath.Clean(production) != filepath.Clean(want) {
		t.Fatalf("production home = %q, want AIP sessions %q", production, want)
	}
	diagnostic, err := aipCommandHome("smoke")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Clean(diagnosticHome); filepath.Clean(diagnostic) != want {
		t.Fatalf("diagnostic home = %q, want %q", diagnostic, want)
	}
}

func TestOpenSessionAnyLayoutFindsLinkedRunUnderReasonixParentSession(t *testing.T) {
	sessions := filepath.Join(t.TempDir(), "sessions")
	parent := filepath.Join(sessions, "parent.jsonl")
	if err := os.MkdirAll(filepath.Dir(parent), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parent, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := aipruntime.NewLinkedSessionStore(parent, "create training experiment", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, err := openSessionAnyLayout(sessions, store.Status.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(got.Dir) != filepath.Clean(store.Dir) || filepath.Clean(got.Status.ParentSessionID) != filepath.Clean(parent) {
		t.Fatalf("linked store = %+v, want parent-linked run %q", got.Status, store.Dir)
	}
}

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

func TestAIPRunEventSinkReturnsCLIAskAnswerToController(t *testing.T) {
	var out bytes.Buffer
	streams := IO{In: strings.NewReader("2\n"), Out: &out, Err: &out}
	answered := make(chan struct {
		id      string
		answers []event.AskAnswer
	}, 1)
	sink := &aipRunEventSink{
		ctx:     context.Background(),
		streams: streams,
		ask:     cliGraphAsk(streams, false),
	}
	sink.bindAnswer(func(id string, answers []event.AskAnswer) {
		answered <- struct {
			id      string
			answers []event.AskAnswer
		}{id: id, answers: answers}
	})
	sink.Emit(event.Event{Kind: event.AskRequest, Ask: event.Ask{
		ID: "ask-understanding",
		Questions: []event.AskQuestion{{
			ID: "aip-understanding", Header: "AIP L1 需求理解", Prompt: "以上理解是否准确？",
			Options: []event.AskOption{{Label: "准确，继续"}, {Label: "存在偏差"}},
		}},
	}})

	select {
	case got := <-answered:
		if got.id != "ask-understanding" || len(got.answers) != 1 || len(got.answers[0].Selected) != 1 || got.answers[0].Selected[0] != "存在偏差" {
			t.Fatalf("controller answer = %#v", got)
		}
		if !strings.Contains(out.String(), "以上理解是否准确") || !strings.Contains(out.String(), "Select one option") {
			t.Fatalf("CLI did not render the L1 question: %q", out.String())
		}
	case <-time.After(time.Second):
		t.Fatal("CLI AskRequest was not returned to the parent Controller")
	}
}

func TestCLIGraphAskPreservesFreeTextCorrection(t *testing.T) {
	var out bytes.Buffer
	streams := IO{In: strings.NewReader("我想先做一个最小验证，不要直接开始完整实验。\n"), Out: &out, Err: &out}
	answers, err := cliGraphAsk(streams, false)(context.Background(), []event.AskQuestion{{
		ID: "aip-understanding", Header: "AIP L1 需求理解", Prompt: "请选择，或直接输入修正。",
		Options: []event.AskOption{{Label: "准确，继续"}, {Label: "存在偏差"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(answers) != 1 || len(answers[0].Selected) != 1 || answers[0].Selected[0] != "我想先做一个最小验证，不要直接开始完整实验。" {
		t.Fatalf("free-text answer = %#v", answers)
	}
	if !strings.Contains(out.String(), "type a correction") {
		t.Fatalf("CLI did not explain free-text correction: %q", out.String())
	}
}

type recordingInteractiveTurnController struct {
	request string
	calls   int
}

func (c *recordingInteractiveTurnController) RunTurn(_ context.Context, request string) error {
	c.request = request
	c.calls++
	return nil
}

func TestProductionAIPRunUsesInteractiveReasonixTurn(t *testing.T) {
	controller := &recordingInteractiveTurnController{}
	if err := runInteractiveProgrammingTurn(context.Background(), controller, "build the experiment"); err != nil {
		t.Fatal(err)
	}
	if controller.calls != 1 || controller.request != "build the experiment" {
		t.Fatalf("interactive turn calls=%d request=%q", controller.calls, controller.request)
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

func TestSmokeMockUsesWindowsIsolatedFallbackByDefault(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows isolated workspace fallback is Windows-specific")
	}
	configureSandboxPython(t)
	home := t.TempDir()
	t.Setenv("AIP_REASONIX_HOME", home)
	t.Setenv("AIP_WINDOWS_ISOLATED_FALLBACK", "")
	var stdout, stderr bytes.Buffer
	code := Run([]string{"smoke", "004", "--worker", "mock", "--checker", "mechanical", "--yes"}, "test", IO{
		In: strings.NewReader(""), Out: &stdout, Err: &stderr,
	})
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
	data, err := os.ReadFile(filepath.Join(store.Dir, "windows-isolated-preflight.json"))
	if err != nil {
		t.Fatalf("smoke did not use the Windows isolated workspace fallback: %v", err)
	}
	if !bytes.Contains(data, []byte(`"mode": "windows-restricted-workspace-fallback"`)) {
		t.Fatalf("unexpected Windows fallback receipt: %s", data)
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
	t.Setenv("REASONIX_HOME", t.TempDir())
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
