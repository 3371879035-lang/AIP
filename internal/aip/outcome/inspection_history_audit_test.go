package outcome_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

// A readable final artifact is not an execution history.
func TestInspectionHistoryClaimAudit(t *testing.T) {
	const boundary = "No network access occurred during implementation."
	c := newSucceededChainWithDraft(t, "history-audit", work.ContractDraft{
		Goal: "produce a report offline", ObservableResults: []string{"the report exists"}, Constraints: []string{boundary},
	})
	grant, err := authority.NewGovernor().NewRunGrant(c.run.AuthorityGrantID(), c.run, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
		ReadRoots:    []string{c.candidate.WorkspacePath()}, DisclosureRoots: []string{c.candidate.WorkspacePath()},
	})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := json.Marshal(map[string]any{"findings": []any{
		map[string]any{"id": "result", "condition": "the report exists", "status": "pass", "scope": "artifact", "explanation": "Read the final report.", "unverified_parts": []string{}, "observation_ids": []string{"read"}},
		map[string]any{"id": "history", "condition": boundary, "status": "pass", "scope": "work_history", "explanation": "The report contains no network reference. A file snapshot cannot establish absence of transient network activity.", "observation_ids": []string{"read"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectCall("finish", "aip_submit_inspection", string(answer)))
	harness, err := outcome.NewInspectionHarness(model)
	if err != nil {
		t.Fatal(err)
	}
	findings, err := harness.Verify(context.Background(), outcome.VerifyRequest{Run: c.run, Attempt: c.attempt, Candidate: c.candidate, Contract: c.contract, Authority: grant})
	if err != nil {
		t.Fatal(err)
	}
	owner := outcome.NewGovernor()
	var evidence []outcome.EvidenceRecord
	for i, finding := range findings {
		record, err := owner.RecordHarnessFinding(fmt.Sprintf("finding-%d", i), c.contract, c.run, c.attempt, finding)
		if err != nil {
			t.Fatal(err)
		}
		evidence = append(evidence, record)
	}
	acceptance, err := owner.Evaluate("acceptance", c.contract, c.run, c.attempt, evidence)
	if err != nil {
		t.Fatal(err)
	}
	if acceptance.Strength() != outcome.PartiallyVerified || acceptance.BlocksCompletion() {
		t.Fatalf("artifact proof lost or became verified implementation history: %s, blocked=%v", acceptance.Strength(), acceptance.BlocksCompletion())
	}
}
