package adapter

import (
	"strings"
	"testing"

	"reasonix/internal/aip/graph"
)

func TestL1DeliveryPromptIncludesPublicRuntimeObservationEvidence(t *testing.T) {
	publication := graph.L3OutcomePublication{
		Observations: []graph.PublicObservationEvidence{{PlanID: "windows-counter", Target: "windows", Observer: "uia", Status: "passed", Passed: true, CaseCount: 2, PassedCaseCount: 2}},
	}
	prompt, err := l1DeliveryPrompt(publication, graph.L1DeliveryContext{}, "context", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"plan_id":"windows-counter"`, `"observer":"uia"`, `"passed_case_count":2`} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("L1 prompt omitted public observation field %s: %s", want, prompt)
		}
	}
	if strings.Contains(prompt, "hidden-case") || strings.Contains(prompt, "selector") {
		t.Fatalf("L1 prompt leaked case-level observation data: %s", prompt)
	}
	if !strings.Contains(prompt, "Every decision array field must contain at least one non-empty item") {
		t.Fatalf("L1 prompt did not make the decision tradeoff contract explicit: %s", prompt)
	}
}

func TestL1DeliveryPromptSeparatesAllowedDeliveryEvidenceFromContextLabels(t *testing.T) {
	publication := graph.L3OutcomePublication{EvidenceIDs: []string{"harness", "checker"}}
	prompt, err := l1DeliveryPrompt(publication, graph.L1DeliveryContext{}, `{"evidence_ids":["scope-approval","source-snapshot"]}`, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, `"allowed_evidence_ids":["checker","harness"]`) {
		t.Fatalf("L1 prompt omitted the exact public delivery evidence allowlist: %s", prompt)
	}
	if !strings.Contains(prompt, "Only values in allowed_evidence_ids may appear in any evidence_ids field") {
		t.Fatalf("L1 prompt did not distinguish delivery evidence from context labels: %s", prompt)
	}
}

func TestParseL1DeliveryReportUsesHostClassificationAndForecast(t *testing.T) {
	context := graph.L1DeliveryContext{
		WorkKind: graph.DeliveryGreenfield,
		Forecast: graph.DeliveryForecast{CapabilityKey: "new-python", Low: 0.35, High: 0.65, Basis: []string{"new task"}, Assumptions: []string{"runtime available"}, FailureFactors: []string{"API mismatch"}, RecordedBeforeRun: true},
	}
	publication := graph.L3OutcomePublication{ChangedPaths: []string{"experiment.py"}, EvidenceIDs: []string{"harness", "checker"}}
	raw := `{
		"work_kind":"modification",
		"summary":"Created the requested experiment.",
		"modules":[{"name":"experiment","purpose":"run the experiment","files":["experiment.py"],"functions":["train and evaluate"]}],
		"file_changes":[{"path":"experiment.py","change_kind":"created","purpose":"experiment entrypoint","details":["connects the platform adapter"],"user_impact":["can run a smoke test"]}],
		"decisions":[{"choice":"isolated experiment","why":"protect the platform","basis":["frozen scope"],"benefits":["reversible"],"drawbacks":["extra entrypoint"],"alternatives":["modify platform"],"risks":["API mismatch"],"mitigations":["smoke test"],"reversibility":"remove the file"}],
		"pre_run_forecast":{"low":0.99,"high":1,"recorded_before_run":true},
		"claims":[{"statement":"verified","status":"verified","evidence_ids":["harness","checker"]}],
		"evidence_ids":["harness","checker"]
	}`
	report, err := parseL1DeliveryReport(raw, context, publication)
	if err != nil {
		t.Fatal(err)
	}
	if report.WorkKind != graph.DeliveryGreenfield || report.Forecast.Low != 0.35 || report.Forecast.High != 0.65 {
		t.Fatalf("model changed host-owned delivery fields: %#v", report)
	}
}

func TestParseL1DeliveryReportRejectsOmittedChangedFile(t *testing.T) {
	context := graph.L1DeliveryContext{WorkKind: graph.DeliveryGreenfield}
	publication := graph.L3OutcomePublication{ChangedPaths: []string{"experiment.py", "README.md"}}
	raw := `{
		"summary":"Created the experiment.",
		"modules":[{"name":"experiment","purpose":"run it","files":["experiment.py"],"functions":["train"]}],
		"file_changes":[{"path":"experiment.py","change_kind":"created","purpose":"entrypoint","details":["runs training"]}],
		"decisions":[{"choice":"one file","why":"small scope","basis":["task"],"benefits":["simple"],"drawbacks":["limited"],"alternatives":["package"],"risks":["growth"],"mitigations":["refactor later"],"reversibility":"delete it"}],
		"claims":[],"evidence_ids":[]
	}`
	if _, err := parseL1DeliveryReport(raw, context, publication); err == nil {
		t.Fatal("L1 delivery accepted an omitted changed file")
	}
}

func TestStructuredReadOnlyPolicyWithProjectedContextHasNoTools(t *testing.T) {
	modelOnly := structuredReadOnlyPolicy(nil)
	if !modelOnly.ReadOnly || !modelOnly.NoTools || len(modelOnly.ReadPaths) != 0 {
		t.Fatalf("model-only structured policy = %#v", modelOnly)
	}
	withEvidence := structuredReadOnlyPolicy([]string{"source.go"})
	if !withEvidence.ReadOnly || withEvidence.NoTools || len(withEvidence.ReadPaths) != 1 {
		t.Fatalf("evidence-reading structured policy = %#v", withEvidence)
	}
}
