package outcome

import (
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
	"reasonix/internal/event"
	"reasonix/internal/permission"
)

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
	findings, err := decodeInspection(`{"findings":[{"id":"finding-1","condition":"tests pass","status":"fail","explanation":"the isolated test process exited nonzero","observation_ids":["test-1"]}]}`, observations)
	if err != nil {
		t.Fatalf("observed nonzero exit was rejected as infrastructure failure: %v", err)
	}
	if len(findings) != 1 || findings[0].Status != FindingFail {
		t.Fatalf("findings=%+v", findings)
	}
}
