package outcome

import (
	"bytes"
	"encoding/json"
	"testing"

	"reasonix/internal/aip/execution"
)

func restoreFixture(g *Governor, source EvidenceSource) EvidenceRecord {
	r := EvidenceRecord{owner: g.owner, id: "evidence", runID: "run", runLineageID: "lineage",
		attemptID: "attempt", contractRevisionID: "contract", contractIdentity: "sha256:contract", source: source}
	switch source {
	case SourceExecution:
		fact := execution.Fact{Kind: execution.FactRepairCheckpoint, RepairCheckpoint: &execution.RepairCheckpoint{
			Sequence: 1, Changes: []execution.FileChange{{Path: "result.txt", Change: "original diff"}},
			Failure: execution.ToolResult{ToolName: "test", Error: "failed"},
		}}
		r.executionFact = &fact
	case SourceHarness:
		r.candidateID, r.candidateHash = "candidate", "sha256:candidate"
		r.finding = &Finding{ID: "finding", Condition: "result exists", Status: FindingFail, Required: true}
	case SourceDiagnosis:
		r.repairDiagnosis = &RepairDiagnosis{Scope: RepairStructural, Explanation: "different responsibility", NextStep: "replan",
			FailureFingerprint: "failure", AttemptIDs: []string{"attempt-one", "attempt-two"},
			EvidenceIDs: []string{"evidence-one"}, Metrics: PatchMetrics{SameFailureCount: 2}}
	}
	return r
}

func TestRestoredEvidenceOwnsDecodedDataAndPublicSnapshots(t *testing.T) {
	for _, source := range []EvidenceSource{SourceExecution, SourceHarness, SourceDiagnosis} {
		t.Run(string(source), func(t *testing.T) {
			g := NewGovernor()
			encoded, err := json.Marshal(restoreFixture(g, source))
			if err != nil {
				t.Fatal(err)
			}
			want := bytes.Clone(encoded)
			first, err := g.RestoreEvidence(encoded)
			if err != nil {
				t.Fatal(err)
			}
			second, err := g.RestoreEvidence(encoded)
			if err != nil {
				t.Fatal(err)
			}
			clear(encoded)
			if fact, ok := first.ExecutionFact(); ok {
				fact.RepairCheckpoint.Changes[0].Change = "changed"
			}
			if finding, ok := first.Finding(); ok {
				finding.Status = FindingPass
			}
			if diagnosis, ok := first.RepairDiagnosis(); ok {
				diagnosis.EvidenceIDs[0] = "changed"
			}
			for _, record := range []EvidenceRecord{first, second} {
				got, err := json.Marshal(record)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("restoration lost snapshot isolation or wire format: %s %v", got, err)
				}
			}
			switch source {
			case SourceExecution:
				first.executionFact.RepairCheckpoint.Changes[0].Change = "private mutation"
			case SourceHarness:
				first.finding.Status = FindingPass
			case SourceDiagnosis:
				first.repairDiagnosis.EvidenceIDs[0] = "private mutation"
			}
			got, err := json.Marshal(second)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("separate restores share mutable payloads: %s %v", got, err)
			}
		})
	}
}

func BenchmarkRestoreCheckpointEvidence(b *testing.B) {
	g := NewGovernor()
	record := restoreFixture(g, SourceExecution)
	change := record.executionFact.RepairCheckpoint.Changes[0]
	for i := 1; i < 1024; i++ {
		record.executionFact.RepairCheckpoint.Changes = append(record.executionFact.RepairCheckpoint.Changes, change)
	}
	data, err := json.Marshal(record)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.RestoreEvidence(data); err != nil {
			b.Fatal(err)
		}
	}
}
