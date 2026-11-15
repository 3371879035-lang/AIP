package work

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func snapshotRecords(t testing.TB) (*Governor, TaskContractRevision, RunRecord, AttemptRecord) {
	t.Helper()
	g := NewGovernor()
	root := t.TempDir()
	contract, err := g.NewTaskContractRevisionWithInputs("run-snapshot", 1, ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"report exists"},
		Constraints: []string{"offline"}, NonGoals: []string{"deployment"},
		UnresolvedDecisions: []string{"report title"},
	}, []InputArtifact{{ID: "input-0001", Path: filepath.Join(root, "source.txt"),
		DisplayName: "source.txt", SHA256: "sha256:" + strings.Repeat("a", 64)}}, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	run, err := g.NewRun(NewRunParams{ID: contract.RunID(), ContractRevision: contract,
		AuthorityGrantID: "grant-original", CandidateWorkspaceRoot: root, CreatedAt: contract.CreatedAt()})
	if err != nil {
		t.Fatal(err)
	}
	run.checkpointIDs = []string{"checkpoint-original"}
	run.deliveryRecordIDs = []string{"delivery-original"}
	attempt, err := g.NewAttempt(run, 1, run.CreatedAt())
	if err != nil {
		t.Fatal(err)
	}
	attempt, err = g.FailAttempt(run, attempt, "tool failed", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	return g, contract, run, attempt
}

func snapshotJSON(t testing.TB, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWorkRecordSnapshotsRemainIsolated(t *testing.T) {
	g, contract, run, attempt := snapshotRecords(t)
	contractData, runData, attemptData := snapshotJSON(t, contract), snapshotJSON(t, run), snapshotJSON(t, attempt)
	restoredContract, err := g.RestoreTaskContractRevision(contractData)
	if err != nil {
		t.Fatal(err)
	}
	restoredRun, err := g.RestoreRun(runData)
	if err != nil {
		t.Fatal(err)
	}
	restoredAttempt, err := g.RestoreAttempt(attemptData)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []TaskContractRevision{contract, restoredContract} {
		draft := record.Draft()
		for _, values := range [][]string{draft.ObservableResults, draft.Constraints, draft.NonGoals, draft.UnresolvedDecisions} {
			values[0] = "caller changed this"
		}
		record.Inputs()[0].DisplayName = "caller changed input"
		if !bytes.Equal(contractData, snapshotJSON(t, record)) {
			t.Fatal("public contract snapshot changed signed meaning")
		}
	}
	for _, record := range []RunRecord{run, restoredRun} {
		for _, ids := range [][]string{record.AttemptIDs(), record.CheckpointIDs(), record.DeliveryRecordIDs()} {
			ids[0] = "caller-changed-link"
		}
		if !bytes.Equal(runData, snapshotJSON(t, record)) {
			t.Fatal("public Run snapshot changed signed links")
		}
	}
	for _, record := range []AttemptRecord{attempt, restoredAttempt} {
		*record.FinishedAt() = time.Unix(999, 0)
		if !bytes.Equal(attemptData, snapshotJSON(t, record)) {
			t.Fatal("public Attempt finish time changed signed result")
		}
	}
	// Separate decodes own their storage; neither original records nor input
	// bytes may become a back door into recovered work.
	restoredContract.draft.Constraints[0] = "private mutation"
	restoredContract.inputs[0].DisplayName = "private mutation"
	restoredRun.attemptIDs[0] = "private-mutation"
	*restoredAttempt.finishedAt = time.Unix(999, 0)
	if !bytes.Equal(contractData, snapshotJSON(t, contract)) || !bytes.Equal(runData, snapshotJSON(t, run)) ||
		!bytes.Equal(attemptData, snapshotJSON(t, attempt)) {
		t.Fatal("restored storage aliases original records")
	}
	secondContract, err := g.RestoreTaskContractRevision(contractData)
	if err != nil {
		t.Fatal(err)
	}
	secondRun, err := g.RestoreRun(runData)
	if err != nil {
		t.Fatal(err)
	}
	secondAttempt, err := g.RestoreAttempt(attemptData)
	if err != nil {
		t.Fatal(err)
	}
	clear(contractData)
	clear(runData)
	clear(attemptData)
	if secondContract.Draft().Constraints[0] != "offline" || secondRun.AttemptIDs()[0] != "attempt-0001" ||
		secondAttempt.FinishedAt().Unix() != 101 {
		t.Fatal("serialized bytes or another restore aliases recovered records")
	}
}

func TestContractEncodingMatchesSnapshotFormat(t *testing.T) {
	g, record, _, _ := snapshotRecords(t)
	for _, empty := range []bool{false, true} {
		if empty {
			record.draft.Constraints = []string{}
			record.draft.NonGoals = nil
			record.draft.UnresolvedDecisions = []string{}
			record.inputs = []InputArtifact{}
		}
		identityData := snapshotJSON(t, contractIdentityWire{GovernorID: record.owner.ID(), RunID: record.runID,
			Revision: record.revision, Draft: *record.draft.Clone(), Inputs: cloneInputs(record.inputs), CreatedAt: record.createdAt})
		// Compute the historical identity independently of contractIdentity.
		digest := sha256.Sum256(identityData)
		record.identity = "sha256:" + hex.EncodeToString(digest[:])
		legacy := contractWire{GovernorID: record.owner.ID(), ID: record.id, Identity: record.identity, RunID: record.runID,
			Revision: record.revision, Draft: *record.draft.Clone(), Inputs: cloneInputs(record.inputs), CreatedAt: record.createdAt}
		legacy.AuthTag = signWire(record.owner, legacy)
		want := snapshotJSON(t, legacy)
		if !bytes.Equal(want, snapshotJSON(t, record)) {
			t.Fatal("contract encoding changed from the snapshot-based format")
		}
		restored, err := g.RestoreTaskContractRevision(want)
		if err != nil || !bytes.Equal(want, snapshotJSON(t, restored)) {
			t.Fatalf("historical contract no longer restores unchanged: %v", err)
		}
	}
}

func TestRunAndAttemptEncodingMatchesSnapshotFormat(t *testing.T) {
	g, _, run, attempt := snapshotRecords(t)
	for _, links := range [][]string{{"linked-original"}, {}, nil} {
		run.checkpointIDs, run.deliveryRecordIDs = links, links
		legacy := run.unsignedWire()
		legacy.AttemptIDs = run.AttemptIDs()
		legacy.CheckpointIDs = run.CheckpointIDs()
		legacy.DeliveryRecordIDs = run.DeliveryRecordIDs()
		legacy.AuthTag = signWire(run.owner, legacy)
		want := snapshotJSON(t, legacy)
		if !bytes.Equal(want, snapshotJSON(t, run)) {
			t.Fatal("Run encoding changed from the snapshot-based format")
		}
		restored, err := g.RestoreRun(want)
		if err != nil || !bytes.Equal(want, snapshotJSON(t, restored)) {
			t.Fatalf("historical Run no longer restores unchanged: %v", err)
		}
	}
	for _, running := range []bool{false, true} {
		if running {
			attempt.finishedAt, attempt.failure, attempt.predecessorTag = nil, "", ""
			attempt.status, attempt.version = AttemptRunning, 1
		}
		legacy := attempt.unsignedWire()
		legacy.FinishedAt = attempt.FinishedAt()
		legacy.AuthTag = signWire(attempt.owner, legacy)
		want := snapshotJSON(t, legacy)
		if !bytes.Equal(want, snapshotJSON(t, attempt)) {
			t.Fatal("Attempt encoding changed from the snapshot-based format")
		}
		restored, err := g.RestoreAttempt(want)
		if err != nil || !bytes.Equal(want, snapshotJSON(t, restored)) {
			t.Fatalf("historical Attempt no longer restores unchanged: %v", err)
		}
	}
}

func TestWorkWirePreparationDoesNotCopyOwnedData(t *testing.T) {
	_, _, run, attempt := snapshotRecords(t)
	for _, count := range []int{1, 1024} {
		run.attemptIDs = make([]string, count)
		allocations := testing.AllocsPerRun(100, func() {
			wire := run.unsignedWire()
			runtime.KeepAlive(wire)
		})
		if allocations != 0 {
			t.Errorf("preparing %d existing Run links allocated %.0f redundant snapshots", count, allocations)
		}
	}
	if allocations := testing.AllocsPerRun(100, func() {
		wire := attempt.unsignedWire()
		runtime.KeepAlive(wire)
	}); allocations != 0 {
		t.Errorf("preparing existing Attempt finish time allocated %.0f redundant snapshots", allocations)
	}
}
