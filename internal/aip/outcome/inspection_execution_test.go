package outcome_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
)

func TestInspectionUsesExecutionEvidenceWithoutPromotingItToHistoryOrFinalArtifact(t *testing.T) {
	for _, tc := range []struct {
		name, scope, status string
		complete, exited    bool
		failure             string
		want                outcome.FindingStatus
	}{
		{"observed success", "execution", "pass", true, false, "", outcome.FindingPass},
		{"observed failure", "execution", "fail", true, true, "exit 1", outcome.FindingFail},
		{"did not launch", "execution", "fail", true, false, "not started", outcome.FindingUnavailable},
		{"unsuccessful pass", "execution", "pass", true, true, "exit 1", outcome.FindingUnavailable},
		{"truncated", "execution", "pass", false, false, "", outcome.FindingUnavailable},
		{"legacy completeness unknown", "execution", "pass", false, false, "", outcome.FindingUnavailable},
		{"not final artifact", "artifact", "pass", true, false, "", outcome.FindingUnavailable},
		{"not full history", "work_history", "pass", true, false, "", outcome.FindingUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := inspectionRequest(t)
			g := outcome.NewGovernor()
			var failure error
			if tc.failure != "" {
				failure = fmt.Errorf("%s", tc.failure)
			}
			fact := execution.NewToolResultFact("bash", "observed output", failure)
			if tc.name == "observed success" {
				fact = execution.NewToolResultFact("bash", "observed output\nAuthorization: Bearer ghp_abcdefghijklmnopqrstuvwxyz", failure)
			}
			fact.ToolResult.Complete, fact.ToolResult.ExitObserved = tc.complete, tc.exited
			record, err := g.RecordExecutionFact("execution-result", r.Contract, r.Run, r.Attempt, fact)
			if err != nil {
				t.Fatal(err)
			}
			r.ExecutionEvidence = []outcome.EvidenceRecord{record}
			raw, _ := json.Marshal(map[string]any{"findings": []any{map[string]any{"id": "check", "condition": "the report exists", "status": tc.status, "scope": tc.scope, "lesson": "Test a hypothesis.", "explanation": "Judgment from actual returned output only.", "unverified_parts": []string{}, "observation_ids": []string{record.ID()}}}})
			model := testutil.NewMock("checker", inspectCall("finish", "aip_submit_inspection", string(raw)))
			h, _ := outcome.NewInspectionHarness(model)
			findings, err := h.Verify(context.Background(), r)
			if err != nil || len(findings) != 1 || findings[0].Status != tc.want {
				t.Fatalf("findings=%+v err=%v", findings, err)
			}
			if (findings[0].Lesson != "") != (tc.want == outcome.FindingPass) {
				t.Fatal("lesson was not tied to a supported pass")
			}
			payload := model.Requests()[0].Messages[1].Content
			if !strings.Contains(payload, "observed output") || strings.Contains(payload, "private justification") || strings.Contains(payload, "auth_tag") || strings.Contains(payload, "ghp_abcdefghijklmnopqrstuvwxyz") {
				t.Fatal("execution projection lost facts or exposed private/authority data")
			}
			if tc.want != outcome.FindingUnavailable && !strings.Contains(findings[0].Detail, record.ID()) {
				t.Fatal("finding lost its execution evidence reference")
			}
		})
	}
}

func TestInspectionDoesNotConfuseWorkerFileReadsWithCurrentObservations(t *testing.T) {
	r := inspectionRequest(t)
	r.UserRequests = []string{"Print the correct total and keep the input unchanged."}
	g := outcome.NewGovernor()
	old := execution.NewToolResultFact("read_file", "obsolete work-in-progress file", nil)
	old.ToolResult.Complete = true
	record, err := g.RecordExecutionFact("earlier", r.Contract, r.Run, r.Attempt, old)
	if err != nil {
		t.Fatal(err)
	}
	r.ExecutionEvidence = []outcome.EvidenceRecord{record}
	model := testutil.NewMock("checker", inspectCall("submit", "aip_submit_inspection", `{"findings":[
		{"id":"total","condition":"Print the correct total","status":"fail","scope":"artifact","observation_ids":["earlier"],"unverified_parts":[],"explanation":"The subtotal may be counted twice."},
		{"id":"extra","condition":"Provide a chart","status":"fail","scope":"artifact","observation_ids":[],"unverified_parts":[],"explanation":"Not a user requirement."}
	]}`))
	h, _ := outcome.NewInspectionHarness(model)
	findings, err := h.Verify(context.Background(), r)
	if err != nil || len(findings) != 2 || findings[0].Status != outcome.FindingUnavailable {
		t.Fatalf("unsupported counterexample should remain an advisory, not a verdict: %+v %v", findings, err)
	}
	if strings.Contains(model.Requests()[0].Messages[1].Content, "obsolete work-in-progress file") {
		t.Fatal("inspector was supplied an old file snapshot in place of current evidence")
	}
}

func TestInspectionBoundaryAndWorkerExplanationAreNotProcessResults(t *testing.T) {
	r := inspectionRequest(t)
	g := outcome.NewGovernor()
	boundary, err := g.RecordExecutionFact("boundary", r.Contract, r.Run, r.Attempt,
		execution.NewProcessBoundaryFact("observed command", r.Candidate.WorkspacePath(), "host", nil, "uncontrolled"))
	if err != nil {
		t.Fatal(err)
	}
	claim, _ := g.RecordExecutionFact("claim", r.Contract, r.Run, r.Attempt, execution.NewWorkerMessageFact("private success claim"))
	r.ExecutionEvidence = []outcome.EvidenceRecord{boundary}
	for _, id := range []string{boundary.ID(), claim.ID()} {
		raw, _ := json.Marshal(map[string]any{"findings": []any{map[string]any{"id": "check", "condition": "the report exists", "status": "pass", "scope": "execution", "explanation": "Insufficient to establish process output.", "observation_ids": []string{id}}}})
		model := testutil.NewMock("checker", inspectCall("finish", "aip_submit_inspection", string(raw)))
		h, _ := outcome.NewInspectionHarness(model)
		findings, err := h.Verify(context.Background(), r)
		if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingUnavailable {
			t.Fatalf("boundary or narration became execution proof: %+v %v", findings, err)
		}
	}
	r.ExecutionEvidence = []outcome.EvidenceRecord{claim}
	model := testutil.NewMock("checker")
	h, _ := outcome.NewInspectionHarness(model)
	if _, err := h.Verify(context.Background(), r); err == nil || model.CallCount() != 0 {
		t.Fatal("worker explanation entered independent verification")
	}
}

func TestInspectionRejectsForeignDuplicateAndNonExecutionEvidenceBeforeModel(t *testing.T) {
	r := inspectionRequest(t)
	g := outcome.NewGovernor()
	record, _ := g.RecordExecutionFact("execution", r.Contract, r.Run, r.Attempt, execution.NewToolResultFact("bash", "actual output", nil))
	other := inspectionRequest(t)
	foreign, _ := g.RecordExecutionFact("foreign", other.Contract, other.Run, other.Attempt, execution.NewToolResultFact("bash", "foreign output", nil))
	harness, _ := g.RecordHarnessFinding("old-finding", r.Contract, r.Run, r.Attempt, outcome.Finding{ID: "old", Condition: "the report exists", Status: outcome.FindingPass})
	for name, records := range map[string][]outcome.EvidenceRecord{"foreign": {foreign}, "duplicate": {record, record}, "old finding": {harness}, "invalid": {{}}} {
		t.Run(name, func(t *testing.T) {
			request := r
			request.ExecutionEvidence = records
			model := testutil.NewMock("checker")
			h, _ := outcome.NewInspectionHarness(model)
			if _, err := h.Verify(context.Background(), request); err == nil || model.CallCount() != 0 {
				t.Fatalf("untrusted evidence reached checker: %v", err)
			}
		})
	}
}

func TestExecutionEvidenceDoesNotAuthorizeDisclosure(t *testing.T) {
	r := inspectionRequest(t)
	g := outcome.NewGovernor()
	record, _ := g.RecordExecutionFact("execution", r.Contract, r.Run, r.Attempt, execution.NewToolResultFact("bash", "private observation", nil))
	r.ExecutionEvidence = []outcome.EvidenceRecord{record}
	r.Authority, _ = authority.NewGovernor().NewRunGrant(r.Run.AuthorityGrantID(), r.Run, authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal}, ReadRoots: []string{r.Candidate.WorkspacePath()}})
	model := testutil.NewMock("checker")
	h, _ := outcome.NewInspectionHarness(model)
	if _, err := h.Verify(context.Background(), r); err == nil || model.CallCount() != 0 {
		t.Fatal("local read was treated as model disclosure")
	}
}

func TestExecutionEvidenceCompletenessSurvivesAuthenticatedPersistence(t *testing.T) {
	r := inspectionRequest(t)
	g := outcome.NewGovernor()
	fact := execution.NewToolResultFact("bash", "actual failed process", fmt.Errorf("exit 1"))
	fact.ToolResult.Complete, fact.ToolResult.ExitObserved = true, true
	record, err := g.RecordExecutionFact("execution", r.Contract, r.Run, r.Attempt, fact)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := g.RestoreEvidence(data)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := restored.ExecutionFact()
	if !got.ToolResult.Complete || !got.ToolResult.ExitObserved {
		t.Fatal("restore lost observation limits")
	}
	for _, field := range []string{"complete", "exit_observed"} {
		tampered := strings.Replace(string(data), `"`+field+`":true`, `"`+field+`":false`, 1)
		if _, err := g.RestoreEvidence([]byte(tampered)); err == nil {
			t.Fatal("tampered observation accepted")
		}
	}
}
