package observation

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/semantic"
)

type fakeCommandRunner struct {
	calls        []CommandInvocation
	failContains string
}

func (r *fakeCommandRunner) Run(_ context.Context, call CommandInvocation) (CommandOutput, error) {
	r.calls = append(r.calls, call)
	joined := strings.Join(call.Args, " ")
	if r.failContains != "" && strings.Contains(joined, r.failContains) {
		return CommandOutput{ExitCode: 0, Stdout: []byte(`{"isError":true,"error":"locator missing"}`)}, nil
	}
	for _, arg := range call.Args {
		if strings.HasPrefix(arg, "--filename=") {
			path := strings.TrimPrefix(arg, "--filename=")
			_ = os.MkdirAll(filepath.Dir(path), 0o755)
			_ = os.WriteFile(path, []byte("fixture evidence"), 0o600)
		}
	}
	switch {
	case strings.Contains(joined, "--version"):
		return CommandOutput{ExitCode: 0, Stdout: []byte("Version 0.1.9")}, nil
	case strings.Contains(joined, " eval "):
		return CommandOutput{ExitCode: 0, Stdout: []byte(`{"result":"required"}`)}, nil
	default:
		return CommandOutput{ExitCode: 0, Stdout: []byte(`{"ok":true}`)}, nil
	}
}

type fakeProcess struct {
	pid     int
	stopped bool
}

func (p *fakeProcess) PID() int    { return p.pid }
func (p *fakeProcess) Stop() error { p.stopped = true; return nil }

type fakeLauncher struct{ process *fakeProcess }

func (l fakeLauncher) Start(context.Context, ProcessStart) (ManagedProcess, error) {
	return l.process, nil
}

type fakeProbe struct{ urls []string }

func (p *fakeProbe) Wait(_ context.Context, rawURL string, _ int) error {
	p.urls = append(p.urls, rawURL)
	return nil
}

func TestWebObserverUsesStructuredLocatorsAndCollectsEvidence(t *testing.T) {
	runner := &fakeCommandRunner{}
	process := &fakeProcess{pid: 73}
	probe := &fakeProbe{}
	observer := NewWebObserver(WebOptions{
		Tool:   ToolSpec{Executable: "node", PrefixArgs: []string{"playwright-cli.js"}, Version: "0.1.9"},
		Runner: runner, Launcher: fakeLauncher{process: process}, Probe: probe,
	})
	request := observerRequest()
	request.WorkspaceRoot = t.TempDir()
	request.ArtifactsDir = filepath.Join(t.TempDir(), "evidence")
	request.Cases[0] = webInteractionCase()
	receipt := Run(context.Background(), observer, request)
	if !receipt.Passed || receipt.ObserverVersion != "0.1.9" || receipt.ProcessID != 73 {
		t.Fatalf("web receipt = %+v", receipt)
	}
	if !process.stopped || len(probe.urls) != 1 || probe.urls[0] != request.Start.BaseURL {
		t.Fatalf("process/probe evidence: stopped=%v urls=%v", process.stopped, probe.urls)
	}
	allArgs := ""
	for _, call := range runner.calls {
		allArgs += " " + strings.Join(call.Args, " ")
	}
	if !strings.Contains(allArgs, `getByRole("button", { name: "Sign in" })`) {
		t.Fatalf("structured role locator missing from calls: %s", allArgs)
	}
	if !strings.Contains(allArgs, " network --static") || strings.Contains(allArgs, " requests ") {
		t.Fatalf("pinned Playwright CLI network command is not used: %s", allArgs)
	}
	if !strings.Contains(allArgs, " open ") || !strings.Contains(allArgs, "--browser=chrome") {
		t.Fatalf("isolated installed Chrome channel was not selected: %s", allArgs)
	}
	for _, call := range runner.calls {
		joined := strings.Join(call.Args, " ")
		if strings.Contains(joined, "--config=") && !strings.Contains(joined, " open ") {
			t.Fatalf("Playwright config leaked to a non-open command: %s", joined)
		}
	}
	for _, forbidden := range []string{"javascript:", "run-code", "mousemove", "https://example.com"} {
		if strings.Contains(allArgs, forbidden) {
			t.Fatalf("unsafe command %q leaked into CLI calls: %s", forbidden, allArgs)
		}
	}
	if len(receipt.Artifacts) == 0 {
		t.Fatal("web observer did not hash any evidence artifacts")
	}
}

func TestWebObserverTreatsJSONToolErrorAsActionFailure(t *testing.T) {
	runner := &fakeCommandRunner{failContains: " click "}
	observer := NewWebObserver(WebOptions{
		Tool:   ToolSpec{Executable: "node", PrefixArgs: []string{"playwright-cli.js"}, Version: "0.1.9"},
		Runner: runner, Launcher: fakeLauncher{process: &fakeProcess{pid: 74}}, Probe: &fakeProbe{},
	})
	request := observerRequest()
	request.WorkspaceRoot = t.TempDir()
	request.ArtifactsDir = filepath.Join(t.TempDir(), "evidence")
	request.Cases[0] = webInteractionCase()
	receipt := Run(context.Background(), observer, request)
	if receipt.Passed || len(receipt.Cases) != 1 || receipt.Cases[0].StopReason != "interaction-action-failed" {
		t.Fatalf("Playwright JSON error was not treated as an action failure: %+v", receipt)
	}
	actions := receipt.Cases[0].Actions
	if len(actions) != 2 || actions[1].Passed || !strings.Contains(actions[1].Error, "locator missing") {
		t.Fatalf("failed action evidence = %+v", actions)
	}
}

func TestWebObserverPreservesJSONToolErrorOnAssertion(t *testing.T) {
	runner := &fakeCommandRunner{failContains: " eval "}
	observer := NewWebObserver(WebOptions{
		Tool:   ToolSpec{Executable: "node", PrefixArgs: []string{"playwright-cli.js"}, Version: "0.1.9"},
		Runner: runner, Launcher: fakeLauncher{process: &fakeProcess{pid: 75}}, Probe: &fakeProbe{},
	})
	request := observerRequest()
	request.WorkspaceRoot = t.TempDir()
	request.ArtifactsDir = filepath.Join(t.TempDir(), "evidence")
	request.Cases[0] = webInteractionCase()
	receipt := Run(context.Background(), observer, request)
	if receipt.Passed || len(receipt.Cases) != 1 || receipt.Cases[0].StopReason != "interaction-assertion-failed" {
		t.Fatalf("Playwright JSON assertion error was not treated as a failure: %+v", receipt)
	}
	assertions := receipt.Cases[0].Assertions
	if len(assertions) != 1 || assertions[0].Passed || !strings.Contains(assertions[0].Error, "locator missing") {
		t.Fatalf("failed assertion evidence = %+v", assertions)
	}
}

func TestParseCLIResultDecodesNestedEvaluationString(t *testing.T) {
	actual, err := parseCLIResult([]byte(`{"result":"\"Welcome, student\""}`))
	if err != nil || actual != "Welcome, student" {
		t.Fatalf("nested CLI result = %q, %v", actual, err)
	}

	actual, err = parseCLIResult([]byte(`{"result":"required"}`))
	if err != nil || actual != "required" {
		t.Fatalf("plain CLI result = %q, %v", actual, err)
	}
}

func webInteractionCase() semantic.InteractionCase {
	return semantic.InteractionCase{
		ID: "case", PlanID: "plan", RequirementIDs: []string{"req"}, BehaviorIDs: []string{"behavior"},
		Actions: []semantic.InteractionAction{
			{ID: "open", Kind: semantic.ActionNavigate, Path: "/login"},
			{ID: "submit", Kind: semantic.ActionClick, Selector: semantic.InteractionSelector{Role: "button", Name: "Sign in"}},
		},
		Assertions: []semantic.InteractionAssertion{{ID: "message", Kind: semantic.AssertionContains, Selector: semantic.InteractionSelector{Role: "alert"}, Property: "text", Expected: "required"}},
	}
}
