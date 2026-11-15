package execution_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/execution"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

func shellCall(t *testing.T, id, command string) testutil.Turn {
	t.Helper()
	return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: "bash", Arguments: `{"command":` + quoteJSON(t, command) + `}`}}}
}

func TestEngineShellChoiceDoesNotRequireOptionalTools(t *testing.T) {
	for _, test := range []struct {
		name  string
		tools []string
	}{{name: "default"}, {name: "shell-only", tools: []string{"bash"}}} {
		t.Run(test.name, func(t *testing.T) {
			request := backgroundRequest(t)
			write := "printf chosen-content > model-chosen.txt"
			read := "cat model-chosen.txt"
			if sandbox.ResolveShell("", "", nil).Kind == sandbox.ShellPowerShell {
				write = "Set-Content -LiteralPath model-chosen.txt -Value chosen-content"
				read = "Get-Content -LiteralPath model-chosen.txt"
			}
			model := testutil.NewMock("free-shell-choice", shellCall(t, "chosen-write", write),
				shellCall(t, "chosen-read", read), testutil.Turn{Text: "observed chosen-content"})
			engine, err := execution.NewEngineWithTools(model, test.tools)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			result, err := engine.Execute(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			if err := execution.ValidateResult(request, result); err != nil {
				t.Fatal(err)
			}
			calls := model.Requests()
			if len(calls) != 3 {
				t.Fatalf("ordinary shell work made %d calls, want 3", len(calls))
			}
			var shellDescription string
			for _, schema := range calls[0].Tools {
				if schema.Name == "bash" {
					shellDescription = schema.Description
				}
			}
			if shellDescription == "" {
				t.Fatal("shell capability was not exposed to the model")
			}
			for _, preference := range []string{"prefer the dedicated tools", "prefer LSP/read tools", "move_file"} {
				if strings.Contains(shellDescription, preference) {
					t.Errorf("shell steers work to optional capabilities: %q", preference)
				}
			}
			contents, err := os.ReadFile(filepath.Join(request.Workspace, "model-chosen.txt"))
			if err != nil || strings.TrimSpace(string(contents)) != "chosen-content" {
				t.Fatalf("chosen shell write did not execute: %q, %v", contents, err)
			}
			for _, fact := range result.Facts {
				if output := fact.ToolResult; output != nil && output.Error != "" {
					t.Errorf("chosen shell action failed: %+v", output)
				}
			}
			var readObserved bool
			for _, message := range calls[2].Messages {
				readObserved = readObserved || (message.Role == provider.RoleTool &&
					message.ToolCallID == "chosen-read" && strings.Contains(message.Content, "chosen-content"))
			}
			if !readObserved {
				t.Fatal("model did not receive the actual chosen shell read result")
			}
		})
	}
}

func TestEngineForegroundShellRetainsWorkingState(t *testing.T) {
	request := backgroundRequest(t)
	child := filepath.Join(request.Workspace, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	setup := "export AIP_SHELL_TEST=retained; function aip_test_fn { printf function-result; }; cd child"
	check := "printf '%s\\n' \"$AIP_SHELL_TEST\"; aip_test_fn; pwd"
	if sandbox.ResolveShell("", "", nil).Kind == sandbox.ShellPowerShell {
		setup = "$env:AIP_SHELL_TEST='retained'; function aip_test_fn { 'function-result' }; Set-Location child"
		check = "$env:AIP_SHELL_TEST; aip_test_fn; (Get-Location).Path"
	}
	model := testutil.NewMock("shell-state", shellCall(t, "setup", setup), shellCall(t, "check", check), testutil.Turn{Text: "observed shell state"})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := engine.Execute(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, fact := range result.Facts {
		if fact.ToolResult != nil && fact.ToolResult.ToolName == "bash" {
			seen++
			if seen != 2 {
				continue
			}
			output := fact.ToolResult.Output
			if fact.ToolResult.Error != "" || !strings.Contains(output, "retained") ||
				!strings.Contains(output, "function-result") || !strings.Contains(output, "child") {
				t.Fatalf("working state was not retained: %+v", fact.ToolResult)
			}
			return
		}
	}
	t.Fatal("missing shell observation")
}

func TestEngineForegroundShellReportsFailureWithoutDiscardingState(t *testing.T) {
	request := backgroundRequest(t)
	failed := "export AIP_SHELL_TEST=retained; true; printf compound-failure >&2; false"
	observe := `printf '%s\n' "$AIP_SHELL_TEST"`
	sh := sandbox.ResolveShell("", "", nil)
	if sh.Kind == sandbox.ShellPowerShell {
		failed = "$env:AIP_SHELL_TEST='retained'; & '" + strings.ReplaceAll(sh.Path, "'", "''") +
			"' -NoLogo -NoProfile -Command 'exit 0'; Write-Error 'compound-failure' -ErrorAction Stop"
		observe = "$env:AIP_SHELL_TEST"
	}
	model := testutil.NewMock("shell-failure", shellCall(t, "failed", failed),
		shellCall(t, "observe", observe), testutil.Turn{Text: "observed failure and retained state"})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := engine.Execute(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := execution.ValidateResult(request, result); err != nil {
		t.Fatal(err)
	}
	var failure, retained bool
	for _, fact := range result.Facts {
		if f := fact.ToolResult; f != nil && f.ToolName == "bash" {
			failure = failure || (f.ExitObserved && strings.Contains(f.Error, "code 1") && strings.Contains(f.Output, "compound-failure"))
			retained = retained || (f.Error == "" && strings.Contains(f.Output, "retained"))
		}
	}
	if !failure || !retained || len(model.Requests()) != 3 {
		t.Fatalf("failure facts or continued state lost: %+v, requests=%d", result.Facts, len(model.Requests()))
	}
	for _, message := range model.Requests()[1].Messages {
		if message.Role == provider.RoleTool && message.ToolCallID == "failed" &&
			strings.Contains(message.Content, "code 1") && strings.Contains(message.Content, "compound-failure") {
			return
		}
	}
	t.Fatal("model did not receive the actual shell failure")
}

func TestEngineForegroundShellsRunConcurrently(t *testing.T) {
	requests := []execution.Request{backgroundRequest(t), backgroundRequest(t)}
	barrier := make(chan struct{}, 2)
	router := backgroundRouter{}
	for i, request := range requests {
		value := []string{"first-run", "second-run"}[i]
		setup := "export AIP_VALUE=" + value
		check := `printf '%s\n' "$AIP_VALUE"`
		if sandbox.ResolveShell("", "", nil).Kind == sandbox.ShellPowerShell {
			setup = "$env:AIP_VALUE='" + value + "'"
			check = "$env:AIP_VALUE"
		}
		router[request.Workspace] = &backgroundModel{Provider: testutil.NewMock(value, shellCall(t, "setup", setup), shellCall(t, "check", check), testutil.Turn{Text: "reported execution facts"}), beforeNext: func() {
			barrier <- struct{}{}
			deadline := time.Now().Add(5 * time.Second)
			for len(barrier) < 2 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if len(barrier) < 2 {
				t.Error("executions were serialized before the second command")
			}
		}}
	}
	engine, err := execution.NewEngine(router)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i, request := range requests {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			result, err := engine.Execute(ctx, request)
			if err != nil {
				t.Error(err)
				return
			}
			value, other := "first-run", "second-run"
			if i == 1 {
				value, other = other, value
			}
			for _, fact := range result.Facts {
				if fact.ToolResult != nil && strings.Contains(fact.ToolResult.Output, value) && !strings.Contains(fact.ToolResult.Output, other) && fact.ToolResult.Error == "" {
					return
				}
			}
			t.Errorf("independent shell state unavailable: %+v", result.Facts)
		})
	}
	wg.Wait()
	if len(barrier) != 2 {
		t.Fatal("both executions did not reach command continuation")
	}
}

func TestEngineForegroundShellClosesBeforeCandidateReturn(t *testing.T) {
	request := backgroundRequest(t)
	command := "(sleep 1; printf late > late.txt) &"
	if sandbox.ResolveShell("", "", nil).Kind == sandbox.ShellPowerShell {
		command = "Start-Process powershell.exe -ArgumentList '-NoLogo','-NoProfile','-NonInteractive','-Command','Start-Sleep -Seconds 1; Set-Content late.txt late' -WorkingDirectory (Get-Location).Path -WindowStyle Hidden"
	}
	engine, err := execution.NewEngine(testutil.NewMock("child-writer", shellCall(t, "spawn", command), testutil.Turn{Text: "reported process facts"}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	result, err := engine.Execute(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, fact := range result.Facts {
		if fact.ToolResult != nil && fact.ToolResult.ToolName == "bash" && fact.ToolResult.Error == "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("child was not launched: %+v", result.Facts)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(request.Workspace, "late.txt")); !os.IsNotExist(err) {
		t.Fatalf("candidate still had a writer after Execute returned: %v", err)
	}
}
