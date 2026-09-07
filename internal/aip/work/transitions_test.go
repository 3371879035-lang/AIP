package work_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"reasonix/internal/aip/work"
)

func TestAttemptFailureDoesNotFailRun(t *testing.T) {
	governor := work.NewGovernor()
	run := newRun(t, governor, "run-1")
	attempt, err := governor.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatalf("NewAttempt: %v", err)
	}
	failed, err := governor.FailAttempt(run, attempt, "worker returned an error", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatalf("FailAttempt: %v", err)
	}
	if failed.Status() != work.AttemptFailed || failed.Version() != 2 || run.Status() != work.RunRunning {
		t.Fatalf("attempt/run status = %s/%s", failed.Status(), run.Status())
	}
}

func createCandidateForAttempt(t *testing.T, run work.RunRecord, attempt work.AttemptRecord) work.Candidate {
	t.Helper()
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "result.txt"), []byte("candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	return candidate
}

func TestInterruptedAttemptPausesWithoutBecomingFailure(t *testing.T) {
	governor := work.NewGovernor()
	run := newRun(t, governor, "run-1")
	attempt, err := governor.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	interrupted, err := governor.InterruptAttempt(run, attempt, "process ended before execution completed", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatalf("InterruptAttempt: %v", err)
	}
	if interrupted.Status() != work.AttemptInterrupted || interrupted.Interruption() == "" || interrupted.Failure() != "" {
		t.Fatalf("interrupted Attempt = status %q, interruption %q, failure %q", interrupted.Status(), interrupted.Interruption(), interrupted.Failure())
	}
	if err := work.ValidateAttemptSuccessor(attempt, interrupted); err != nil {
		t.Fatalf("interruption is not a valid Attempt successor: %v", err)
	}
}

func TestResumeRunAppendsOneAttemptWithoutChangingIdentity(t *testing.T) {
	owner := work.NewGovernor()
	run := newRun(t, owner, "run-1")
	blocked, err := owner.BlockRun(run, "execution unavailable", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	resumed, next, err := owner.ResumeRun(blocked, time.Unix(102, 0).UTC())
	if err != nil {
		t.Fatalf("ResumeRun: %v", err)
	}
	if resumed.ID() != blocked.ID() || resumed.LineageID() != blocked.LineageID() ||
		resumed.ContractRevisionID() != blocked.ContractRevisionID() ||
		resumed.AuthorityGrantID() != blocked.AuthorityGrantID() {
		t.Fatalf("resume changed immutable identity: before=%+v after=%+v", blocked, resumed)
	}
	if resumed.Status() != work.RunRunning || resumed.BlockReason() != "" ||
		!reflect.DeepEqual(resumed.AttemptIDs(), []string{"attempt-0001", "attempt-0002"}) {
		t.Fatalf("resumed Run = %+v", resumed)
	}
	if next.ID() != "attempt-0002" || next.Sequence() != 2 || next.Status() != work.AttemptRunning {
		t.Fatalf("next Attempt = %+v", next)
	}
	if _, _, err := owner.ResumeRun(run, time.Unix(102, 0).UTC()); err == nil {
		t.Fatal("running Run resumed")
	}
	if _, _, err := owner.ResumeRun(resumed, time.Unix(103, 0).UTC()); err == nil {
		t.Fatal("already resumed Run appended another Attempt")
	}
}

func TestResumeVerificationKeepsSucceededAttempt(t *testing.T) {
	owner := work.NewGovernor()
	run := newRun(t, owner, "run-1")
	attempt, err := owner.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	candidate := createCandidateForAttempt(t, run, attempt)
	succeeded, err := owner.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := owner.BlockRun(run, "verification was interrupted", time.Unix(102, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := owner.ResumeVerification(blocked, succeeded, time.Unix(103, 0).UTC())
	if err != nil {
		t.Fatalf("ResumeVerification: %v", err)
	}
	if resumed.Status() != work.RunRunning || !reflect.DeepEqual(resumed.AttemptIDs(), blocked.AttemptIDs()) {
		t.Fatalf("resumed verification Run = %+v", resumed)
	}
	if err := work.ValidateRunSuccessor(blocked, resumed); err != nil {
		t.Fatalf("resumed verification is not a valid Run successor: %v", err)
	}
}

func TestRunCompletionRequiresOwnedAcceptanceReference(t *testing.T) {
	governor := work.NewGovernor()
	run := newRun(t, governor, "run-1")
	completed, err := governor.CompleteRun(run, "acceptance-1", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status() != work.RunCompleted || completed.AcceptanceID() != "acceptance-1" {
		t.Fatalf("completed Run = %s/%q", completed.Status(), completed.AcceptanceID())
	}
	if _, err := governor.CompleteRun(run, "", time.Unix(101, 0).UTC()); err == nil {
		t.Fatal("Run completed without an Acceptance reference")
	}
	if _, err := work.NewGovernor().CompleteRun(run, "acceptance-1", time.Unix(101, 0).UTC()); err == nil {
		t.Fatal("foreign Governor completed the Run")
	}
}

func TestAttemptMayStartAfterRunAndStillFinish(t *testing.T) {
	governor := work.NewGovernor()
	run := newRun(t, governor, "run-1")
	attempt, err := governor.NewAttempt(run, 1, time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatalf("NewAttempt: %v", err)
	}
	failed, err := governor.FailAttempt(run, attempt, "worker failed", time.Unix(102, 0).UTC())
	if err != nil {
		t.Fatalf("FailAttempt: %v", err)
	}
	if failed.Status() != work.AttemptFailed {
		t.Fatalf("Attempt status = %s", failed.Status())
	}
}

func TestForeignGovernorCannotTransitionRunOrAttempt(t *testing.T) {
	owner := work.NewGovernor()
	foreign := work.NewGovernor()
	run := newRun(t, owner, "run-1")
	attempt, err := owner.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := foreign.BlockRun(run, "forged", time.Unix(101, 0).UTC()); err == nil {
		t.Fatal("foreign Governor blocked the Run")
	}
	if _, err := foreign.FailAttempt(run, attempt, "forged", time.Unix(101, 0).UTC()); err == nil {
		t.Fatal("foreign Governor failed the Attempt")
	}
}

func TestTransitionsRejectTimeGoingBackwards(t *testing.T) {
	owner := work.NewGovernor()
	run := newRun(t, owner, "run-1")
	if _, err := owner.BlockRun(run, "blocked", time.Unix(99, 0).UTC()); err == nil {
		t.Fatal("Run transition accepted an earlier timestamp")
	}
	attempt, err := owner.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := owner.FailAttempt(run, attempt, "failed", time.Unix(99, 0).UTC()); err == nil {
		t.Fatal("Attempt transition accepted an earlier timestamp")
	}
}

func TestGovernorCancelsRunningAndBlockedRuns(t *testing.T) {
	for _, test := range []struct {
		name         string
		blockedFirst bool
	}{
		{name: "running"},
		{name: "blocked", blockedFirst: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			owner := work.NewGovernor()
			run := newRun(t, owner, "run-1")
			if test.blockedFirst {
				var err error
				run, err = owner.BlockRun(run, "waiting for user", time.Unix(101, 0).UTC())
				if err != nil {
					t.Fatal(err)
				}
			}
			cancelled, err := owner.CancelRun(run, "cancelled by user", time.Unix(102, 0).UTC())
			if err != nil {
				t.Fatalf("CancelRun: %v", err)
			}
			if cancelled.Status() != work.RunCancelled || cancelled.TerminalReason() != "cancelled by user" || cancelled.BlockReason() != "" {
				t.Fatalf("cancelled Run = status %q, terminal %q, block %q", cancelled.Status(), cancelled.TerminalReason(), cancelled.BlockReason())
			}
			if err := work.ValidateRunSuccessor(run, cancelled); err != nil {
				t.Fatalf("cancelled Run is not a valid successor: %v", err)
			}
			if _, err := owner.CancelRun(cancelled, "again", time.Unix(103, 0).UTC()); err == nil {
				t.Fatal("terminal Run was cancelled twice")
			}
		})
	}
}
