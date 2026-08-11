package observation

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"reasonix/internal/aip/semantic"
)

func TestWindowsObserverSingleInvokeIsRepeatable(t *testing.T) {
	cli := os.Getenv("AIP_WINAPP_CLI")
	if runtime.GOOS != "windows" || cli == "" {
		t.Skip("set AIP_WINAPP_CLI on Windows to run the repeatability check")
	}
	root := t.TempDir()
	source := `Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
$script:count = 0
$form = New-Object System.Windows.Forms.Form
$form.Name = "CounterWindow"
$form.Text = "AIP Counter Repeatability"
$script:display = New-Object System.Windows.Forms.Label
$script:display.Name = "CounterDisplay"
$script:display.Text = "Count: 0"
$increment = New-Object System.Windows.Forms.Button
$increment.Name = "IncrementButton"
$increment.Text = "Increment"
$increment.Add_Click({ $script:count += 2; $script:display.Text = "Count: $script:count" })
$form.Controls.Add($script:display)
$form.Controls.Add($increment)
[void]$form.ShowDialog()
`
	if err := os.WriteFile(filepath.Join(root, "Program.ps1"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	observer := NewWindowsObserver(WindowsOptions{Tool: ToolSpec{Executable: cli, Version: WinappCLIVersion}})
	for iteration := 0; iteration < 6; iteration++ {
		request := Request{
			WorkspaceRoot: root,
			ArtifactsDir:  filepath.Join(t.TempDir(), "evidence"),
			Plan: semantic.ObservationPlan{
				ID: "windows-counter", Target: semantic.TargetWindows, StartCommandID: "start-counter", CaseIDs: []string{"increment"},
			},
			Cases: []semantic.InteractionCase{{
				ID: "increment", PlanID: "windows-counter", RequirementIDs: []string{"counter"}, BehaviorIDs: []string{"increment-once"},
				Actions: []semantic.InteractionAction{{
					ID: "increment", Kind: semantic.ActionClick, Selector: semantic.InteractionSelector{AutomationID: "IncrementButton", Role: "button"},
				}},
				Assertions: []semantic.InteractionAssertion{{
					ID: "count", Kind: semantic.AssertionEquals, Selector: semantic.InteractionSelector{AutomationID: "CounterDisplay", Role: "text"}, Property: "text", Expected: "Count: 2",
				}},
			}},
			Start: StartSpec{
				CommandID: "start-counter", Executable: "powershell.exe",
				Args: []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", "Program.ps1"}, ReadyTimeoutMillis: 10000,
			},
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		receipt := Run(ctx, observer, request)
		cancel()
		if !receipt.Passed {
			t.Fatalf("single invoke drifted on iteration %d: %+v", iteration+1, receipt)
		}
	}
}

func TestWindowsObserverCanVerifyBoundRootWindow(t *testing.T) {
	cli := os.Getenv("AIP_WINAPP_CLI")
	if runtime.GOOS != "windows" || cli == "" {
		t.Skip("set AIP_WINAPP_CLI on Windows to run the root-window check")
	}
	root := t.TempDir()
	source := `Add-Type -AssemblyName System.Windows.Forms
$form = New-Object System.Windows.Forms.Form
$form.Name = "CounterWindow"
$form.Text = "AIP Root Window"
[void]$form.ShowDialog()
`
	if err := os.WriteFile(filepath.Join(root, "Program.ps1"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	request := Request{
		WorkspaceRoot: root, ArtifactsDir: filepath.Join(t.TempDir(), "evidence"),
		Plan: semantic.ObservationPlan{ID: "windows-root", Target: semantic.TargetWindows, StartCommandID: "start-root", CaseIDs: []string{"root"}},
		Cases: []semantic.InteractionCase{{
			ID: "root", PlanID: "windows-root", RequirementIDs: []string{"window"}, BehaviorIDs: []string{"root-window"},
			Assertions: []semantic.InteractionAssertion{
				{ID: "root-exists", Kind: semantic.AssertionExists, Selector: semantic.InteractionSelector{AutomationID: "CounterWindow", Role: "window"}},
				{ID: "root-name", Kind: semantic.AssertionEquals, Selector: semantic.InteractionSelector{AutomationID: "CounterWindow", Role: "window"}, Property: "name", Expected: "AIP Root Window"},
			},
		}},
		Start: StartSpec{CommandID: "start-root", Executable: "powershell.exe", Args: []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", "Program.ps1"}, ReadyTimeoutMillis: 10000},
	}
	observer := NewWindowsObserver(WindowsOptions{Tool: ToolSpec{Executable: cli, Version: WinappCLIVersion}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	receipt := Run(ctx, observer, request)
	if !receipt.Passed {
		t.Fatalf("root-window assertion failed: %+v", receipt)
	}
}

func TestWindowsObserverHiddenCounterexampleDoesNotContaminatePublicBaseline(t *testing.T) {
	cli := os.Getenv("AIP_WINAPP_CLI")
	if runtime.GOOS != "windows" || cli == "" {
		t.Skip("set AIP_WINAPP_CLI on Windows to run the counterexample isolation check")
	}
	root := t.TempDir()
	source := `Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
$script:count = 0
$form = New-Object System.Windows.Forms.Form
$form.Name = "CounterWindow"
$form.Text = "AIP Counter Isolation"
$script:display = New-Object System.Windows.Forms.Label
$script:display.Name = "CounterDisplay"
$script:display.Text = "Count: 0"
$increment = New-Object System.Windows.Forms.Button
$increment.Name = "IncrementButton"
$increment.Text = "Increment"
$increment.Add_Click({ $script:count += 2; $script:display.Text = "Count: $script:count" })
$form.Controls.Add($script:display)
$form.Controls.Add($increment)
[void]$form.ShowDialog()
`
	if err := os.WriteFile(filepath.Join(root, "Program.ps1"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	observer := NewWindowsObserver(WindowsOptions{Tool: ToolSpec{Executable: cli, Version: WinappCLIVersion}})
	public := windowsCounterSequenceRequest(root, filepath.Join(t.TempDir(), "public-before"), []int{0, 1, 2})
	hidden := windowsCounterSequenceRequest(root, filepath.Join(t.TempDir(), "hidden"), []int{3})
	publicAfter := windowsCounterSequenceRequest(root, filepath.Join(t.TempDir(), "public-after"), []int{0, 1, 2})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	before := Run(ctx, observer, public)
	_ = Run(ctx, observer, hidden)
	after := Run(ctx, observer, publicAfter)
	for index, expected := range []string{"Count: 0", "Count: 2", "Count: 4"} {
		if len(before.Cases) <= index || len(after.Cases) <= index || len(before.Cases[index].Assertions) == 0 || len(after.Cases[index].Assertions) == 0 {
			t.Fatalf("incomplete public receipts before=%+v after=%+v", before, after)
		}
		if before.Cases[index].Assertions[0].Actual != expected || after.Cases[index].Assertions[0].Actual != expected {
			t.Fatalf("counterexample contaminated public case %d: before=%q after=%q want=%q", index+1, before.Cases[index].Assertions[0].Actual, after.Cases[index].Assertions[0].Actual, expected)
		}
	}
}

func windowsCounterSequenceRequest(root, artifacts string, clicks []int) Request {
	cases := make([]semantic.InteractionCase, 0, len(clicks))
	ids := make([]string, 0, len(clicks))
	for _, count := range clicks {
		id := "initial"
		if count > 0 {
			id = "clicks-" + strconv.Itoa(count)
		}
		actions := make([]semantic.InteractionAction, 0, count)
		for index := 0; index < count; index++ {
			actions = append(actions, semantic.InteractionAction{
				ID: "increment-" + strconv.Itoa(index+1), Kind: semantic.ActionClick,
				Selector: semantic.InteractionSelector{AutomationID: "IncrementButton", Role: "button"},
			})
		}
		cases = append(cases, semantic.InteractionCase{
			ID: id, PlanID: "windows-counter", RequirementIDs: []string{"counter"}, BehaviorIDs: []string{"counter-behavior"}, Actions: actions,
			Assertions: []semantic.InteractionAssertion{{
				ID: "count", Kind: semantic.AssertionEquals, Selector: semantic.InteractionSelector{AutomationID: "CounterDisplay", Role: "text"}, Property: "text", Expected: "not-used-for-isolation",
			}},
		})
		ids = append(ids, id)
	}
	return Request{
		WorkspaceRoot: root, ArtifactsDir: artifacts,
		Plan:  semantic.ObservationPlan{ID: "windows-counter", Target: semantic.TargetWindows, StartCommandID: "start-counter", CaseIDs: ids},
		Cases: cases,
		Start: StartSpec{CommandID: "start-counter", Executable: "powershell.exe", Args: []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", "Program.ps1"}, ReadyTimeoutMillis: 10000},
	}
}

func TestWindowsObserverRealCLI(t *testing.T) {
	cli := os.Getenv("AIP_WINAPP_CLI")
	executable := os.Getenv("AIP_WINDOWS_COUNTER_EXE")
	if cli == "" || executable == "" {
		t.Skip("set AIP_WINAPP_CLI and AIP_WINDOWS_COUNTER_EXE to run the pinned winapp integration")
	}
	root := filepath.Dir(executable)
	request := Request{
		WorkspaceRoot: root,
		ArtifactsDir:  filepath.Join(t.TempDir(), "evidence"),
		Plan:          semantic.ObservationPlan{ID: "windows-counter", Target: semantic.TargetWindows, StartCommandID: "start-counter", CaseIDs: []string{"increment"}},
		Cases: []semantic.InteractionCase{{
			ID: "increment", PlanID: "windows-counter", RequirementIDs: []string{"counter"}, BehaviorIDs: []string{"increment-once"},
			Actions:    []semantic.InteractionAction{{ID: "increment", Kind: semantic.ActionInvoke, Selector: semantic.InteractionSelector{AutomationID: "IncrementButton", Role: "button"}}},
			Assertions: []semantic.InteractionAssertion{{ID: "count", Kind: semantic.AssertionEquals, Selector: semantic.InteractionSelector{AutomationID: "CounterDisplay", Role: "text"}, Property: "value", Expected: "Count: 1"}},
		}},
		Start: StartSpec{CommandID: "start-counter", Executable: executable, ReadyTimeoutMillis: 10000},
	}
	observer := NewWindowsObserver(WindowsOptions{Tool: ToolSpec{Executable: cli, Version: WinappCLIVersion}})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	receipt := Run(ctx, observer, request)
	if !receipt.Passed || receipt.WindowHandle == 0 || receipt.ManualReview {
		t.Fatalf("real Windows receipt = %+v", receipt)
	}
	if len(receipt.Artifacts) == 0 {
		t.Fatalf("Windows screenshot evidence was not collected: %+v", receipt)
	}
}
