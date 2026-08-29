package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

func TestActivityRunnerSnapshotRedactsPrivateTranscripts(t *testing.T) {
	runner := &ActivityRunner{
		result: ExecutionResult{Attempts: []AttemptResult{{
			Attempt: 1, WorkerTranscript: "private-worker-reasoning",
			CheckerReview: contract.CheckReview{RawResponse: "private-checker-response", Transcript: "private-checker-transcript"},
		}}},
		builder: BuilderActivityState{
			Attempt:    AttemptResult{Attempt: 1, WorkerTranscript: "builder-copy"},
			Worker:     WorkerResult{SessionID: "worker-session", CallID: "worker-call", Transcript: "worker-port-transcript"},
			DiffSHA256: "candidate-hash",
		},
		prechecked: true,
		built:      true,
	}

	snapshot := runner.Snapshot()
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(data)
	for _, secret := range []string{"private-worker-reasoning", "private-checker-response", "private-checker-transcript", "builder-copy", "worker-port-transcript"} {
		if strings.Contains(encoded, secret) {
			t.Fatalf("activity snapshot leaked %q: %s", secret, encoded)
		}
	}
	if snapshot.BuilderWorkerSession != "worker-session" || snapshot.BuilderWorkerCall != "worker-call" {
		t.Fatalf("worker boundary identity was not preserved: %#v", snapshot)
	}
}

func TestRestoreActivityRunnerRejectsInconsistentPhaseState(t *testing.T) {
	_, err := RestoreActivityRunner(ExecutionRequest{}, ActivityRunnerSnapshot{
		Version: ActivityRunnerSnapshotVersion,
		Built:   true,
	}, []byte("patch"))
	if err == nil || !strings.Contains(err.Error(), "without precheck") {
		t.Fatalf("expected inconsistent phase state to fail, got %v", err)
	}
}

func TestRestoreActivityRunnerRequiresCandidateForBuiltState(t *testing.T) {
	_, err := RestoreActivityRunner(ExecutionRequest{}, ActivityRunnerSnapshot{
		Version:    ActivityRunnerSnapshotVersion,
		Prechecked: true,
		Built:      true,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "candidate patch") {
		t.Fatalf("expected missing candidate patch to fail, got %v", err)
	}
}

func TestRestoreActivityRunnerAllowsHostObservedNoChangeCandidate(t *testing.T) {
	checkpoint := &graph.CandidateCheckpoint{
		Version: graph.ExecutionStateVersion, Attempt: 1, PatchArtifact: "attempt-1.patch",
		CumulativePatchSHA256: noSourceChangesSHA256, VerificationStatus: "pending",
	}
	snapshot := ActivityRunnerSnapshot{
		Version: ActivityRunnerSnapshotVersion,
		Result:  ExecutionResult{NoSourceChanges: true},
		BuilderAttempt: AttemptResult{
			Attempt: 1, WorkerSession: "worker-no-change", WorkerCall: "call-no-change",
			ScopeValid: true, CandidateCheckpoint: checkpoint,
		},
		BuilderWorkerSession: "worker-no-change", BuilderWorkerCall: "call-no-change",
		Prechecked: true, Built: true,
	}
	restored, err := RestoreActivityRunner(ExecutionRequest{}, snapshot, nil)
	if err != nil {
		t.Fatalf("restore Host-observed no-change candidate: %v", err)
	}
	if !restored.built || !restored.result.NoSourceChanges || restored.builder.Attempt.CandidateCheckpoint == nil {
		t.Fatalf("restored no-change candidate = %+v", restored.builder)
	}
}

func TestActivityRunnerReadOnlyRuntimeDoesNotReserveBuilderAttempt(t *testing.T) {
	ledger := graph.NewBuilderAttemptLedger(3)
	scope := contract.ScopeProposal{ReadPaths: []string{"probe.py"}, CommandIDs: []string{"local-probe"}}
	runner := &ActivityRunner{
		request:    ExecutionRequest{AuthorityScope: scope, AttemptLedger: ledger},
		precheck:   PrecheckActivityState{AuthorityScope: scope},
		prechecked: true,
	}

	outcome, err := runner.RunReadOnlyRuntime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Passed || outcome.Attempt != 0 || outcome.StopReason != "read-only-runtime-ready" {
		t.Fatalf("read-only runtime outcome = %#v", outcome)
	}
	if got := ledger.Snapshot(); len(got.Reservations) != 0 {
		t.Fatalf("read-only runtime reserved Builder attempts: %#v", got)
	}
	if !runner.built || !runner.readOnlyRuntime || !runner.result.NoSourceChanges || runner.builder.Attempt.Attempt != 0 || runner.builder.Worker.SessionID != "host-read-only-runtime" {
		t.Fatalf("read-only runtime builder state = %#v", runner.builder)
	}

	snapshot := runner.Snapshot()
	if !snapshot.ReadOnlyRuntime || !snapshot.Built {
		t.Fatalf("read-only runtime snapshot = %#v", snapshot)
	}
	restored, err := RestoreActivityRunner(runner.request, snapshot, nil)
	if err != nil {
		t.Fatalf("restore read-only runtime snapshot: %v", err)
	}
	if !restored.readOnlyRuntime || !restored.built || !restored.result.NoSourceChanges || restored.builder.Attempt.Attempt != 0 {
		t.Fatalf("restored read-only runtime = %#v", restored)
	}
}

func TestActivityRunnerReadOnlyRuntimeRejectsFrozenWriteAuthority(t *testing.T) {
	runner := &ActivityRunner{
		precheck:   PrecheckActivityState{AuthorityScope: contract.ScopeProposal{ReadPaths: []string{"probe.py"}, WritePaths: []string{"probe.py"}}},
		prechecked: true,
	}
	if _, err := runner.RunReadOnlyRuntime(context.Background()); err == nil || !strings.Contains(err.Error(), "write authority") {
		t.Fatalf("read-only runtime accepted frozen write scope: %v", err)
	}
}
