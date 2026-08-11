package observation

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/semantic"
)

type fakeWinappRunner struct {
	calls             []CommandInvocation
	inaccessible      bool
	invokeUnsupported bool
}

func (r *fakeWinappRunner) Run(_ context.Context, call CommandInvocation) (CommandOutput, error) {
	r.calls = append(r.calls, call)
	joined := strings.Join(call.Args, " ")
	for i, arg := range call.Args {
		if (arg == "--output" || arg == "-o") && i+1 < len(call.Args) {
			_ = os.MkdirAll(filepath.Dir(call.Args[i+1]), 0o755)
			_ = os.WriteFile(call.Args[i+1], []byte("png evidence"), 0o600)
		}
	}
	switch {
	case strings.Contains(joined, "--version"):
		return CommandOutput{ExitCode: 0, Stdout: []byte("0.3.1")}, nil
	case strings.Contains(joined, "ui list-windows"):
		if r.inaccessible {
			return CommandOutput{ExitCode: 0, Stdout: []byte(`[]`)}, nil
		}
		return CommandOutput{ExitCode: 0, Stdout: []byte(`[{"hwnd":991,"title":"Counter"}]`)}, nil
	case strings.Contains(joined, "ui inspect"):
		if r.inaccessible {
			return CommandOutput{ExitCode: 1, Stdout: []byte(`{"windows":[]}`)}, nil
		}
		return CommandOutput{ExitCode: 0, Stdout: []byte(`{"windows":[{"hwnd":991,"title":"Counter","elements":[{"type":"Window","name":"Counter","automationId":"CounterWindow","isEnabled":true,"isOffscreen":false}]}]}`)}, nil
	case strings.Contains(joined, "ui search"):
		return CommandOutput{ExitCode: 0, Stdout: []byte(`{"matchCount":1}`)}, nil
	case strings.Contains(joined, "ui get-value"):
		return CommandOutput{ExitCode: 0, Stdout: []byte(`{"text":"Count: 1"}`)}, nil
	case strings.Contains(joined, "ui invoke") && r.invokeUnsupported:
		return CommandOutput{ExitCode: 1, Stderr: []byte(`{"error":"InvokePattern unavailable"}`)}, nil
	default:
		return CommandOutput{ExitCode: 0, Stdout: []byte(`{"ok":true}`)}, nil
	}
}

func TestWindowsObserverCanAssertAgainstBoundRootWindow(t *testing.T) {
	runner := &fakeWinappRunner{}
	observer := NewWindowsObserver(WindowsOptions{
		Tool:   ToolSpec{Executable: "node", PrefixArgs: []string{"winapp.js"}, Version: "0.3.1"},
		Runner: runner, Launcher: fakeLauncher{process: &fakeProcess{pid: 92}},
	})
	request := windowsObserverRequest(t)
	request.Cases[0].Actions = nil
	request.Cases[0].Assertions = []semantic.InteractionAssertion{
		{ID: "root-exists", Kind: semantic.AssertionExists, Selector: semantic.InteractionSelector{AutomationID: "CounterWindow", Role: "window"}},
		{ID: "root-name", Kind: semantic.AssertionEquals, Selector: semantic.InteractionSelector{AutomationID: "CounterWindow", Role: "window"}, Property: "name", Expected: "Counter"},
	}
	receipt := Run(context.Background(), observer, request)
	if !receipt.Passed {
		t.Fatalf("bound root assertions failed: %+v", receipt)
	}
	for _, call := range runner.calls {
		joined := strings.Join(call.Args, " ")
		if strings.Contains(joined, "ui search CounterWindow") || strings.Contains(joined, "ui get-property CounterWindow") {
			t.Fatalf("bound root was incorrectly queried as a descendant: %s", joined)
		}
	}
}

func TestWindowsClickUsesInvokePatternBeforeResolvedClick(t *testing.T) {
	runner := &fakeWinappRunner{}
	observer := NewWindowsObserver(WindowsOptions{
		Tool:   ToolSpec{Executable: "node", PrefixArgs: []string{"winapp.js"}, Version: "0.3.1"},
		Runner: runner, Launcher: fakeLauncher{process: &fakeProcess{pid: 90}},
	})
	request := windowsObserverRequest(t)
	request.Cases[0].Actions[0].Kind = semantic.ActionClick
	receipt := Run(context.Background(), observer, request)
	if !receipt.Passed {
		t.Fatalf("UIA-backed click failed: %+v", receipt)
	}
	allArgs := ""
	for _, call := range runner.calls {
		allArgs += " " + strings.Join(call.Args, " ")
	}
	if !strings.Contains(allArgs, "ui invoke IncrementButton -w 991") || strings.Contains(allArgs, "ui click IncrementButton -w 991") {
		t.Fatalf("click did not prefer InvokePattern: %s", allArgs)
	}
}

func TestWindowsClickFallsBackWhenInvokePatternIsUnavailable(t *testing.T) {
	runner := &fakeWinappRunner{invokeUnsupported: true}
	observer := NewWindowsObserver(WindowsOptions{
		Tool:   ToolSpec{Executable: "node", PrefixArgs: []string{"winapp.js"}, Version: "0.3.1"},
		Runner: runner, Launcher: fakeLauncher{process: &fakeProcess{pid: 91}},
	})
	request := windowsObserverRequest(t)
	request.Cases[0].Actions[0].Kind = semantic.ActionClick
	receipt := Run(context.Background(), observer, request)
	if !receipt.Passed {
		t.Fatalf("resolved click fallback failed: %+v", receipt)
	}
	allArgs := ""
	for _, call := range runner.calls {
		allArgs += " " + strings.Join(call.Args, " ")
	}
	if !strings.Contains(allArgs, "ui invoke IncrementButton -w 991") || !strings.Contains(allArgs, "ui click IncrementButton -w 991") {
		t.Fatalf("click fallback did not preserve both attempts: %s", allArgs)
	}
}

func TestWindowsObserverUsesPIDHWNDAndUIASelectors(t *testing.T) {
	runner := &fakeWinappRunner{}
	process := &fakeProcess{pid: 88}
	observer := NewWindowsObserver(WindowsOptions{
		Tool:   ToolSpec{Executable: "node", PrefixArgs: []string{"winapp.js"}, Version: "0.3.1"},
		Runner: runner, Launcher: fakeLauncher{process: process},
	})
	request := windowsObserverRequest(t)
	receipt := Run(context.Background(), observer, request)
	if !receipt.Passed || receipt.WindowHandle != 991 || receipt.ProcessID != 88 {
		t.Fatalf("windows receipt = %+v", receipt)
	}
	allArgs := ""
	for _, call := range runner.calls {
		allArgs += " " + strings.Join(call.Args, " ")
	}
	for _, required := range []string{"ui list-windows -a 88", "ui inspect -w 991", "ui invoke IncrementButton -w 991", "ui get-value CounterDisplay -w 991"} {
		if !strings.Contains(allArgs, required) {
			t.Fatalf("missing %q in winapp calls: %s", required, allArgs)
		}
	}
	for _, call := range runner.calls {
		if call.Env["WINAPP_CLI_TELEMETRY_OPTOUT"] != "1" {
			t.Fatalf("winapp telemetry was not disabled: %+v", call.Env)
		}
	}
	for _, forbidden := range []string{" 100,200 ", " drag ", "--capture-screen"} {
		if strings.Contains(allArgs, forbidden) {
			t.Fatalf("coordinate/visual shortcut %q used as evidence: %s", forbidden, allArgs)
		}
	}
}

func TestWinappParsersAcceptPinnedCLIShapes(t *testing.T) {
	hwnd, err := parseFirstHWND([]byte(`[{"hwnd":2556084,"processId":8916}]`))
	if err != nil || hwnd != 2556084 {
		t.Fatalf("list-windows parse = %d, %v", hwnd, err)
	}
	if got := parseWinappValue([]byte(`{"elementId":"label","properties":{"Name":"Count: 1"}}`)); got != "Count: 1" {
		t.Fatalf("nested property value = %q", got)
	}
}

func TestWindowsObserverFallsBackToManualWhenUIAIsUnavailable(t *testing.T) {
	runner := &fakeWinappRunner{inaccessible: true}
	process := &fakeProcess{pid: 89}
	observer := NewWindowsObserver(WindowsOptions{
		Tool:   ToolSpec{Executable: "node", PrefixArgs: []string{"winapp.js"}, Version: "0.3.1"},
		Runner: runner, Launcher: fakeLauncher{process: process},
	})
	receipt := Run(context.Background(), observer, windowsObserverRequest(t))
	if receipt.Passed || !receipt.ManualReview || receipt.Status != StatusManualReview {
		t.Fatalf("inaccessible UIA receipt = %+v", receipt)
	}
	if !process.stopped {
		t.Fatal("manual fallback did not stop the fixture process")
	}
}

func windowsObserverRequest(t *testing.T) Request {
	return Request{
		WorkspaceRoot: t.TempDir(), ArtifactsDir: filepath.Join(t.TempDir(), "windows-evidence"),
		Plan: semantic.ObservationPlan{ID: "windows-plan", Target: semantic.TargetWindows, StartCommandID: "start-counter", CaseIDs: []string{"counter"}, ManualFallback: true},
		Cases: []semantic.InteractionCase{{
			ID: "counter", PlanID: "windows-plan", RequirementIDs: []string{"req"}, BehaviorIDs: []string{"behavior"},
			Actions:    []semantic.InteractionAction{{ID: "increment", Kind: semantic.ActionInvoke, Selector: semantic.InteractionSelector{AutomationID: "IncrementButton", Role: "button"}}},
			Assertions: []semantic.InteractionAssertion{{ID: "count", Kind: semantic.AssertionEquals, Selector: semantic.InteractionSelector{AutomationID: "CounterDisplay", Role: "text"}, Property: "value", Expected: "Count: 1"}},
		}},
		Start: StartSpec{CommandID: "start-counter", Executable: "counter.exe", ReadyTimeoutMillis: 100},
	}
}
