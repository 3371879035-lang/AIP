package outcome_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
)

func authorizeComparison(t *testing.T, r *outcome.VerifyRequest) {
	t.Helper()
	var err error
	r.Authority, err = authority.NewGovernor().NewRunGrant(r.Run.AuthorityGrantID(), r.Run, authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
		ReadRoots:       []string{r.Candidate.WorkspacePath(), r.Candidate.SourcePath()},
		DisclosureRoots: []string{r.Candidate.WorkspacePath(), r.Candidate.SourcePath()},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestInspectionReceivesCitableAuthenticatedComparison(t *testing.T) {
	for _, disposable := range []bool{false, true} {
		t.Run(map[bool]string{false: "sealed", true: "disposable"}[disposable], func(t *testing.T) {
			r := inspectionRequest(t)
			authorizeComparison(t, &r)
			// Compare to the authenticated baseline, never today's live source.
			if err := os.WriteFile(filepath.Join(r.Candidate.SourcePath(), "later.txt"), []byte("later-source-change"), 0600); err != nil {
				t.Fatal(err)
			}
			p := testutil.NewMock("checker", inspectAnswer("pass", "host-baseline-comparison"))
			h, _ := outcome.NewInspectionHarness(p)
			if disposable {
				h, _ = outcome.NewInspectionHarnessWithWorkspace(p, t.TempDir())
			}
			findings, err := h.Verify(context.Background(), r)
			if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingPass {
				t.Fatalf("authenticated comparison is missing or not citable: %+v %v", findings, err)
			}
			var payload struct {
				HostObservations map[string]json.RawMessage `json:"host_observations"`
			}
			if err := json.Unmarshal([]byte(p.Requests()[0].Messages[1].Content), &payload); err != nil {
				t.Fatal(err)
			}
			var comparison struct {
				BaselineHash  string                 `json:"baseline_hash"`
				CandidateHash string                 `json:"candidate_hash"`
				Changes       []work.CandidateChange `json:"changes"`
			}
			if err := json.Unmarshal(payload.HostObservations["host-baseline-comparison"], &comparison); err != nil {
				t.Fatal(err)
			}
			if comparison.BaselineHash != r.Candidate.SourceHash() || comparison.CandidateHash != r.Attempt.CandidateHash() ||
				len(comparison.Changes) != 1 || comparison.Changes[0].Path != "result.txt" || comparison.Changes[0].Kind != work.ChangeCreate {
				t.Fatalf("comparison does not describe the sealed baseline: %+v", comparison)
			}
			if !strings.Contains(findings[0].Detail, `"host_observations"`) || !strings.Contains(findings[0].Detail, comparison.CandidateHash) {
				t.Fatal("cited host evidence was not retained in the finding")
			}
		})
	}
}

func TestInspectionComparisonRequiresBaselineDisclosure(t *testing.T) {
	r := inspectionRequest(t) // Only candidate read/disclosure, not source history.
	p := testutil.NewMock("checker", inspectAnswer("pass", "host-baseline-comparison"))
	h, _ := outcome.NewInspectionHarness(p)
	findings, err := h.Verify(context.Background(), r)
	if err != nil || findings[0].Status != outcome.FindingUnavailable {
		t.Fatalf("%+v %v", findings, err)
	}
	if strings.Contains(p.Requests()[0].Messages[1].Content, `"baseline_hash"`) {
		t.Fatal("undisclosed baseline reached model")
	}
}

func TestInspectionRejectsHostObservationIdentitySpoof(t *testing.T) {
	r := inspectionRequest(t)
	authorizeComparison(t, &r)
	p := testutil.NewMock("checker", inspectCall("host-baseline-comparison", "read_file", `{"path":"result.txt"}`), inspectAnswer("pass", "host-baseline-comparison"))
	h, _ := outcome.NewInspectionHarness(p)
	if _, err := h.Verify(context.Background(), r); err == nil {
		t.Fatal("tool call replaced host evidence identity")
	}
}

func TestInspectionRejectsTamperedBaselineBeforeCallingModel(t *testing.T) {
	r := inspectionRequest(t)
	authorizeComparison(t, &r)
	if err := os.WriteFile(filepath.Join(r.Candidate.BaselinePath(), "input.txt"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	p := testutil.NewMock("must-not-call", inspectAnswer("pass", "host-baseline-comparison"))
	h, _ := outcome.NewInspectionHarness(p)
	if _, err := h.Verify(context.Background(), r); err == nil || len(p.Requests()) != 0 {
		t.Fatal("tampered baseline reached model")
	}
}

func TestInspectionSubmissionSchemaListsOnlyObservedReferences(t *testing.T) {
	r := inspectionRequest(t)
	authorizeComparison(t, &r)
	p := testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`),
		inspectCall("blocked", "read_file", `{"path":"../private.txt"}`), inspectAnswer("pass", "read", "host-baseline-comparison"))
	h, _ := outcome.NewInspectionHarness(p)
	if _, err := h.Verify(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	requests := p.Requests()
	for index, request := range requests {
		for _, schema := range request.Tools {
			if schema.Name != "aip_submit_inspection" {
				continue
			}
			// The enum belongs to each array item, not to the whole array.
			var raw map[string]any
			if err := json.Unmarshal(schema.Parameters, &raw); err != nil {
				t.Fatal(err)
			}
			item := raw["properties"].(map[string]any)["findings"].(map[string]any)["items"].(map[string]any)
			ids := item["properties"].(map[string]any)["observation_ids"].(map[string]any)
			branches, ok := item["oneOf"].([]any)
			if !ok || len(branches) != 3 || ids["uniqueItems"] != true {
				t.Fatalf("schema lacks status-dependent citations: %s", schema.Parameters)
			}
			for _, branch := range branches {
				props := branch.(map[string]any)["properties"].(map[string]any)
				status := props["status"].(map[string]any)["enum"].([]any)[0].(string)
				refs := props["observation_ids"].(map[string]any)
				encoded, _ := json.Marshal(refs["items"].(map[string]any)["enum"])
				want := `["host-baseline-comparison"]`
				if index > 0 {
					want = `["host-baseline-comparison","read"]`
				}
				if index > 1 && status == "unavailable" {
					want = `["blocked","host-baseline-comparison","read"]`
				}
				if string(encoded) != want {
					t.Fatalf("schema %d status %s: %s != %s", index, status, encoded, want)
				}
			}
		}
	}
}

func TestInspectionComparisonHonorsExistingToolPolicy(t *testing.T) {
	for _, policy := range []permission.Policy{
		permission.New("allow", nil, nil, []string{"read_file", "ls", "inspect_artifact"}),
		permission.New("allow", nil, []string{"read_file"}, nil),
		permission.New("allow", nil, nil, []string{"read_file(*result.txt)"}),
		permission.New("allow", nil, nil, []string{"read_file(*input.txt)"}),
		permission.New("allow", nil, []string{"read_file(*input.txt)"}, nil),
	} {
		r := inspectionRequest(t)
		var err error
		r.Authority, err = authority.NewGovernor().NewRunGrant(r.Run.AuthorityGrantID(), r.Run, authority.Scope{
			Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel}, ToolPolicy: &policy,
			ReadRoots: []string{r.Candidate.SourcePath(), r.Candidate.WorkspacePath()}, DisclosureRoots: []string{r.Candidate.SourcePath(), r.Candidate.WorkspacePath()},
		})
		if err != nil {
			t.Fatal(err)
		}
		p := testutil.NewMock("checker", inspectAnswer("pass", "host-baseline-comparison"))
		h, _ := outcome.NewInspectionHarness(p)
		findings, err := h.Verify(context.Background(), r)
		if err != nil || findings[0].Status != outcome.FindingUnavailable {
			t.Fatalf("comparison bypassed tool policy: %+v %v", findings, err)
		}
		if strings.Contains(p.Requests()[0].Messages[1].Content, `"baseline_hash"`) {
			t.Fatal("unapproved metadata disclosed")
		}
	}
}

func TestInspectionComparisonFailureKeepsIndependentReads(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not preserve POSIX directory modes")
	}
	c := newSucceededChainWithInputs(t, "mode-run", work.ContractDraft{Goal: "report", ObservableResults: []string{"the report exists"}}, nil, func(candidate work.Candidate) {
		info, err := os.Stat(candidate.WorkspacePath())
		if err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0750)
		if info.Mode().Perm() == mode {
			mode = 0700
		}
		if err := os.Chmod(candidate.WorkspacePath(), mode); err != nil {
			t.Fatal(err)
		}
	})
	r := outcome.VerifyRequest{Run: c.run, Attempt: c.attempt, Candidate: c.candidate, Contract: c.contract}
	authorizeComparison(t, &r)
	if _, err := work.CandidateChanges(r.Run, r.Attempt, r.Candidate); err == nil {
		t.Fatal("fixture did not trigger delivery-only limitation")
	}
	p := testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectAnswer("pass", "read"))
	h, _ := outcome.NewInspectionHarness(p)
	findings, err := h.Verify(context.Background(), r)
	if err != nil || findings[0].Status != outcome.FindingPass {
		t.Fatalf("comparison limitation suppressed unrelated check: %+v %v", findings, err)
	}
}

func TestInspectionComparisonNeverPresentsTruncatedChangesAsComplete(t *testing.T) {
	c := newSucceededChainWithInputs(t, "large-run", work.ContractDraft{Goal: "report", ObservableResults: []string{"the report exists"}}, nil, func(candidate work.Candidate) {
		for i := 0; i < 700; i++ {
			name := fmt.Sprintf("%04d-%s.txt", i, strings.Repeat("x", 120))
			if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), name), []byte("data"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	})
	r := outcome.VerifyRequest{Run: c.run, Attempt: c.attempt, Candidate: c.candidate, Contract: c.contract}
	authorizeComparison(t, &r)
	p := testutil.NewMock("checker", inspectAnswer("pass", "host-baseline-comparison"))
	h, _ := outcome.NewInspectionHarness(p)
	findings, err := h.Verify(context.Background(), r)
	if err != nil || findings[0].Status != outcome.FindingUnavailable {
		t.Fatalf("partial comparison was citable: %+v %v", findings, err)
	}
	if strings.Contains(p.Requests()[0].Messages[1].Content, `"baseline_hash"`) {
		t.Fatal("oversized comparison was partially disclosed")
	}
}
