package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestGraphExecutorRestoreRunSnapshotRestoresCandidateAndLedger(t *testing.T) {
	artifacts := t.TempDir()
	patch := []byte("diff --git a/main.go b/main.go\n")
	name := "attempt-1.patch"
	if err := os.WriteFile(filepath.Join(artifacts, name), patch, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(patch)
	hash := hex.EncodeToString(sum[:])
	ledger := graph.BuilderAttemptLedgerSnapshot{
		Version: graph.ExecutionStateVersion, Limit: 3,
		Reservations: []graph.BuilderAttemptReservation{{Attempt: 1, Reason: "graph-node:builder"}},
	}
	checkpoint := &graph.CandidateCheckpoint{
		Version: graph.ExecutionStateVersion, Attempt: 1, PatchArtifact: name,
		CumulativePatchSHA256: hash, VerificationStatus: "pending",
	}
	activity := aipruntime.ActivityRunnerSnapshot{Version: aipruntime.ActivityRunnerSnapshotVersion}
	state, err := json.Marshal(runNodeExecutorSnapshot{Version: runNodeExecutorSnapshotVersion, Activity: &activity})
	if err != nil {
		t.Fatal(err)
	}

	executor := newRunNodeExecutor(aipruntime.ExecutionRequest{ArtifactsDir: artifacts})
	defer executor.Close()
	if err := executor.RestoreRunSnapshot(graph.RunSnapshot{
		Graph: graph.GraphInstance{}, AttemptLedger: ledger,
		CandidateCheckpoint: checkpoint, ActivityState: state,
	}); err != nil {
		t.Fatal(err)
	}
	restored, ok := executor.request.CandidateStore.Current()
	if !ok || !bytes.Equal(restored.CumulativePatch, patch) {
		t.Fatalf("candidate patch was not restored: ok=%v checkpoint=%#v", ok, restored)
	}
	reservation, ok := executor.request.AttemptLedger.Reserve("graph-node:builder")
	if !ok || reservation.Attempt != 2 {
		t.Fatalf("attempt ledger lost monotonic state: ok=%v reservation=%#v", ok, reservation)
	}
}

func TestGraphExecutorRestoreRunSnapshotRestoresHostObservedNoChangeCandidate(t *testing.T) {
	artifacts := t.TempDir()
	name := "attempt-1.patch"
	if err := os.WriteFile(filepath.Join(artifacts, name), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(nil)
	hash := hex.EncodeToString(sum[:])
	ledger := graph.BuilderAttemptLedgerSnapshot{
		Version: graph.ExecutionStateVersion, Limit: 3,
		Reservations: []graph.BuilderAttemptReservation{{Attempt: 1, Reason: "graph-node:builder"}},
	}
	checkpoint := &graph.CandidateCheckpoint{
		Version: graph.ExecutionStateVersion, Attempt: 1, PatchArtifact: name,
		CumulativePatchSHA256: hash, VerificationStatus: "pending",
	}
	activity := aipruntime.ActivityRunnerSnapshot{
		Version: aipruntime.ActivityRunnerSnapshotVersion,
		Result:  aipruntime.ExecutionResult{NoSourceChanges: true},
		BuilderAttempt: aipruntime.AttemptResult{
			Attempt: 1, WorkerSession: "worker-no-change", WorkerCall: "call-no-change",
			ScopeValid: true, CandidateCheckpoint: checkpoint,
		},
		BuilderWorkerSession: "worker-no-change", BuilderWorkerCall: "call-no-change",
		Prechecked: true, Built: true,
	}
	state, err := json.Marshal(runNodeExecutorSnapshot{Version: runNodeExecutorSnapshotVersion, Activity: &activity})
	if err != nil {
		t.Fatal(err)
	}

	executor := newRunNodeExecutor(aipruntime.ExecutionRequest{ArtifactsDir: artifacts})
	defer executor.Close()
	if err := executor.RestoreRunSnapshot(graph.RunSnapshot{
		Graph: graph.GraphInstance{}, AttemptLedger: ledger,
		CandidateCheckpoint: checkpoint, ActivityState: state,
	}); err != nil {
		t.Fatal(err)
	}
	restored, ok := executor.request.CandidateStore.Current()
	if !ok || restored.CumulativePatchSHA256 != hash || len(restored.CumulativePatch) != 0 {
		t.Fatalf("no-change checkpoint was not restored: ok=%v checkpoint=%#v", ok, restored)
	}
}

func TestGraphExecutorRestoreRunSnapshotRejectsUnsafeCandidateArtifacts(t *testing.T) {
	artifacts := t.TempDir()
	patch := []byte("candidate")
	sum := sha256.Sum256(patch)
	validHash := hex.EncodeToString(sum[:])
	ledger := graph.BuilderAttemptLedgerSnapshot{
		Version: graph.ExecutionStateVersion, Limit: 3,
		Reservations: []graph.BuilderAttemptReservation{{Attempt: 1, Reason: "graph-node:builder"}},
	}

	for _, test := range []struct {
		name       string
		artifact   string
		hash       string
		prepare    func(t *testing.T)
		wantReason string
	}{
		{
			name: "path traversal", artifact: filepath.Join("..", "outside.patch"), hash: validHash,
			wantReason: "escapes the run directory",
		},
		{
			name: "hash mismatch", artifact: "attempt-1.patch", hash: strings.Repeat("0", 64),
			prepare: func(t *testing.T) {
				if err := os.WriteFile(filepath.Join(artifacts, "attempt-1.patch"), patch, 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantReason: "hash mismatch",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.prepare != nil {
				test.prepare(t)
			}
			executor := newRunNodeExecutor(aipruntime.ExecutionRequest{ArtifactsDir: artifacts})
			defer executor.Close()
			err := executor.RestoreRunSnapshot(graph.RunSnapshot{
				AttemptLedger: ledger,
				CandidateCheckpoint: &graph.CandidateCheckpoint{
					Version: graph.ExecutionStateVersion, Attempt: 1,
					PatchArtifact: test.artifact, CumulativePatchSHA256: test.hash,
				},
			})
			if err == nil || !strings.Contains(err.Error(), test.wantReason) {
				t.Fatalf("expected %q, got %v", test.wantReason, err)
			}
		})
	}
}

func TestGraphExecutorRestoreRunSnapshotRejectsInvalidLedger(t *testing.T) {
	executor := newRunNodeExecutor(aipruntime.ExecutionRequest{})
	defer executor.Close()
	err := executor.RestoreRunSnapshot(graph.RunSnapshot{AttemptLedger: graph.BuilderAttemptLedgerSnapshot{
		Version: graph.ExecutionStateVersion, Limit: 3,
		Reservations: []graph.BuilderAttemptReservation{{Attempt: 2, Reason: "skipped-first-attempt"}},
	}})
	if err == nil || !strings.Contains(err.Error(), "sequence") {
		t.Fatalf("expected invalid ledger sequence to fail, got %v", err)
	}
}
