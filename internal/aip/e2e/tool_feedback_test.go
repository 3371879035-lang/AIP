package e2e_test

import (
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestWorkerCorrectsUnavailableToolWithoutRestartingTask(t *testing.T) {
	worker := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "unavailable", Name: "invented_editor", Arguments: `{}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "Updated export settings using an available editor."},
	)
	result := runWorkerOwnershipScenario(t, mustEngine(t, worker))
	if result.receipt.RunStatus != work.RunCompleted || result.receipt.Verification != outcome.Verified || worker.CallCount() != 3 {
		t.Fatalf("model correction did not reach independent acceptance: receipt=%+v calls=%d", result.receipt, worker.CallCount())
	}
	if !requestContains(worker.Requests()[1], `tool "invented_editor" is not registered`) {
		t.Fatal("worker did not receive actual tool failure")
	}
	run, err := result.store.LoadRun(result.workGovernor, result.receipt.RunID)
	if err != nil || len(run.AttemptIDs()) != 1 {
		t.Fatalf("ordinary tool correction created another Attempt: count=%d err=%v", len(run.AttemptIDs()), err)
	}
}

func TestUnavailableToolFollowedByDoneDoesNotBecomeVerified(t *testing.T) {
	worker := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "unavailable", Name: "invented_editor", Arguments: `{}`}}},
		testutil.Turn{Text: "Everything is done."},
	)
	result := runWorkerOwnershipScenario(t, mustEngine(t, worker))
	if result.receipt.RunStatus != work.RunBlocked || result.receipt.Verification == outcome.Verified || worker.CallCount() != 2 {
		t.Fatalf("recovered loop bypassed acceptance: receipt=%+v calls=%d", result.receipt, worker.CallCount())
	}
}
