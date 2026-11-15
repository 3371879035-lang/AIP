package outcome

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
)

func TestEvidenceWithNonUTF8OutputSurvivesPersistence(t *testing.T) {
	g := NewGovernor()
	for _, text := range []string{"plain output", "中文输出", "literal replacement \ufffd", "mixed \xff\xfe bytes"} {
		for name, fact := range map[string]execution.Fact{
			"tool-output":   execution.NewToolResultFact("shell", text, nil),
			"worker-report": execution.NewWorkerMessageFact(text),
		} {
			t.Run(name+"/"+text, func(t *testing.T) {
				record := EvidenceRecord{owner: g.owner, id: "evidence", runID: "run", runLineageID: "lineage", attemptID: "attempt",
					contractRevisionID: "contract", contractIdentity: "sha256:contract", source: SourceExecution, executionFact: &fact}
				data, err := json.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				if name == "tool-output" && fact.ToolResult.Output != text || name == "worker-report" && fact.WorkerOutput.Text != text {
					t.Fatal("serialization mutated the original observation")
				}
				restored, err := g.RestoreEvidence(data)
				if err != nil {
					t.Fatalf("self-written evidence cannot be restored: %v", err)
				}
				again, err := json.Marshal(restored)
				if err != nil || !bytes.Equal(data, again) {
					t.Fatalf("record changed after round trip: %s / %s / %v", data, again, err)
				}
				tampered := strings.Replace(string(data), `"tool_name":"shell"`, `"tool_name":"other"`, 1)
				if name == "tool-output" {
					if _, err := g.RestoreEvidence([]byte(tampered)); err == nil {
						t.Fatal("encoding repair disabled authentication")
					}
				}
			})
		}
	}
}

func TestEvidenceEncodingMatchesPreCleanupFormat(t *testing.T) {
	g := NewGovernor()
	record := EvidenceRecord{
		owner: g.owner, id: "evidence", runID: "run", runLineageID: "lineage", attemptID: "attempt",
		contractRevisionID: "contract", contractIdentity: "sha256:contract",
		candidateID: "candidate", candidateHash: "sha256:candidate", source: SourceExecution,
	}
	for _, empty := range []bool{false, true} {
		var roots []string
		var capabilities []authority.Capability
		if empty {
			roots, capabilities = []string{}, []authority.Capability{}
		}
		for _, fact := range []execution.Fact{
			{Kind: execution.FactProcessBoundary, ProcessBoundary: &execution.ProcessBoundary{
				Command: "command", WorkingDirectory: "workspace", Enforcement: "host", Network: "uncontrolled", WriteRoots: roots,
			}},
			{Kind: execution.FactCapabilityRequest, CapabilityRequest: &authority.Request{
				GrantID: "grant", Reason: "needs approval", RequiredCapabilities: capabilities,
			}},
		} {
			record.executionFact = &fact
			assertPreviousEvidenceEncoding(t, g, record)
			data, err := json.Marshal(record)
			if err != nil || bytes.Contains(data, []byte(`"write_roots"`)) || bytes.Contains(data, []byte(`"required_capabilities"`)) {
				t.Fatalf("empty optional fields changed representation: %s %v", data, err)
			}
		}
	}
	record.executionFact = nil
	record.source = SourceHarness
	record.finding = &Finding{ID: "finding", Condition: "result exists", Status: FindingFail, Required: true}
	assertPreviousEvidenceEncoding(t, g, record)
	record.finding = nil
	record.source = SourceDiagnosis
	record.repairDiagnosis = &RepairDiagnosis{
		Scope: RepairLocal, Explanation: "local defect", NextStep: "repair", FailureFingerprint: "same-failure",
		AttemptIDs: []string{"attempt-one", "attempt-two"}, EvidenceIDs: []string{"evidence-one"}, Metrics: PatchMetrics{SameFailureCount: 2},
	}
	assertPreviousEvidenceEncoding(t, g, record)
}

// Freeze the pre-cleanup wire layout independently of the production encoder.
func assertPreviousEvidenceEncoding(t *testing.T, g *Governor, record EvidenceRecord) {
	t.Helper()
	wire := struct {
		OwnerID            string           `json:"owner_id"`
		ID                 string           `json:"id"`
		RunID              string           `json:"run_id"`
		RunLineageID       string           `json:"run_lineage_id"`
		AttemptID          string           `json:"attempt_id"`
		ContractRevisionID string           `json:"contract_revision_id"`
		ContractIdentity   string           `json:"contract_identity"`
		CandidateID        string           `json:"candidate_id,omitempty"`
		CandidateHash      string           `json:"candidate_hash,omitempty"`
		Source             EvidenceSource   `json:"source"`
		ExecutionFact      *execution.Fact  `json:"execution_fact,omitempty"`
		Finding            *Finding         `json:"finding,omitempty"`
		RepairDiagnosis    *RepairDiagnosis `json:"repair_diagnosis,omitempty"`
		AuthTag            string           `json:"auth_tag"`
	}{
		OwnerID: record.owner.ID(), ID: record.id, RunID: record.runID, RunLineageID: record.runLineageID,
		AttemptID: record.attemptID, ContractRevisionID: record.contractRevisionID, ContractIdentity: record.contractIdentity,
		CandidateID: record.candidateID, CandidateHash: record.candidateHash, Source: record.source,
		ExecutionFact: record.executionFact, Finding: record.finding, RepairDiagnosis: record.repairDiagnosis,
	}
	unsigned, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	wire.AuthTag = record.owner.Sign(unsigned)
	want, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(record)
	if err != nil || !bytes.Equal(want, got) {
		t.Fatalf("persisted Evidence encoding changed: %v\nwant=%s\ngot=%s", err, want, got)
	}
	restored, err := g.RestoreEvidence(want)
	if err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(restored)
	if err != nil || !bytes.Equal(want, again) {
		t.Fatalf("old evidence no longer restores byte-for-byte: %v", err)
	}
}
