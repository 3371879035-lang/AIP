package runtime

import (
	"encoding/json"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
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
