package observation

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/semantic"
)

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
