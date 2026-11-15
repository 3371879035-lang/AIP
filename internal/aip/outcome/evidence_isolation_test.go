package outcome_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
)

func TestEvidenceEncodingKeepsFactSnapshotsIsolated(t *testing.T) {
	cases := []struct {
		name   string
		fact   execution.Fact
		mutate func(execution.Fact)
	}{
		{"action", execution.NewToolActionFact("read_file", "input.txt"), func(f execution.Fact) { f.ToolAction.Path = "other.txt" }},
		{"result", execution.NewToolResultFact("read_file", "original", nil), func(f execution.Fact) { f.ToolResult.Output = "changed" }},
		{"change", execution.NewFileChangeFact("result.txt", "original diff"), func(f execution.Fact) { f.FileChange.Change = "changed diff" }},
		{"capability", execution.NewCapabilityRequestFact(authority.Request{
			GrantID: "grant-original", Reason: "needs approval", RequiredCapabilities: []authority.Capability{authority.ReadLocal},
		}), func(f execution.Fact) { f.CapabilityRequest.RequiredCapabilities[0] = authority.WriteOrDelete }},
		{"capability-empty", execution.Fact{Kind: execution.FactCapabilityRequest, CapabilityRequest: &authority.Request{
			GrantID: "grant-original", Reason: "needs approval", RequiredCapabilities: []authority.Capability{},
		}}, func(f execution.Fact) { f.CapabilityRequest.Reason = "changed" }},
		{"process", execution.NewProcessBoundaryFact("command", "workspace", "sandbox", []string{"workspace"}, "blocked"), func(f execution.Fact) {
			f.ProcessBoundary.WriteRoots[0] = "outside"
			f.ProcessBoundary.Network = "allowed"
		}},
		{"process-host", execution.NewProcessBoundaryFact("command", "workspace", "host", nil, "uncontrolled"), func(f execution.Fact) {
			f.ProcessBoundary.Command = "changed"
		}},
		{"report", execution.NewWorkerMessageFact("original report"), func(f execution.Fact) { f.WorkerOutput.Text = "changed" }},
		{"failure", execution.NewSetupErrorFact(fmt.Errorf("missing tool")), func(f execution.Fact) { f.ExecutionFailure.BeforeWork = false }},
		{"checkpoint", execution.Fact{Kind: execution.FactRepairCheckpoint, RepairCheckpoint: &execution.RepairCheckpoint{
			Sequence: 1, Changes: []execution.FileChange{{Path: "result.txt", Change: "original diff"}},
			Failure: execution.ToolResult{ToolName: "test", Error: "failed"},
		}}, func(f execution.Fact) { f.RepairCheckpoint.Changes[0].Change = "changed diff" }},
	}
	current := newSucceededChain(t, "run-fact-isolation")
	g := outcome.NewGovernor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record, err := g.RecordExecutionFact("evidence-"+tc.name, current.contract, current.run, current.attempt, tc.fact)
			if err != nil {
				t.Fatal(err)
			}
			before := evidenceJSON(t, record)
			var payload execution.Fact
			assertEvidenceTamperingRejected(t, g, before, "execution_fact", func(data json.RawMessage) any {
				if err := json.Unmarshal(data, &payload); err != nil {
					t.Fatal(err)
				}
				tc.mutate(payload)
				return payload
			})
			tc.mutate(tc.fact)
			if !bytes.Equal(before, evidenceJSON(t, record)) {
				t.Fatal("caller changed a recorded fact through the original input")
			}
			for _, candidate := range []outcome.EvidenceRecord{record, restoreEvidence(t, g, before)} {
				view, ok := candidate.ExecutionFact()
				if !ok {
					t.Fatal("execution fact disappeared")
				}
				tc.mutate(view)
				if !bytes.Equal(before, evidenceJSON(t, candidate)) {
					t.Fatal("public accessor changed the evidence or its authenticated encoding")
				}
			}
		})
	}
}

func TestEvidenceEncodingKeepsDiagnosisAndFindingSnapshots(t *testing.T) {
	current := newSucceededChain(t, "run-diagnosis-isolation")
	g := outcome.NewGovernor()
	diagnosis := outcome.RepairDiagnosis{
		Scope: outcome.RepairStructural, Explanation: "shared responsibility is wrong", NextStep: "replan",
		FailureFingerprint: "same-failure", AttemptIDs: []string{"attempt-one", "attempt-two"},
		EvidenceIDs: []string{"evidence-one", "evidence-two"}, Metrics: outcome.PatchMetrics{SameFailureCount: 2},
	}
	record, err := g.RecordRepairDiagnosis("diagnosis", current.contract, current.run, current.attempt, diagnosis)
	if err != nil {
		t.Fatal(err)
	}
	before := evidenceJSON(t, record)
	assertEvidenceTamperingRejected(t, g, before, "repair_diagnosis", func(data json.RawMessage) any {
		var payload outcome.RepairDiagnosis
		if err := json.Unmarshal(data, &payload); err != nil {
			t.Fatal(err)
		}
		payload.EvidenceIDs[0] = "other-evidence"
		return payload
	})
	diagnosis.AttemptIDs[0], diagnosis.EvidenceIDs[0] = "changed", "changed"
	for _, candidate := range []outcome.EvidenceRecord{record, restoreEvidence(t, g, before)} {
		view, ok := candidate.RepairDiagnosis()
		if !ok {
			t.Fatal("diagnosis disappeared")
		}
		view.AttemptIDs[0], view.EvidenceIDs[0] = "changed", "changed"
		if !bytes.Equal(before, evidenceJSON(t, candidate)) {
			t.Fatal("diagnosis input or accessor changed persisted evidence")
		}
	}
	finding := outcome.Finding{ID: "check", Condition: "result exists", Status: outcome.FindingFail, Required: true}
	record, err = g.RecordHarnessFinding("finding", current.contract, current.run, current.attempt, finding)
	if err != nil {
		t.Fatal(err)
	}
	before = evidenceJSON(t, record)
	assertEvidenceTamperingRejected(t, g, before, "finding", func(data json.RawMessage) any {
		var payload outcome.Finding
		if err := json.Unmarshal(data, &payload); err != nil {
			t.Fatal(err)
		}
		payload.Status = outcome.FindingPass
		return payload
	})
	finding.Status = outcome.FindingPass
	for _, candidate := range []outcome.EvidenceRecord{record, restoreEvidence(t, g, before)} {
		view, ok := candidate.Finding()
		if !ok {
			t.Fatal("finding disappeared")
		}
		view.Status = outcome.FindingPass
		if !bytes.Equal(before, evidenceJSON(t, candidate)) {
			t.Fatal("finding input or accessor changed verification evidence")
		}
	}
}

func evidenceJSON(t *testing.T, record outcome.EvidenceRecord) []byte {
	t.Helper()
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func restoreEvidence(t *testing.T, g *outcome.Governor, data []byte) outcome.EvidenceRecord {
	t.Helper()
	record, err := g.RestoreEvidence(data)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func assertEvidenceTamperingRejected(t *testing.T, g *outcome.Governor, data []byte, field string, change func(json.RawMessage) any) {
	t.Helper()
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	changed, err := json.Marshal(change(envelope[field]))
	if err != nil {
		t.Fatal(err)
	}
	envelope[field] = changed
	data, err = json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.RestoreEvidence(data); err == nil || !strings.Contains(err.Error(), "authentication failed") {
		t.Fatalf("well-formed %s tampering did not fail authentication: %v", field, err)
	}
}
