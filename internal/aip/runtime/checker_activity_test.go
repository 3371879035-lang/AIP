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
