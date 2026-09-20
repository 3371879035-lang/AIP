package outcome_test

import (
	"context"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/sandbox"
)

func TestInspectionDoesNotExposeProcessToolWithoutConfinement(t *testing.T) {
	if sandbox.Available() {
		t.Skip("host has hard process confinement")
	}
	r := inspectionRequest(t)
	scope := authority.Scope{
		Capabilities: []authority.Capability{
			authority.ReadLocal, authority.DiscloseToModel, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess,
		},
		ReadRoots: []string{r.Candidate.WorkspacePath()}, DisclosureRoots: []string{r.Candidate.WorkspacePath()},
	}
	grant, err := authority.NewGovernor().NewRunGrant(r.Run.AuthorityGrantID(), r.Run, scope)
	if err != nil {
		t.Fatal(err)
	}
	r.Authority = grant
	p := testutil.NewMock("read-only-checker", inspectAnswer("unavailable"))
	h, err := outcome.NewInspectionHarnessWithWorkspace(p, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Verify(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	for _, request := range p.Requests() {
		for _, schema := range request.Tools {
			if schema.Name == "bash" {
				t.Fatal("unconfined verifier received a process execution tool")
			}
		}
	}
}
