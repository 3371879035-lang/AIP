package runtime

import (
	"context"
	"testing"

	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
)

type mechanicalSkipPanicChecker struct{}

func (mechanicalSkipPanicChecker) Review(context.Context, checker.Input) (contract.CheckReview, error) {
	panic("fresh checker must not be invoked for a mechanical skip")
}

func TestCheckerActivityRecordsMechanicalSkipWithoutCallingChecker(t *testing.T) {
	state, err := CheckerActivity(context.Background(), CheckerActivityInput{
		Request: ExecutionRequest{CheckerMode: CheckerModeMechanicalSkip, Checker: mechanicalSkipPanicChecker{}},
		Attempt: AttemptResult{Attempt: 1, ScopeValid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !state.Passed || state.Outcome.Evidence == nil || state.Attempt.Checker.Verdict != string(CheckerModeMechanicalSkip) {
		t.Fatalf("mechanical skip was not recorded: %#v", state)
	}
	if state.Outcome.Evidence.CheckerVerdict != string(CheckerModeMechanicalSkip) || !state.Attempt.TechnicalPass {
		t.Fatalf("mechanical skip did not publish a truthful checker gate: %#v", state.Outcome.Evidence)
	}
}

func TestCheckerActivityFreshContextWithoutCheckerFailsClosed(t *testing.T) {
	state, err := CheckerActivity(context.Background(), CheckerActivityInput{
		Request: ExecutionRequest{CheckerMode: CheckerModeFreshContext},
		Result: ExecutionResult{
			State:       contract.StateExecuting,
			NodeResults: newNodeResults(),
		},
		Attempt: AttemptResult{Attempt: 1, ScopeValid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if state.Passed || !state.HardStop {
		t.Fatalf("missing fresh checker must fail closed: %#v", state)
	}
	if state.Result.State != contract.StateNeedsHumanReview || state.Result.StopReason != "fresh-context-checker-unavailable" {
		t.Fatalf("missing fresh checker produced the wrong terminal state: %#v", state.Result)
	}
	if len(state.Result.Attempts) != 1 || state.Result.Attempts[0].Attempt != 1 {
		t.Fatalf("current attempt was not retained: %#v", state.Result.Attempts)
	}
	if state.Attempt.TechnicalPass || state.Attempt.Checker.Verdict != "" {
		t.Fatalf("missing checker fabricated technical evidence: %#v", state.Attempt)
	}
	if state.Outcome.Passed || state.Outcome.StopReason != "fresh-context-checker-unavailable" || state.Outcome.Evidence == nil {
		t.Fatalf("missing checker did not publish a failed outcome: %#v", state.Outcome)
	}
	foundBlockedReview := false
	for _, node := range state.Result.NodeResults {
		if node.Kind == "review" {
			foundBlockedReview = node.Status == "blocked" && node.Attempt == 1
			break
		}
	}
	if !foundBlockedReview {
		t.Fatalf("review node was not blocked: %#v", state.Result.NodeResults)
	}
}
