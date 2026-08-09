package native

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestFinalizeGraphFailureProjectsTerminalStateAndReceipt(t *testing.T) {
	request := aipruntime.ExecutionRequest{TaskView: aipruntime.WorkerTaskView{
		ProgramID: "program-1", SemanticSHA256: "semantic", GraphSHA256: "graph",
	}}
	result := aipruntime.ExecutionResult{
		State: contract.StateExecuting,
		Attempts: []aipruntime.AttemptResult{{
			Attempt: 3, WorkerSession: "builder-3", WorkerCall: "call-3",
		}},
		LoopState: aipruntime.NewLoopState("semantic", "graph"),
	}
	instance := graph.GraphInstance{
		Template: graph.GraphTemplate{Nodes: []graph.NodeTemplate{{ID: "l1-arbitrate"}}},
		State: map[string]graph.GraphState{
			"l1-arbitrate": {Status: graph.Blocked, Reason: "l1-stop"},
		},
	}
	receipt := graph.NodeReceipt{NodeID: "l1-arbitrate", Status: graph.Blocked, StopReason: "l1-stop"}

	got := finalizeGraphFailure(request, result, instance, receipt, errors.New("node l1-arbitrate stopped: l1-stop"))

	if got.State != contract.StateNeedsHumanReview || got.CurrentNode != "l1-arbitrate" || got.StopReason != "l1-stop" {
		t.Fatalf("graph failure was not finalized: %+v", got)
	}
	if got.NodeStopReason != "l1-stop" || got.LoopState.Status != "stopped" || got.LoopState.StopReason != "l1-stop" {
		t.Fatalf("loop stop was not projected: %+v", got.LoopState)
	}
	if got.Receipt.State != contract.StateNeedsHumanReview || got.Receipt.StopReason != "l1-stop" || got.Receipt.HarnessVerified {
		t.Fatalf("verification receipt overclaimed graph failure: %+v", got.Receipt)
	}
	if len(got.Receipt.WorkerCalls) != 1 || got.Receipt.WorkerCalls[0] != "call-3" {
		t.Fatalf("attempt evidence was lost: %+v", got.Receipt.WorkerCalls)
	}
}

func TestPersistExecutionArtifactsWritesFinalizedFailure(t *testing.T) {
	home := t.TempDir()
	store, err := aipruntime.NewSessionStore(home, "fix parser", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	artifactsDir := filepath.Join(store.Dir, "evidence")
	request := aipruntime.ExecutionRequest{
		TaskView:     aipruntime.WorkerTaskView{ProgramID: "program", SemanticSHA256: "semantic", GraphSHA256: "graph"},
		ArtifactsDir: artifactsDir,
	}
	result := aipruntime.ExecutionResult{
		State: contract.StateNeedsHumanReview, CurrentNode: "l1-arbitrate", StopReason: "l1-stop",
		Attempts: []aipruntime.AttemptResult{{Attempt: 3, WorkerCall: "call-3"}},
	}
	result.Receipt = aipruntime.BuildVerificationReceipt(request, result)

	resultPath, err := persistExecutionArtifacts(store, request, result)
	if err != nil {
		t.Fatal(err)
	}
	var persisted aipruntime.ExecutionResult
	data, err := os.ReadFile(resultPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.State != contract.StateNeedsHumanReview || persisted.StopReason != "l1-stop" || len(persisted.Attempts) != 1 {
		t.Fatalf("execution artifact did not preserve terminal evidence: %+v", persisted)
	}
	receiptData, err := os.ReadFile(filepath.Join(artifactsDir, "verification-receipt.json"))
	if err != nil {
		t.Fatal(err)
	}
	var receipt aipruntime.VerificationReceipt
	if err := json.Unmarshal(receiptData, &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.State != contract.StateNeedsHumanReview || receipt.StopReason != "l1-stop" || receipt.HarnessVerified {
		t.Fatalf("verification artifact overclaimed failure: %+v", receipt)
	}
}
