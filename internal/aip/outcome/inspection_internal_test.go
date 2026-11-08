package outcome

import (
	"encoding/json"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
	"reasonix/internal/event"
	"reasonix/internal/permission"
)

func TestInspectionInvalidCitationDoesNotDiscardIndependentFindings(t *testing.T) {
	observations := &inspectionObservations{results: map[string]event.Tool{
		"read":   {ID: "read", Name: "read_file", Output: "actual content"},
		"failed": {ID: "failed", Name: "read_file", Err: "not found"},
		"exit":   {ID: "exit", Name: "bash", Err: "exit 1", ExitObserved: true},
	}}
	for _, tc := range []struct {
		name, status string
		ids          []string
	}{
		{"missing", "pass", nil},
		{"unknown", "fail", []string{"invented"}},
		{"duplicate", "pass", []string{"read", "read"}},
		{"unsuccessful", "pass", []string{"failed"}},
		{"unobserved failure", "fail", []string{"failed"}},
		{"unavailable bogus reference", "unavailable", []string{"invented"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := []map[string]any{
				{"id": "good", "condition": "result exists", "status": "pass", "scope": "artifact", "explanation": "observed content", "unverified_parts": []string{}, "observation_ids": []string{"read"}},
				{"id": "bad", "condition": "other result", "status": tc.status, "scope": "artifact", "explanation": "untrusted judgment", "observation_ids": tc.ids},
				{"id": "negative", "condition": "tests succeed", "status": "fail", "scope": "execution", "explanation": "observed exit", "observation_ids": []string{"exit"}},
			}
			raw, _ := json.Marshal(map[string]any{"findings": items})
			findings, err := decodeInspection(string(raw), observations)
			if err != nil || len(findings) != 3 {
				t.Fatalf("unrelated findings were lost: %v, %v", findings, err)
			}
			if findings[0].Status != FindingPass || findings[1].Status != FindingUnavailable || findings[2].Status != FindingFail {
				t.Fatalf("unsupported claim changed other findings: %+v", findings)
			}
			var detail struct {
				Observations []event.Tool `json:"observations"`
				Problem      string       `json:"evidence_problem"`
			}
			if err := json.Unmarshal([]byte(findings[1].Detail), &detail); err != nil || len(detail.Observations) != 0 || detail.Problem == "" {
				t.Fatalf("invalid evidence was retained or unexplained: %s", findings[1].Detail)
			}
		})
	}
}

func TestVerificationProcessRequiresAuthorityForSandboxReadSurface(t *testing.T) {
	workGovernor := work.NewGovernor()
	contract, err := workGovernor.NewTaskContractRevision("run-verifier-surface", 1, work.ContractDraft{
		Goal: "verify a candidate", ObservableResults: []string{"verification is evidence based"},
	}, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	run, err := workGovernor.NewRun(work.NewRunParams{
		ID: "run-verifier-surface", ContractRevision: contract, AuthorityGrantID: "authority-verifier-surface",
		SourceWorkspace: t.TempDir(), CandidateWorkspaceRoot: t.TempDir(), CreatedAt: time.Unix(100, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	caps := []authority.Capability{
		authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete, authority.ExecuteLocalProcess,
	}
	scopedRoot := run.CandidateWorkspaceRoot()
	scoped, err := authority.NewGovernor().NewRunGrant(run.AuthorityGrantID(), run, authority.Scope{
		Capabilities: caps, ReadRoots: []string{scopedRoot}, DisclosureRoots: []string{scopedRoot}, WriteRoots: []string{scopedRoot},
	})
	if err != nil {
		t.Fatal(err)
	}
	if verificationProcessAuthorized(scoped, scopedRoot, true) {
		t.Fatal("scoped read Authority exposed a process whose sandbox can read the host volume")
	}

	policy := permission.New("allow", nil, nil, nil).WithAllowDynamicBashFallback(true)
	broad, err := authority.NewGovernor().NewRunGrant(run.AuthorityGrantID(), run, authority.Scope{
		ToolPolicy: &policy, Capabilities: caps, WriteRoots: []string{scopedRoot},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !verificationProcessAuthorized(broad, scopedRoot, true) {
		t.Fatal("broad existing Authority did not expose the confined verifier process")
	}
	if verificationProcessAuthorized(broad, scopedRoot, false) {
		t.Fatal("verifier process was exposed without an available hard sandbox")
	}
}

func TestInspectionAcceptsObservedNonzeroExitAsFailureEvidence(t *testing.T) {
	observations := &inspectionObservations{
		results: map[string]event.Tool{
			"test-1": {ID: "test-1", Name: "bash", Output: "assertion failed", Err: "command exited: exit status 1", ExitObserved: true},
		},
		processBoundary: "sandbox",
		processNetwork:  "blocked",
	}
	findings, err := decodeInspection(`{"findings":[{"id":"finding-1","condition":"tests pass","status":"fail","scope":"execution","explanation":"the isolated test process exited nonzero","observation_ids":["test-1"]}]}`, observations)
	if err != nil {
		t.Fatalf("observed nonzero exit was rejected as infrastructure failure: %v", err)
	}
	if len(findings) != 1 || findings[0].Status != FindingFail {
		t.Fatalf("findings=%+v", findings)
	}
}
