package work_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/recordauth"
	"reasonix/internal/aip/work"
)

func TestTaskContractDraftSnapshotsPreserveAuthenticatedMeaning(t *testing.T) {
	governor := work.NewGovernor()
	draft := work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"report exists"},
		Constraints: []string{"stay offline"}, NonGoals: []string{"no deployment"},
		UnresolvedDecisions: []string{"choose a title"},
	}
	record, err := governor.NewTaskContractRevision("run-1", 1, draft, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	original := mustJSON(t, record)
	for _, snapshot := range []work.ContractDraft{draft, record.Draft()} {
		for _, values := range [][]string{snapshot.ObservableResults, snapshot.Constraints, snapshot.NonGoals, snapshot.UnresolvedDecisions} {
			values[0] = "caller changed this"
		}
	}
	if !bytes.Equal(original, mustJSON(t, record)) {
		t.Fatal("caller changed authenticated meaning through input or returned draft")
	}
	restored, err := governor.RestoreTaskContractRevision(original)
	if err != nil || restored.Identity() != record.Identity() || !bytes.Equal(original, mustJSON(t, restored)) {
		t.Fatalf("draft serialization or identity changed after restore: %v", err)
	}
}

func newContract(t *testing.T, governor *work.Governor, runID string) work.TaskContractRevision {
	t.Helper()
	record, err := governor.NewTaskContractRevision(runID, 1, work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
	}, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatalf("NewTaskContractRevision: %v", err)
	}
	return record
}

func newRun(t *testing.T, governor *work.Governor, runID string) work.RunRecord {
	t.Helper()
	run, err := governor.NewRun(work.NewRunParams{
		ID: runID, ContractRevision: newContract(t, governor, runID), AuthorityGrantID: "authority-0001",
		CandidateWorkspaceRoot: t.TempDir(), CreatedAt: time.Unix(100, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("NewRun: %v", err)
	}
	return run
}

func TestRunRecordExposesCopiesAndLinksOnly(t *testing.T) {
	governor := work.NewGovernor()
	run := newRun(t, governor, "run-1")
	if run.ContractRevisionID() != "task-contract-0001" || run.AuthorityGrantID() != "authority-0001" {
		t.Fatalf("run links are wrong")
	}
	ids := run.AttemptIDs()
	ids[0] = "forged"
	if run.AttemptIDs()[0] != "attempt-0001" {
		t.Fatal("caller mutated Run attempt links through an accessor")
	}
	if run.Status() != work.RunRunning || run.Version() != 1 {
		t.Fatalf("new run status/version = %s/%d", run.Status(), run.Version())
	}
}

func TestTaskContractIdentityBindsCompleteMeaning(t *testing.T) {
	governor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	first, err := governor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	second, err := governor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
		Goal: "delete the project", ObservableResults: []string{"the project is gone"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID() != second.ID() {
		t.Fatal("display revision IDs should remain stable")
	}
	if first.Identity() == second.Identity() {
		t.Fatal("different contract meaning shared one immutable identity")
	}
}

func TestTaskContractPersistsInputsAndReturnsCopies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brief.txt")
	if err := os.WriteFile(path, []byte("brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	governor := work.NewGovernor()
	contract, err := governor.NewTaskContractRevisionWithInputs("run-1", 1, work.ContractDraft{
		Goal: "use the brief", ObservableResults: []string{"the result exists"},
	}, inputs, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	restored, err := governor.RestoreTaskContractRevision(mustJSON(t, contract))
	if err != nil {
		t.Fatal(err)
	}
	got := restored.Inputs()
	if len(got) != 1 || got[0] != inputs[0] {
		t.Fatalf("restored inputs = %+v", got)
	}
	got[0].Path = t.TempDir()
	if restored.Inputs()[0].Path != path {
		t.Fatal("input accessor mutated the authenticated Task Contract")
	}

	wire := map[string]any{}
	if err := json.Unmarshal(mustJSON(t, contract), &wire); err != nil {
		t.Fatal(err)
	}
	wireInputs := wire["inputs"].([]any)
	wireInputs[0].(map[string]any)["sha256"] = "sha256:" + strings.Repeat("0", 64)
	if _, err := governor.RestoreTaskContractRevision(mustJSON(t, wire)); err == nil {
		t.Fatal("tampered input digest passed Task Contract authentication")
	}
}

func TestInitialContractCannotSkipRevisionOne(t *testing.T) {
	governor := work.NewGovernor()
	_, err := governor.NewTaskContractRevision("run-1", 2, work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
	}, time.Unix(100, 0).UTC())
	if err == nil {
		t.Fatal("initial work accepted a Task Contract without revision 1")
	}
}

func TestWorkRecordsRejectPublicJSONInjection(t *testing.T) {
	governor := work.NewGovernor()
	run := newRun(t, governor, "run-1")
	data, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	var injected work.RunRecord
	if err := json.Unmarshal(data, &injected); err == nil {
		t.Fatal("public JSON decoding bypassed the Governor")
	}
	restored, err := governor.RestoreRun(data)
	if err != nil {
		t.Fatalf("RestoreRun: %v", err)
	}
	if restored.Status() != work.RunRunning || restored.ID() != "run-1" {
		t.Fatalf("restored run = %s/%s", restored.ID(), restored.Status())
	}

	forged := append(data[:len(data)-1], []byte(`,"worker_completed":true}`)...)
	if _, err := governor.RestoreRun(forged); err == nil {
		t.Fatal("Governor accepted an unknown worker-owned completion field")
	}
}

func TestGovernorRejectsAuthenticatedRecordTampering(t *testing.T) {
	governor := work.NewGovernor()
	run := newRun(t, governor, "run-1")
	attempt, err := governor.NewAttempt(run, 1, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}

	runWire := map[string]any{}
	if err := json.Unmarshal(mustJSON(t, run), &runWire); err != nil {
		t.Fatal(err)
	}
	runWire["status"] = "completed"
	runWire["acceptance_id"] = "forged"
	if _, err := governor.RestoreRun(mustJSON(t, runWire)); err == nil {
		t.Fatal("same Governor restored a tampered completed Run")
	}

	attemptWire := map[string]any{}
	if err := json.Unmarshal(mustJSON(t, attempt), &attemptWire); err != nil {
		t.Fatal(err)
	}
	attemptWire["status"] = "succeeded"
	attemptWire["version"] = float64(2)
	attemptWire["candidate_id"] = "candidate-forged"
	attemptWire["finished_at"] = time.Unix(101, 0).UTC()
	if _, err := governor.RestoreAttempt(mustJSON(t, attemptWire)); err == nil {
		t.Fatal("same Governor restored a tampered successful Attempt")
	}
}

func TestForeignGovernorCannotOwnRestoredOrExistingRun(t *testing.T) {
	owner := work.NewGovernor()
	foreign := work.NewGovernor()
	run := newRun(t, owner, "run-1")
	if _, err := foreign.RestoreRun(mustJSON(t, run)); err == nil {
		t.Fatal("foreign Governor reclaimed a persisted Run")
	}
}

func TestUninitializedGovernorHasNoAuthority(t *testing.T) {
	owner := work.NewGovernor()
	run := newRun(t, owner, "run-1")
	uninitialized := new(work.Governor)
	if _, err := uninitialized.RestoreRun(mustJSON(t, run)); err == nil {
		t.Fatal("zero-value Governor restored an authoritative Run")
	}
}

func TestGovernorRestoresRecordsWithPersistedOwner(t *testing.T) {
	owner, material, err := recordauth.NewPersistableOwner()
	if err != nil {
		t.Fatal(err)
	}
	first, err := work.NewGovernorWithOwner(owner)
	if err != nil {
		t.Fatal(err)
	}
	contract := newContract(t, first, "run-1")
	restoredOwner, err := recordauth.RestoreOwner(material)
	if err != nil {
		t.Fatal(err)
	}
	second, err := work.NewGovernorWithOwner(restoredOwner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.RestoreTaskContractRevision(mustJSON(t, contract)); err != nil {
		t.Fatalf("second Governor could not restore persisted record: %v", err)
	}
	if _, err := work.NewGovernorWithOwner(nil); err == nil {
		t.Fatal("nil persisted owner was accepted")
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
