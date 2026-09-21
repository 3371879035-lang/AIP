package outcome_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

func inspectionRequest(t *testing.T) outcome.VerifyRequest {
	return inspectionRequestWithInputs(t, nil)
}

func inspectionRequestWithInputs(t *testing.T, inputs []work.InputArtifact) outcome.VerifyRequest {
	t.Helper()
	c := newSucceededChainWithInputs(t, "inspection-run", work.ContractDraft{Goal: "produce a report", ObservableResults: []string{"the report exists"}}, inputs)
	scope := authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
		ReadRoots:    []string{c.candidate.WorkspacePath()}, DisclosureRoots: []string{c.candidate.WorkspacePath()},
	}
	for _, input := range inputs {
		scope.ReadFiles = append(scope.ReadFiles, input.Path)
		scope.DisclosureFiles = append(scope.DisclosureFiles, input.Path)
	}
	grant, err := authority.NewGovernor().NewRunGrant(c.run.AuthorityGrantID(), c.run, scope)
	if err != nil {
		t.Fatal(err)
	}
	return outcome.VerifyRequest{Run: c.run, Attempt: c.attempt, Candidate: c.candidate, Contract: c.contract, Authority: grant}
}

func inspectCall(id, name, args string) testutil.Turn {
	return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: args}}}
}

func inspectAnswer(status string, ids ...string) testutil.Turn {
	encoded, _ := json.Marshal(map[string]any{"findings": []any{map[string]any{
		"id": "report", "condition": "the report exists", "status": status,
		"explanation": "Judgment limited to the supplied observation.", "observation_ids": ids,
	}}})
	return inspectCall("finish", "aip_submit_inspection", string(encoded))
}

func TestInspectionRequiresSuccessfulCurrentObservations(t *testing.T) {
	for _, tc := range []struct {
		name      string
		turns     []testutil.Turn
		wantError bool
	}{
		{"actual read", []testutil.Turn{inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectAnswer("pass", "read")}, false},
		{"no observation", []testutil.Turn{inspectAnswer("pass")}, false},
		{"fabricated observation", []testutil.Turn{inspectAnswer("fail", "invented")}, false},
		{"failed read", []testutil.Turn{inspectCall("read", "read_file", `{"path":"absent.txt"}`), inspectAnswer("pass", "read")}, false},
		{"duplicate reference", []testutil.Turn{inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectAnswer("pass", "read", "read")}, false},
		{"reused call identity", []testutil.Turn{inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectCall("read", "read_file", `{"path":"input.txt"}`), inspectAnswer("pass", "read")}, true},
		{"honest unavailable", []testutil.Turn{inspectAnswer("unavailable")}, false},
		{"worker style done", []testutil.Turn{{Text: "done, fully verified"}}, true},
		{"unknown field", []testutil.Turn{inspectCall("finish", "aip_submit_inspection", `{"findings":[],"completed":true}`)}, true},
		{"trailing JSON", []testutil.Turn{inspectCall("finish", "aip_submit_inspection", `{"findings":[]} {}`)}, true},
		{"no explanation", []testutil.Turn{inspectCall("finish", "aip_submit_inspection", `{"findings":[{"id":"missing","condition":"the report exists","status":"unavailable","observation_ids":[]}]}`)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := inspectionRequest(t)
			p := testutil.NewMock("checker", tc.turns...)
			h, err := outcome.NewInspectionHarness(p)
			if err != nil {
				t.Fatal(err)
			}
			findings, err := h.Verify(context.Background(), r)
			if (err != nil) != tc.wantError {
				t.Fatalf("findings=%+v err=%v", findings, err)
			}
			if !tc.wantError && findings[0].Status == outcome.FindingPass && !strings.Contains(findings[0].Detail, "candidate") {
				t.Fatal("actual tool output was not retained")
			}
			if !tc.wantError && tc.name != "actual read" && findings[0].Status != outcome.FindingUnavailable {
				t.Fatal("unsupported finding was not downgraded to unavailable")
			}
		})
	}
}

func TestInspectionConsumesAuthorityWithoutExpandingIt(t *testing.T) {
	for _, capability := range []authority.Capability{authority.ReadLocal, authority.DiscloseToModel} {
		t.Run(string(capability), func(t *testing.T) {
			r := inspectionRequest(t)
			scope := authority.Scope{Capabilities: []authority.Capability{capability}}
			if capability == authority.ReadLocal {
				scope.ReadRoots = []string{r.Candidate.WorkspacePath()}
			} else {
				scope.DisclosureRoots = []string{r.Candidate.WorkspacePath()}
			}
			grant, err := authority.NewGovernor().NewRunGrant(r.Run.AuthorityGrantID(), r.Run, scope)
			if err != nil {
				t.Fatal(err)
			}
			r.Authority = grant
			p := testutil.NewMock("must-not-call")
			h, _ := outcome.NewInspectionHarness(p)
			if _, err := h.Verify(context.Background(), r); err == nil || len(p.Requests()) != 0 {
				t.Fatal("incomplete permission reached model")
			}
		})
	}
	r := inspectionRequest(t)
	foreign := inspectionRequest(t)
	r.Authority = foreign.Authority
	p := testutil.NewMock("must-not-call")
	h, _ := outcome.NewInspectionHarness(p)
	if _, err := h.Verify(context.Background(), r); err == nil || len(p.Requests()) != 0 {
		t.Fatal("foreign lineage reached model")
	}
}

func TestInspectionDoesNotRetainObservationsAcrossVerifications(t *testing.T) {
	r := inspectionRequest(t)
	p := testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectAnswer("pass", "read"), inspectAnswer("pass", "read"))
	h, _ := outcome.NewInspectionHarness(p)
	if _, err := h.Verify(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if findings, err := h.Verify(context.Background(), r); err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingUnavailable {
		t.Fatal("old observation satisfied a fresh inspection")
	}
	requests := p.Requests()
	if len(requests[2].Messages) != 2 {
		t.Fatal("previous verification context leaked")
	}
}

func TestInspectionCannotMutateCandidate(t *testing.T) {
	r := inspectionRequest(t)
	p := testutil.NewMock("checker", inspectCall("write", "write_file", `{"path":"result.txt","content":"overwritten"}`))
	h, _ := outcome.NewInspectionHarness(p)
	if _, err := h.Verify(context.Background(), r); err == nil {
		t.Fatal("checker executed an implementation write")
	}
	data, err := os.ReadFile(filepath.Join(r.Candidate.WorkspacePath(), "result.txt"))
	if err != nil || string(data) != "candidate" {
		t.Fatalf("candidate changed: %q %v", data, err)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestInspectionRunsDynamicCheckOnlyInDisposableCopy(t *testing.T) {
	if !sandbox.Available() {
		t.Skip("dynamic verification requires hard process confinement")
	}
	r := inspectionRequest(t)
	policy := permission.New("allow", nil, nil, nil).WithAllowDynamicBashFallback(true)
	scope := authority.Scope{
		ToolPolicy: &policy,
		Capabilities: []authority.Capability{
			authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete,
			authority.ExecuteLocalProcess, authority.UnconfinedHostProcess,
		},
	}
	grant, err := authority.NewGovernor().NewRunGrant(r.Run.AuthorityGrantID(), r.Run, scope)
	if err != nil {
		t.Fatal(err)
	}
	r.Authority = grant
	p := testutil.NewMock("dynamic-checker",
		inspectCall("check", "bash", `{"command":"echo dynamically-observed > verifier-output.txt"}`),
		inspectCall("read", "read_file", `{"path":"verifier-output.txt"}`),
		inspectAnswer("pass", "check", "read"),
	)
	h, err := outcome.NewInspectionHarnessWithWorkspace(p, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	findings, err := h.Verify(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Status != outcome.FindingPass || !strings.Contains(findings[0].Detail, "dynamically-observed") {
		t.Fatalf("findings=%+v", findings)
	}
	if _, err := os.Stat(filepath.Join(r.Candidate.WorkspacePath(), "verifier-output.txt")); !os.IsNotExist(err) {
		t.Fatalf("dynamic verification changed sealed candidate: %v", err)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestInspectionRetainsUnavailableDynamicCommandAsObservedEvidence(t *testing.T) {
	if !sandbox.Available() {
		t.Skip("dynamic verification requires hard process confinement")
	}
	r := inspectionRequest(t)
	policy := permission.New("allow", nil, nil, nil).WithAllowDynamicBashFallback(true)
	scope := authority.Scope{
		ToolPolicy: &policy,
		Capabilities: []authority.Capability{
			authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete,
			authority.ExecuteLocalProcess, authority.UnconfinedHostProcess,
		},
	}
	grant, err := authority.NewGovernor().NewRunGrant(r.Run.AuthorityGrantID(), r.Run, scope)
	if err != nil {
		t.Fatal(err)
	}
	r.Authority = grant
	const command = "aip_missing_verifier_command_94821"
	p := testutil.NewMock("unavailable-dynamic-checker",
		inspectCall("missing-check", "bash", `{"command":"`+command+`"}`),
		inspectAnswer("unavailable", "missing-check"),
	)
	h, err := outcome.NewInspectionHarnessWithWorkspace(p, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	findings, err := h.Verify(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Status != outcome.FindingUnavailable ||
		!strings.Contains(findings[0].Detail, command) || !strings.Contains(findings[0].Detail, "process_boundary") {
		t.Fatalf("unavailable command evidence = %+v", findings)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestInspectionCannotDiscloseOutsideGrant(t *testing.T) {
	r := inspectionRequest(t)
	outside := filepath.Join(t.TempDir(), "private.txt")
	if err := os.WriteFile(outside, []byte("private-sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"path": outside})
	p := testutil.NewMock("checker", inspectCall("outside", "read_file", string(args)), inspectAnswer("unavailable"))
	h, _ := outcome.NewInspectionHarness(p)
	if _, err := h.Verify(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	for _, req := range p.Requests() {
		for _, message := range req.Messages {
			if strings.Contains(message.Content, "private-sentinel") {
				t.Fatal("private contents reached verifier")
			}
		}
	}
}

func TestInspectionOpenExecutionPolicyDoesNotExposeWorkerNarrative(t *testing.T) {
	r := inspectionRequest(t)
	outside := filepath.Join(t.TempDir(), "worker-narrative.txt")
	if err := os.WriteFile(outside, []byte("worker-private-justification"), 0600); err != nil {
		t.Fatal(err)
	}
	scope, err := authority.CompileSelection(authority.Selection{Profile: authority.FullAccess}, r.Candidate.WorkspacePath(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Authority, err = authority.NewGovernor().NewRunGrant(r.Run.AuthorityGrantID(), r.Run, scope)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Authority.AllowsReadPath(outside) {
		t.Fatal("parent execution permission was not broad")
	}
	args, _ := json.Marshal(map[string]string{"path": outside})
	p := testutil.NewMock("checker", inspectCall("outside", "read_file", string(args)), inspectCall("candidate", "read_file", `{"path":"result.txt"}`), inspectAnswer("pass", "candidate"))
	h, _ := outcome.NewInspectionHarness(p)
	if _, err := h.Verify(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	for _, req := range p.Requests() {
		for _, message := range req.Messages {
			if message.Role == provider.RoleTool && strings.Contains(message.Content, "worker-private-justification") {
				t.Fatal("worker narrative reached independent inspection")
			}
		}
	}
	if !r.Authority.AllowsReadPath(outside) {
		t.Fatal("inspection mutated parent authority")
	}
}

type mutatingInspectionProvider struct {
	*testutil.MockProvider
	path  string
	calls int
}

func (p *mutatingInspectionProvider) Stream(ctx context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	p.calls++
	if p.calls == 2 {
		if err := os.WriteFile(p.path, []byte("changed after observation"), 0600); err != nil {
			return nil, err
		}
	}
	return p.MockProvider.Stream(ctx, req)
}

func TestInspectionRejectsChangedSeal(t *testing.T) {
	r := inspectionRequest(t)
	p := &mutatingInspectionProvider{MockProvider: testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectAnswer("pass", "read")), path: filepath.Join(r.Candidate.WorkspacePath(), "result.txt")}
	h, _ := outcome.NewInspectionHarness(p)
	if _, err := h.Verify(context.Background(), r); err == nil {
		t.Fatal("changed sealed candidate accepted")
	}
}

func TestInspectionAuthenticatesExternalInputsBeforeAndAfter(t *testing.T) {
	for _, before := range []bool{true, false} {
		name := "after"
		if before {
			name = "before"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "reference.txt")
			if err := os.WriteFile(path, []byte("amount=10"), 0600); err != nil {
				t.Fatal(err)
			}
			inputs, err := work.RegisterInputs([]work.InputSpec{{Path: path}})
			if err != nil {
				t.Fatal(err)
			}
			r := inspectionRequestWithInputs(t, inputs)
			args, _ := json.Marshal(map[string]string{"path": path})
			p := &mutatingInspectionProvider{MockProvider: testutil.NewMock("checker", inspectCall("read", "read_file", string(args)), inspectAnswer("pass", "read")), path: path}
			if before {
				if err := os.WriteFile(path, []byte("amount=20"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			h, _ := outcome.NewInspectionHarness(p)
			if _, err := h.Verify(context.Background(), r); err == nil {
				t.Fatal("changed reference accepted against original contract")
			}
			if before && p.calls != 0 {
				t.Fatal("changed reference reached model")
			}
		})
	}
}

func TestInspectionUnavailableMaterializationCannotSupportPass(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reference.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7 fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	r := inspectionRequestWithInputs(t, inputs)
	args, _ := json.Marshal(map[string]string{"path": path})
	p := testutil.NewMock("checker", inspectCall("pdf", "inspect_artifact", string(args)), inspectAnswer("pass", "pdf"))
	h, _ := outcome.NewInspectionHarness(p)
	if findings, err := h.Verify(context.Background(), r); err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingUnavailable {
		t.Fatal("unavailable extractor supported verification")
	}
}
