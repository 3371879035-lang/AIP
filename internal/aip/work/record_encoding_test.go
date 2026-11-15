package work

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRunEncodingPreservesRecoveryAndAuthenticationFields(t *testing.T) {
	g := NewGovernor()
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, status := range []RunStatus{RunRunning, RunBlocked, RunCompleted, RunFailed, RunCancelled} {
		t.Run(string(status), func(t *testing.T) {
			root := t.TempDir()
			run := RunRecord{
				owner: g.identity, id: "run-encoding", lineageID: "lineage-original",
				contractRevisionID: "task-contract-0001", contractIdentity: digest, authorityGrantID: "grant-original",
				conversationID: "conversation-original", requestID: "request-original", requestHash: digest,
				turnID: "turn-original", understandingID: "understanding-original",
				actionRequestID: "request-continue", actionRequestHash: digest, actionTurnID: "turn-continue",
				attemptIDs: []string{"attempt-0001", "attempt-0002"}, checkpointIDs: []string{"checkpoint-original"},
				deliveryRecordIDs: []string{"delivery-original"}, acceptanceID: "acceptance-original",
				sourceWorkspace: filepath.Join(root, "source"), candidateWorkspaceRoot: filepath.Join(root, "candidates"),
				createdAt: time.Unix(100, 0).UTC(), updatedAt: time.Unix(101, 0).UTC(),
				version: 3, predecessorTag: digest, status: status,
			}
			if status == RunBlocked {
				run.blockReason = "waiting for environment"
			}
			if status == RunFailed || status == RunCancelled {
				run.terminalReason = "work ended"
			}
			data, err := json.Marshal(run)
			if err != nil {
				t.Fatal(err)
			}
			checkRecordAuthentication(t, data, run.authenticationTag(), func(data []byte) error {
				_, err := g.RestoreRun(data)
				return err
			})
			restored, err := g.RestoreRun(data)
			if err != nil || !reflect.DeepEqual(run, restored) {
				t.Fatalf("Run lost persisted fields: error=%v\nwant=%+v\ngot=%+v", err, run, restored)
			}
		})
	}
}

func TestAttemptEncodingPreservesResultAndAuthenticationFields(t *testing.T) {
	g := NewGovernor()
	digest := "sha256:" + strings.Repeat("b", 64)
	for _, status := range []AttemptStatus{AttemptRunning, AttemptFailed, AttemptInterrupted, AttemptSucceeded} {
		t.Run(string(status), func(t *testing.T) {
			attempt := AttemptRecord{
				owner: g.identity, id: "attempt-0002", runID: "run-encoding", runLineageID: "lineage-original", sequence: 2,
				contractRevisionID: "task-contract-0001", contractIdentity: digest, authorityGrantID: "grant-original",
				requestID: "request-continue", requestHash: digest, turnID: "turn-continue",
				startedAt: time.Unix(100, 0).UTC(), version: 1, status: status,
			}
			if status != AttemptRunning {
				finished := time.Unix(101, 0).UTC()
				attempt.finishedAt, attempt.version, attempt.predecessorTag = &finished, 2, digest
			}
			switch status {
			case AttemptFailed:
				attempt.failure = "implementation failed"
			case AttemptInterrupted:
				attempt.interruption = "user stopped work"
			case AttemptSucceeded:
				attempt.candidateID, attempt.candidateHash = "candidate-original", digest
			}
			data, err := json.Marshal(attempt)
			if err != nil {
				t.Fatal(err)
			}
			checkRecordAuthentication(t, data, attempt.authenticationTag(), func(data []byte) error {
				_, err := g.RestoreAttempt(data)
				return err
			})
			restored, err := g.RestoreAttempt(data)
			if err != nil || !reflect.DeepEqual(attempt, restored) {
				t.Fatalf("Attempt lost persisted fields: error=%v\nwant=%+v\ngot=%+v", err, attempt, restored)
			}
		})
	}
}

func checkRecordAuthentication(t *testing.T, data []byte, predecessorTag string, restore func([]byte) error) {
	t.Helper()
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	var persistedTag string
	if err := json.Unmarshal(wire["auth_tag"], &persistedTag); err != nil || persistedTag == "" || persistedTag != predecessorTag {
		t.Fatalf("persisted tag %q does not match successor reference %q: %v", persistedTag, predecessorTag, err)
	}
	for field, original := range wire {
		wire[field] = json.RawMessage(`"tampered"`)
		if field == "version" {
			wire[field] = json.RawMessage(`99`)
		}
		changed, err := json.Marshal(wire)
		wire[field] = original
		if err != nil {
			t.Fatal(err)
		}
		if err := restore(changed); err == nil {
			t.Fatalf("accepted tampered %s", field)
		} else if field == "version" && !strings.Contains(err.Error(), "authentication failed") {
			t.Fatalf("version tampering did not fail authentication: %v", err)
		}
	}
}
