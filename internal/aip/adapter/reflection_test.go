package adapter

import (
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestParsePreReflectionBindsRuntimeAuthority(t *testing.T) {
	report, err := parseReflectionReport(validReflectionJSON(), reflection.PhasePre, "input-hash", "", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	if report.Version != reflection.Version || report.Phase != reflection.PhasePre || report.ProgramSHA256 != "input-hash" || report.Forecast.Model != "deepseek-v4-flash" || !report.Forecast.RecordedBeforeRun {
		t.Fatalf("report authority = %+v", report)
	}
}

func TestResearchSourcesMustExistInToolEvidence(t *testing.T) {
	report, err := parseReflectionReport(validReflectionJSON(), reflection.PhasePre, "input-hash", "", "model")
	if err != nil {
		t.Fatal(err)
	}
	trigger := reflection.ResearchTrigger{Required: true, Reasons: []string{"architecture-decision"}}
	if err := validateResearchEvidence(report, trigger, `{"tool":{"Name":"web_fetch","Args":"https://other.example"}}`); err == nil {
		t.Fatal("unobserved source was accepted")
	}
	transcript := `{"tool":{"Name":"web_fetch","Args":"https://example.com/official"}}`
	if err := validateResearchEvidence(report, trigger, transcript); err != nil {
		t.Fatal(err)
	}
}

func TestAlignmentPromptTreatsReflectionAsAdvisory(t *testing.T) {
	report, _ := parseReflectionReport(validReflectionJSON(), reflection.PhasePre, "input-hash", "", "model")
	prompt := alignmentPrompt("change parser", []string{"parser.go"}, &report)
	for _, required := range []string{"advisory evidence", "do not silently convert", "Pre-work reflection"} {
		if !strings.Contains(prompt, required) {
			t.Fatalf("alignment prompt missing %q", required)
		}
	}
}

func TestPostReflectionMustReferenceRealHarnessReceipt(t *testing.T) {
	report := reflection.Report{
		Phase: reflection.PhasePost, EvidenceRefs: []string{"invented-success.txt"},
	}
	receipt := aipruntime.VerificationReceipt{ReceiptSHA256: "receipt-hash", DiffSHA256: "diff-hash"}
	if err := validatePostReflectionEvidence(report, receipt); err == nil {
		t.Fatal("invented post-reflection evidence was accepted")
	}
	report.EvidenceRefs = []string{"verification-receipt.json", "receipt-hash"}
	if err := validatePostReflectionEvidence(report, receipt); err != nil {
		t.Fatal(err)
	}
	report.EvidenceRefs = []string{"verification_receipt.command_results[0] — trusted test output"}
	if err := validatePostReflectionEvidence(report, receipt); err != nil {
		t.Fatalf("field-level receipt reference was rejected: %v", err)
	}
	report.EvidenceRefs = []string{"verification_receipt.imaginary_success — invented field"}
	if err := validatePostReflectionEvidence(report, receipt); err == nil {
		t.Fatal("invented receipt field was accepted")
	}
	report.EvidenceRefs = []string{"verification_receipt: harness_verified=true, state=ready, stop_reason=verified"}
	receipt.HarnessVerified = true
	receipt.State = contract.StateReady
	receipt.StopReason = "verified"
	if err := validatePostReflectionEvidence(report, receipt); err != nil {
		t.Fatalf("matching receipt field values were rejected: %v", err)
	}
	report.EvidenceRefs = []string{"verification_receipt: harness_verified=true, state=ready, stop_reason=invented"}
	receipt.HarnessVerified = false
	receipt.State = contract.StateNeedsHumanReview
	if err := validatePostReflectionEvidence(report, receipt); err == nil {
		t.Fatal("mismatched receipt field values were accepted")
	}
}

func validReflectionJSON() string {
	return `{
  "feasibility":[{"category":"direct","claim":"bounded change","basis":"project evidence"}],
  "decisions":[{"id":"d1","choice":"reuse parser","why":"trusted locally","basis":["project:index"],"benefits":["small diff"],"drawbacks":["existing limits"],"risks":["edge mismatch"],"mitigations":["boundary tests"],"reversibility":"revert patch","can_do":["bounded fix"],"cannot_do":["guarantee external data"],"unknowns":["production inputs"]}],
  "research":[{"query":"official guidance","retrieved_at":"2026-07-18T00:00:00Z","sources":[{"url":"https://example.com/official","title":"Official guidance","kind":"official-docs","license":"not-stated"}],"findings":["supported"],"relevance":"supports choice"}],
  "research_skip_reason":"",
  "forecast":{"capability_key":"repository-change","model":"ignored","low":0.6,"high":0.8,"basis":["similar task"],"assumptions":["tests available"],"failure_factors":["hidden edge"],"recorded_before_run":false},
  "implemented":[],"not_implemented":[],"residual_risks":[],"manual_checks":[],"evidence_refs":[]
}`
}
