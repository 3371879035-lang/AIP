package runtime

import (
	"context"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

func TestVerifyActivityRetainsManualCandidateWithoutRequestingRepair(t *testing.T) {
	checkpoint := graph.CandidateCheckpoint{
		Version: graph.ExecutionStateVersion, Attempt: 1, CumulativePatchSHA256: "candidate-sha",
		ChangedPaths: []string{"result.txt"}, VerificationStatus: "pending", CumulativePatch: []byte("candidate"),
	}
	store := graph.NewCandidateCheckpointStoreFromSnapshot(&checkpoint)
	plan := contract.AcceptancePlan{Mode: contract.VerificationManual, Frozen: true}
	attempt := AttemptResult{
		Attempt: 1, WorkerSession: "worker-1", WorkerCall: "call-1", PatchSHA256: "candidate-sha",
		ChangedPaths: []string{"result.txt"}, ScopeValid: true, CandidateCheckpoint: &checkpoint,
	}
	state, err := VerifyActivity(context.Background(), VerifyActivityInput{
		Request: ExecutionRequest{AcceptancePlan: &plan, CandidateStore: store},
		Result:  ExecutionResult{CandidateCheckpoints: []graph.CandidateCheckpoint{checkpoint}},
		Attempt: attempt, Diff: []byte("candidate"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !state.HardStop || state.Outcome.NeedsRepair || state.Outcome.StopReason != "verification-unavailable" {
		t.Fatalf("manual candidate entered the repair loop: %+v", state.Outcome)
	}
	if state.Result.State != contract.StateNeedsHumanReview || string(state.Result.FinalDiff) != "candidate" || len(state.Result.Attempts) != 1 {
		t.Fatalf("manual candidate was not retained: %+v", state.Result)
	}
	if state.Attempt.CandidateCheckpoint == nil || state.Attempt.CandidateCheckpoint.VerificationStatus != "unverified" {
		t.Fatalf("candidate checkpoint was not marked unverified: %+v", state.Attempt.CandidateCheckpoint)
	}
	current, ok := store.Current()
	if !ok || current.VerificationStatus != "unverified" {
		t.Fatalf("Host candidate store was not updated: %+v, ok=%t", current, ok)
	}
}
