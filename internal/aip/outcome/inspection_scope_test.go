package outcome

import (
	"encoding/json"
	"strings"
	"testing"

	"reasonix/internal/event"
)

func TestInspectionScopeIsBoundToActualObservations(t *testing.T) {
	observations := &inspectionObservations{
		host: map[string]json.RawMessage{"host-baseline-comparison": json.RawMessage(`{"changes":[]}`)},
		results: map[string]event.Tool{
			"read":    {ID: "read", Name: "read_file", Output: "test passed"},
			"run":     {ID: "run", Name: "bash", Output: "actual process output"},
			"blocked": {ID: "blocked", Name: "bash", Err: "not launched"},
			"exit":    {ID: "exit", Name: "bash", Err: "exit 1", ExitObserved: true},
		}, processBoundary: "sandbox", processNetwork: "blocked",
	}
	for _, tc := range []struct {
		name, scope, status string
		ids                 []string
		want                FindingStatus
	}{
		{"artifact", "artifact", "pass", []string{"read"}, FindingPass},
		{"comparison", "artifact", "pass", []string{"host-baseline-comparison"}, FindingPass},
		{"execution", "execution", "pass", []string{"run"}, FindingPass},
		{"observed failure", "execution", "fail", []string{"exit"}, FindingFail},
		{"file says it ran", "execution", "pass", []string{"read"}, FindingUnavailable},
		{"comparison is not execution", "execution", "pass", []string{"host-baseline-comparison"}, FindingUnavailable},
		{"blocked process", "execution", "fail", []string{"blocked"}, FindingUnavailable},
		{"file is not history", "work_history", "pass", []string{"read"}, FindingUnavailable},
		{"one process is not history", "work_history", "pass", []string{"run"}, FindingUnavailable},
		{"unknown", "unknown", "pass", []string{"read"}, FindingUnavailable},
		{"legacy omitted scope", "", "pass", []string{"read"}, FindingUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Condition wording is deliberately opaque: no language/command keywords.
			item := map[string]any{
				"id": "claim", "condition": "opaque requirement", "scope": tc.scope, "status": tc.status,
				"explanation": "Judgment", "observation_ids": tc.ids,
				"unverified_parts": []string{},
			}
			if tc.scope == "" {
				delete(item, "scope")
			}
			raw, _ := json.Marshal(map[string]any{"findings": []any{item}})
			findings, err := decodeInspection(string(raw), observations)
			if err != nil || len(findings) != 1 || findings[0].Status != tc.want {
				t.Fatalf("findings=%+v err=%v want=%s", findings, err, tc.want)
			}
			if tc.want == FindingUnavailable && !strings.Contains(findings[0].Detail, "evidence_problem") {
				t.Fatal("evidence limit was hidden")
			}
			if tc.scope == "work_history" && !strings.Contains(findings[0].Detail, observations.results[tc.ids[0]].Output) {
				t.Fatal("valid observed facts were discarded instead of limiting the claim")
			}
		})
	}
}

func TestInspectionPassRequiresCompleteConditionCoverage(t *testing.T) {
	observations := &inspectionObservations{results: map[string]event.Tool{
		"read": {ID: "read", Name: "read_file", Output: "observed artifact"},
	}}
	for _, tc := range []struct {
		name, status string
		parts        any
		include      bool
		want         FindingStatus
	}{
		{"complete", "pass", []string{}, true, FindingPass},
		{"partial", "pass", []string{"compound requirement"}, true, FindingUnavailable},
		{"missing coverage", "pass", nil, false, FindingUnavailable},
		{"null coverage", "pass", nil, true, FindingUnavailable},
		{"unavailable", "unavailable", []string{"compound requirement"}, true, FindingUnavailable},
		{"counterexample with unknown remainder", "fail", []string{"compound requirement"}, true, FindingFail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := map[string]any{
				"id": "claim", "condition": "opaque compound requirement", "scope": "artifact", "status": tc.status,
				"explanation": "Judgment", "observation_ids": []string{"read"},
			}
			if tc.include {
				item["unverified_parts"] = tc.parts
			}
			raw, _ := json.Marshal(map[string]any{"findings": []any{item}})
			findings, err := decodeInspection(string(raw), observations)
			if err != nil || len(findings) != 1 || findings[0].Status != tc.want {
				t.Fatalf("findings=%+v err=%v want=%s", findings, err, tc.want)
			}
			if !strings.Contains(findings[0].Detail, "observed artifact") {
				t.Fatal("coverage limit discarded valid observed facts")
			}
			if tc.status == "pass" && tc.want == FindingUnavailable && !strings.Contains(findings[0].Detail, "evidence_problem") {
				t.Fatal("incomplete coverage was hidden")
			}
		})
	}
}

func TestInspectionUnverifiedPartsReferToOriginalCondition(t *testing.T) {
	observations := &inspectionObservations{results: map[string]event.Tool{
		"read": {ID: "read", Name: "read_file", Output: "observed artifact"},
	}}
	for _, tc := range []struct {
		name, condition, status, explanation string
		parts                                []string
		want                                 FindingStatus
		invalid                              bool
	}{
		{"method caveat", "the final content is A", "pass", "Content A was read, without running a separate validator.", []string{}, FindingPass, false},
		{"unproved clause", "the final content is A and action B never occurred", "pass", "Only content A is observed.", []string{"action B never occurred"}, FindingUnavailable, false},
		{"explicitly required method", "the final content is A and an independent validator was run", "pass", "Content A was read, but no validator execution was observed.", []string{"an independent validator was run"}, FindingUnavailable, false},
		{"counterexample", "the final content is A and action B never occurred", "fail", "The observed content is not A.", []string{"action B never occurred"}, FindingFail, false},
		{"new method requirement", "the final content is A", "pass", "Content A was read.", []string{"a separate validator was not run"}, FindingUnavailable, true},
		{"new historical requirement", "the final content is A", "unavailable", "Content A was read.", []string{"no transient changes occurred"}, FindingUnavailable, true},
		{"invalid remainder cannot support failure", "the final content is A", "fail", "An invented method requirement.", []string{"the method was not independently replayed"}, FindingUnavailable, true},
		{"blank part", "the final content is A", "pass", "Content A was read.", []string{""}, FindingUnavailable, true},
		{"non-English clause", "el resultado contiene A y B se conserva", "pass", "A was read; B is unknown.", []string{"B se conserva"}, FindingUnavailable, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := []map[string]any{
				{"id": "claim", "condition": tc.condition, "status": tc.status, "scope": "artifact", "explanation": tc.explanation, "unverified_parts": tc.parts, "observation_ids": []string{"read"}},
				{"id": "independent", "condition": "another final result", "status": "pass", "scope": "artifact", "explanation": "Observed independently.", "unverified_parts": []string{}, "observation_ids": []string{"read"}},
			}
			raw, _ := json.Marshal(map[string]any{"findings": items})
			findings, err := decodeInspection(string(raw), observations)
			if err != nil || len(findings) != 2 || findings[0].Status != tc.want || findings[1].Status != FindingPass {
				t.Fatalf("findings=%+v err=%v", findings, err)
			}
			var detail struct {
				Parts        []string     `json:"unverified_parts"`
				Observations []event.Tool `json:"observations"`
				Problem      string       `json:"evidence_problem"`
			}
			if err := json.Unmarshal([]byte(findings[0].Detail), &detail); err != nil || len(detail.Observations) != 1 || len(detail.Parts) != len(tc.parts) {
				t.Fatalf("report or observations lost: %s; %v", findings[0].Detail, err)
			}
			if got := strings.Contains(detail.Problem, "unverified part is not quoted from the original condition"); got != tc.invalid {
				t.Fatalf("invalid report confused with a task evidence gap: %s", findings[0].Detail)
			}
		})
	}
}
