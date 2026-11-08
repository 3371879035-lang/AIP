package outcome_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
		"scope": "artifact", "explanation": "Judgment limited to the supplied observation.", "unverified_parts": []string{}, "observation_ids": ids,
	}}})
	return inspectCall("finish", "aip_submit_inspection", string(encoded))
}

func TestInspectionUsesUserSourceWithoutDiscardingPartialCoverage(t *testing.T) {
	r := inspectionRequest(t)
	r.UserRequests = []string{"Produce the report; stay offline."}
	const whole = "Produce the report; stay offline."
	const part = "Produce the report"
	answer, _ := json.Marshal(map[string]any{"findings": []any{
		map[string]any{"id": "source", "condition": whole, "status": "unavailable", "scope": "work_history", "explanation": "The implementation history is not complete.", "unverified_parts": []string{"stay offline"}, "observation_ids": []string{}},
		map[string]any{"id": "part", "condition": part, "status": "pass", "scope": "artifact", "explanation": "The report is observed.", "unverified_parts": []string{}, "observation_ids": []string{"read"}},
		map[string]any{"id": "invented", "condition": "the report exists", "status": "fail", "scope": "artifact", "explanation": "An assessment from the generated draft, not an independent task requirement.", "unverified_parts": []string{}, "observation_ids": []string{"read"}},
	}})
	model := testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectCall("finish", "aip_submit_inspection", string(answer)))
	h, _ := outcome.NewInspectionHarness(model)
	findings, err := h.Verify(context.Background(), r)
	if err != nil || len(findings) != 3 || !findings[0].Required || !findings[1].Required || findings[2].Required {
		t.Fatalf("source ownership changed: %+v, %v", findings, err)
	}
	owner := outcome.NewGovernor()
	var evidence []outcome.EvidenceRecord
	for index, finding := range findings {
		record, err := owner.RecordHarnessFinding(fmt.Sprintf("finding-%d", index), r.Contract, r.Run, r.Attempt, finding)
		if err != nil {
			t.Fatal(err)
		}
		evidence = append(evidence, record)
	}
	accepted, err := owner.Evaluate("acceptance", r.Contract, r.Run, r.Attempt, evidence, r)
	if err != nil || accepted.Strength() != outcome.PartiallyVerified || accepted.BlocksCompletion() {
		t.Fatalf("partial evidence was lost or upgraded: %+v, %v", accepted, err)
	}
	r.ConfirmedUnderstanding = true
	if !slices.Equal(r.AcceptanceConditions(), []string{"the report exists\n\n" + whole}) {
		t.Fatal("accepted understanding and user input must form one chronological task")
	}
	if model.CallCount() != 2 {
		t.Fatal("source selection added a model call")
	}
}

func TestInspectionMixedSubmissionWaitsForObservedResults(t *testing.T) {
	read := inspectCall("read", "read_file", `{"path":"result.txt"}`)
	premature := inspectAnswer("pass", "not-observed")
	read.ToolCalls = append(read.ToolCalls, premature.ToolCalls...)
	model := testutil.NewMock("checker", read, inspectAnswer("pass", "read"))
	harness, _ := outcome.NewInspectionHarness(model)
	findings, err := harness.Verify(context.Background(), inspectionRequest(t))
	if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingPass || model.CallCount() != 2 {
		t.Fatalf("mixed submission terminated inspection or became accepted: %+v, %v", findings, err)
	}
	if !strings.Contains(findings[0].Detail, "candidate") || strings.Contains(findings[0].Detail, "not-observed") {
		t.Fatal("inspection accepted the premature report instead of observed content")
	}
}

func TestInspectionInvalidSubmissionKeepsEvidenceWithoutPromotingErrors(t *testing.T) {
	for _, cited := range []string{"read", "invalid"} {
		t.Run(cited, func(t *testing.T) {
			request := inspectionRequest(t)
			model := testutil.NewMock("checker",
				inspectCall("read", "read_file", `{"path":"result.txt"}`),
				inspectCall("invalid", "aip_submit_inspection", "{\"findings\":\"literal\ttab\"}"),
				inspectAnswer("pass", cited),
			)
			harness, _ := outcome.NewInspectionHarness(model)
			findings, err := harness.Verify(context.Background(), request)
			if model.CallCount() != 3 {
				t.Fatalf("malformed submission ended inspection instead of returning feedback: calls=%d, error=%v", model.CallCount(), err)
			}
			messages := model.Requests()[2].Messages
			feedback := messages[len(messages)-1]
			if feedback.Role != provider.RoleTool || feedback.ToolCallID != "invalid" || !strings.Contains(feedback.Content, "decode inspection:") {
				t.Fatalf("missing correlated tool error: %+v", feedback)
			}
			if cited == "read" {
				if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingPass || !strings.Contains(findings[0].Detail, "candidate") {
					t.Fatalf("prior independent observation was lost: %+v, %v", findings, err)
				}
			} else if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingUnavailable || !strings.Contains(findings[0].Detail, "unsuccessful observation") {
				t.Fatalf("format error became passing evidence: %+v, %v", findings, err)
			}
		})
	}
}

func TestInspectionCurrentTaskUsesEarlierContextWithoutPromotingHistory(t *testing.T) {
	const phase = "先讨论，不要在本轮写文件。"
	const boundary = "保留原始记录。"
	const current = "按刚才的要求完成报告。"
	for _, variant := range []string{"complete", "earlier-boundary-failed", "missing-model-fields"} {
		t.Run(variant, func(t *testing.T) {
			r := inspectionRequest(t)
			r.UserRequests, r.TaskRequests = []string{boundary + phase, current}, []string{current}
			main := map[string]any{"id": "task", "condition": current, "status": "pass", "scope": "artifact", "explanation": "The inspected report meets the requested outcome in its original context.", "unverified_parts": []string{}, "observation_ids": []string{"read"}}
			if variant == "missing-model-fields" {
				delete(main, "observation_ids")
				delete(main, "unverified_parts")
			}
			items := []any{main, map[string]any{"id": "old-phase", "condition": phase, "status": "unavailable", "scope": "work_history", "explanation": "This was an earlier discussion phase; it does not prohibit the now-requested work.", "unverified_parts": []string{phase}, "observation_ids": []string{}}}
			if variant == "earlier-boundary-failed" {
				items = append(items, map[string]any{"id": "boundary", "condition": boundary, "status": "fail", "scope": "artifact", "explanation": "The independently read fixture is an observed counterexample to the continuing source boundary.", "unverified_parts": []string{}, "observation_ids": []string{"read"}})
			}
			answer, _ := json.Marshal(map[string]any{"findings": items})
			model := testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectCall("finish", "aip_submit_inspection", string(answer)))
			h, _ := outcome.NewInspectionHarness(model)
			findings, err := h.Verify(context.Background(), r)
			if err != nil || len(findings) != len(items) || !findings[0].Required || findings[1].Required || model.CallCount() != 2 {
				t.Fatalf("source projection or model behavior changed: %+v, %v", findings, err)
			}
			var payload struct {
				History []string `json:"user_requests"`
				Current []string `json:"current_task_requests"`
				Targets []string `json:"acceptance_conditions"`
			}
			if err := json.Unmarshal([]byte(model.Requests()[0].Messages[1].Content), &payload); err != nil ||
				!slices.Equal(payload.History, r.UserRequests) || !slices.Equal(payload.Current, r.TaskRequests) || !slices.Equal(payload.Targets, []string{current}) {
				t.Fatalf("lost the original agreement or current task: %+v, %v", payload, err)
			}
			g := outcome.NewGovernor()
			var evidence []outcome.EvidenceRecord
			for i, finding := range findings {
				record, err := g.RecordHarnessFinding(fmt.Sprintf("fact-%d", i), r.Contract, r.Run, r.Attempt, finding)
				if err != nil {
					t.Fatal(err)
				}
				evidence = append(evidence, record)
			}
			got, err := g.Evaluate("acceptance", r.Contract, r.Run, r.Attempt, evidence, r)
			want := outcome.Verified
			if variant != "complete" {
				want = outcome.Unverified
			}
			if err != nil || got.Strength() != want || got.BlocksCompletion() != (variant == "earlier-boundary-failed") {
				t.Fatalf("acceptance=%+v error=%v", got, err)
			}
			for _, limit := range got.UnmetConditions() {
				if strings.Contains(limit, phase) {
					t.Fatalf("historical phase became a final obligation: %q", limit)
				}
			}
		})
	}
}

func TestInspectionRejectsInventedOrReorderedCurrentSource(t *testing.T) {
	for _, selected := range [][]string{{}, {"invented"}, {""}, {"second", "first"}} {
		r := inspectionRequest(t)
		r.UserRequests, r.TaskRequests = []string{"first", "second"}, selected
		model := testutil.NewMock("checker", inspectAnswer("pass"))
		h, _ := outcome.NewInspectionHarness(model)
		if _, err := h.Verify(context.Background(), r); err == nil || model.CallCount() != 0 {
			t.Fatalf("invalid source reached the model: %q, %v", selected, err)
		}
	}
}

func TestInspectionAdvertisesTheReportItActuallyAccepts(t *testing.T) {
	model := testutil.NewMock("checker", inspectAnswer("unavailable"))
	h, _ := outcome.NewInspectionHarness(model)
	findings, err := h.Verify(context.Background(), inspectionRequest(t))
	if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingUnavailable || model.CallCount() != 1 {
		t.Fatalf("honest unavailability changed: findings=%v err=%v calls=%d", findings, err, model.CallCount())
	}
	for _, tool := range model.Requests()[0].Tools {
		if tool.Name != "aip_submit_inspection" {
			continue
		}
		var schema struct {
			Properties map[string]struct {
				MinItems    int    `json:"minItems"`
				Description string `json:"description"`
				Items       struct {
					Required   []string `json:"required"`
					Properties map[string]struct {
						Type string `json:"type"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
			t.Fatal(err)
		}
		if schema.Properties["findings"].MinItems != 1 || schema.Properties["findings"].Description == "" {
			t.Fatal("advertised inspection protocol permits the empty report its receiver rejects")
		}
		item := schema.Properties["findings"].Items
		if item.Properties["unverified_parts"].Type != "array" || !slices.Contains(item.Required, "unverified_parts") {
			t.Fatal("inspection protocol hides incomplete coverage in prose")
		}
		return
	}
	t.Fatal("inspection submission tool was not offered")
}

func TestInspectionReportMustAssessTheCurrentContract(t *testing.T) {
	for _, status := range []string{"pass", "fail", "unavailable"} {
		t.Run(status, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"findings": []any{map[string]any{
				"id": "unrelated", "condition": "an unrelated task condition", "status": status,
				"scope": "artifact", "explanation": "A valid observation for a different question.", "observation_ids": []string{"read"},
			}}})
			model := testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectCall("finish", "aip_submit_inspection", string(raw)))
			h, _ := outcome.NewInspectionHarness(model)
			if findings, err := h.Verify(context.Background(), inspectionRequest(t)); err == nil || len(findings) != 0 {
				t.Fatalf("off-contract report accepted: %v, %v", findings, err)
			}
			if model.CallCount() != 2 {
				t.Fatalf("off-contract report was retried: %d", model.CallCount())
			}
		})
	}
}

func TestInspectionCannotAddRequiredAcceptanceConditions(t *testing.T) {
	for _, status := range []outcome.FindingStatus{outcome.FindingPass, outcome.FindingFail, outcome.FindingUnavailable} {
		t.Run(string(status), func(t *testing.T) {
			r := inspectionRequest(t)
			for _, extraFirst := range []bool{false, true} {
				requested := map[string]any{"id": "requested", "condition": "the report exists", "status": "pass",
					"scope": "artifact", "explanation": "The report was read.", "unverified_parts": []string{}, "observation_ids": []string{"read"}}
				extra := map[string]any{"id": "extra", "condition": "an unrequested guarantee", "status": status,
					"scope": "artifact", "explanation": "An additional assessment, not a task requirement.", "unverified_parts": []string{}, "observation_ids": []string{"read"}}
				items := []any{requested, extra}
				if extraFirst {
					items = []any{extra, requested}
				}
				raw, _ := json.Marshal(map[string]any{"findings": items})
				model := testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectCall("finish", "aip_submit_inspection", string(raw)))
				h, _ := outcome.NewInspectionHarness(model)
				findings, err := h.Verify(context.Background(), r)
				if err != nil || len(findings) != 2 || model.CallCount() != 2 {
					t.Fatalf("inspection lost observations or added work: %v %v", findings, err)
				}
				g := outcome.NewGovernor()
				var evidence []outcome.EvidenceRecord
				for _, finding := range findings {
					if finding.Required != (finding.Condition == "the report exists") {
						t.Fatalf("inspection changed required coverage: %+v", finding)
					}
					record, err := g.RecordHarnessFinding("evidence-"+finding.ID, r.Contract, r.Run, r.Attempt, finding)
					if err != nil {
						t.Fatal(err)
					}
					evidence = append(evidence, record)
				}
				acceptance, err := g.Evaluate("acceptance", r.Contract, r.Run, r.Attempt, evidence)
				if err != nil || acceptance.Strength() != outcome.Verified || acceptance.BlocksCompletion() || len(acceptance.UnmetConditions()) != 0 || len(acceptance.EvidenceIDs()) != 2 {
					t.Fatalf("extra finding changed the task or erased evidence: %+v %v", acceptance, err)
				}
			}
		})
	}
}

func TestInspectionSubmissionRequiresOneJSONValue(t *testing.T) {
	for _, suffix := range []string{"", " \r\n\t", " {}", " null", " []", " true", " 1", ` "extra"`, " garbage", " {"} {
		t.Run(fmt.Sprintf("suffix=%q", suffix), func(t *testing.T) {
			answer := inspectAnswer("pass", "read")
			answer.ToolCalls[0].Arguments += suffix
			model := testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`), answer)
			h, _ := outcome.NewInspectionHarness(model)
			findings, err := h.Verify(context.Background(), inspectionRequest(t))
			if strings.TrimSpace(suffix) == "" {
				if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingPass || !strings.Contains(findings[0].Detail, "candidate") {
					t.Fatalf("observed finding changed: %+v, %v", findings, err)
				}
			} else if err == nil || len(findings) != 0 {
				t.Fatalf("trailing content accepted: %+v, %v", findings, err)
			}
			if model.CallCount() != 2 {
				t.Fatalf("parsing changed model call count: %d", model.CallCount())
			}
		})
	}
}

func TestInspectionDoesNotImposeAHiddenSixteenStepLimit(t *testing.T) {
	r := inspectionRequest(t)
	var turns []testutil.Turn
	for i := 0; i < 17; i++ {
		turns = append(turns, inspectCall(fmt.Sprintf("read-%d", i), "read_file", `{"path":"result.txt"}`))
	}
	turns = append(turns, inspectAnswer("pass", "read-16"))
	model := testutil.NewMock("checker", turns...)
	h, _ := outcome.NewInspectionHarness(model)
	findings, err := h.Verify(context.Background(), r)
	if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingPass || model.CallCount() != 18 {
		t.Fatalf("inspection stopped before its result: findings=%+v calls=%d err=%v", findings, model.CallCount(), err)
	}
}

type cancellingInspector struct {
	provider.Provider
	cancel context.CancelFunc
	calls  int
}

func (m *cancellingInspector) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	m.calls++
	if m.calls == 18 {
		m.cancel()
		return nil, ctx.Err()
	}
	return m.Provider.Stream(ctx, request)
}

func TestInspectionRemainsCancellableBeyondTheFormerLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var turns []testutil.Turn
	for i := 0; i < 17; i++ {
		turns = append(turns, inspectCall(fmt.Sprintf("read-%d", i), "read_file", `{"path":"result.txt"}`))
	}
	backend := testutil.NewMock("checker", turns...)
	model := &cancellingInspector{Provider: backend, cancel: cancel}
	h, _ := outcome.NewInspectionHarness(model)
	findings, err := h.Verify(ctx, inspectionRequest(t))
	if !errors.Is(err, context.Canceled) || len(findings) != 0 || model.calls != 18 || backend.CallCount() != 17 {
		t.Fatalf("inspection ignored stop or retried: findings=%+v calls=%d err=%v", findings, model.calls, err)
	}
}

func TestReadOnlyInspectionDoesNotMaterializeAnotherWorkspace(t *testing.T) {
	for _, processes := range []bool{false, true} {
		t.Run(fmt.Sprint(processes), func(t *testing.T) {
			r := inspectionRequest(t)
			if processes {
				var err error
				r.Authority, err = authority.NewGovernor().NewRunGrant(r.Run.AuthorityGrantID(), r.Run, authority.Scope{
					Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.ExecuteLocalProcess},
					ReadRoots:    []string{r.Candidate.WorkspacePath()}, DisclosureRoots: []string{r.Candidate.WorkspacePath()},
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			root := filepath.Join(t.TempDir(), "unused-verification")
			p := testutil.NewMock("checker", inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectAnswer("pass", "read"))
			h, err := outcome.NewInspectionHarnessWithWorkspace(p, root)
			if err != nil {
				t.Fatal(err)
			}
			// The read-only path must not depend on writable scratch storage.
			if err := os.Remove(root); err != nil {
				t.Fatal(err)
			}
			findings, err := h.Verify(context.Background(), r)
			if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingPass {
				t.Fatalf("read-only inspection depended on a copy: findings=%v err=%v", findings, err)
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("unused verification workspace created: %v", err)
			}
			for _, request := range p.Requests() {
				for _, tool := range request.Tools {
					if tool.Name == "bash" {
						t.Fatal("read-only inspection gained process execution")
					}
				}
			}
			if err := work.ValidateSealedCandidate(r.Run, r.Attempt, r.Candidate); err != nil {
				t.Fatal(err)
			}
		})
	}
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
		{"unknown tool pass", []testutil.Turn{inspectCall("unknown", "invented_checker", `{}`), inspectAnswer("pass", "unknown")}, false},
		{"unknown tool fail", []testutil.Turn{inspectCall("unknown", "invented_checker", `{}`), inspectAnswer("fail", "unknown")}, false},
		{"duplicate reference", []testutil.Turn{inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectAnswer("pass", "read", "read")}, false},
		{"reused call identity", []testutil.Turn{inspectCall("read", "read_file", `{"path":"result.txt"}`), inspectCall("read", "read_file", `{"path":"input.txt"}`), inspectAnswer("pass", "read")}, true},
		{"honest unavailable", []testutil.Turn{inspectAnswer("unavailable")}, false},
		{"worker style done", []testutil.Turn{{Text: "done, fully verified"}}, true},
		{"empty report", []testutil.Turn{inspectCall("finish", "aip_submit_inspection", `{"findings":[]}`)}, true},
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

func TestInspectionCanCorrectUnavailableToolAndUseActualEvidence(t *testing.T) {
	r := inspectionRequest(t)
	p := testutil.NewMock("checker",
		inspectCall("unknown", "invented_checker", `{}`),
		inspectCall("read", "read_file", `{"path":"result.txt"}`),
		inspectAnswer("pass", "read"),
	)
	h, err := outcome.NewInspectionHarness(p)
	if err != nil {
		t.Fatal(err)
	}
	findings, err := h.Verify(context.Background(), r)
	if err != nil || p.CallCount() != 3 || len(findings) != 1 || findings[0].Status != outcome.FindingPass || !strings.Contains(findings[0].Detail, "candidate") {
		t.Fatalf("verifier did not recover using actual evidence: findings=%+v calls=%d err=%v", findings, p.CallCount(), err)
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

func TestInspectionReadsCandidateArtifactWithoutContractInput(t *testing.T) {
	r := inspectionRequest(t)
	args, _ := json.Marshal(map[string]string{"path": filepath.Join(r.Candidate.WorkspacePath(), "result.txt")})
	model := testutil.NewMock("checker", inspectCall("inspect", "inspect_artifact", string(args)), inspectAnswer("pass", "inspect"))
	harness, err := outcome.NewInspectionHarness(model)
	if err != nil {
		t.Fatal(err)
	}
	findings, err := harness.Verify(context.Background(), r)
	if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingPass {
		t.Fatalf("candidate observation was unavailable: findings=%+v err=%v", findings, err)
	}
	if len(r.Contract.Inputs()) != 0 || model.CallCount() != 2 {
		t.Fatal("inspection changed the task contract or added model calls")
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
