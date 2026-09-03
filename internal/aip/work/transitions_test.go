package work_test

import (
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
