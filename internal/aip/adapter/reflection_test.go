package adapter

import (
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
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

func TestParsePreReflectionNormalizesSingletonStructuredFieldsWithoutInventingClaims(t *testing.T) {
	input := strings.Replace(validReflectionJSON(),
		`"feasibility":[{"category":"direct","claim":"bounded change","basis":"project evidence"}]`,
		`"feasibility":{"category":"direct","claim":"bounded change","basis":"project evidence"}`,
		1,
	)
	report, err := parseReflectionReport(input, reflection.PhasePre, "input-hash", "", "model")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Feasibility) != 1 || report.Feasibility[0].Claim != "bounded change" {
		t.Fatalf("singleton feasibility changed: %#v", report.Feasibility)
	}
	if err := reflection.ValidateReport(report, reflection.ResearchTrigger{}); err != nil {
		t.Fatalf("normalized report lost its strict contract: %v", err)
	}
}

func TestReflectionPromptsIncludeExactStructuredContract(t *testing.T) {
	pre := preReflectionPrompt("change parser", nil, reflection.ResearchTrigger{}, "model")
	for _, required := range []string{
		`"feasibility": [{"category":"direct|approximate|blocked|unknown|needs_decision"`,
		`"decisions": [{"id":"string"`,
		`"forecast": {"capability_key":"string"`,
		"with no markdown fence or prose",
	} {
		if !strings.Contains(pre, required) {
			t.Fatalf("pre reflection prompt missing %q", required)
		}
	}

	post, err := postReflectionPrompt(semantic.BehaviorProgram{}, aipruntime.VerificationReceipt{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(post, `"research": [{"query":"string"`) {
		t.Fatal("post reflection prompt does not include the exact research schema")
	}
}

func TestResearchSourcesMustExistInToolEvidence(t *testing.T) {
	report, err := parseReflectionReport(validReflectionJSON(), reflection.PhasePre, "input-hash", "", "model")
	if err != nil {
		t.Fatal(err)
	}
	trigger := reflection.ResearchTrigger{Required: true, Reasons: []string{"architecture-decision"}}
	if _, err := bindResearchEvidence(report, trigger, `{"tool":{"Name":"web_fetch","Args":"https://other.example"}}`); err == nil {
		t.Fatal("unobserved source was accepted")
	}
	transcript := `{"tool":{"Name":"web_fetch","Args":"https://example.com/official"}}`
	bound, err := bindResearchEvidence(report, trigger, transcript)
	if err != nil {
		t.Fatal(err)
	}
	if len(bound.Research) != 1 || len(bound.Research[0].Sources) != 1 {
		t.Fatalf("verified source was not retained: %+v", bound.Research)
	}
}

func TestResearchBindingRejectsUnsupportedSourceWithoutDiscardingVerifiedResearch(t *testing.T) {
	report, err := parseReflectionReport(validReflectionJSON(), reflection.PhasePre, "input-hash", "", "model")
	if err != nil {
		t.Fatal(err)
	}
	report.Research[0].Sources = append(report.Research[0].Sources, reflection.ResearchSource{
		URL: "https://unobserved.example/paper", Title: "Unobserved", Kind: "paper", License: "not-stated",
	})
	bound, err := bindResearchEvidence(report, reflection.ResearchTrigger{Required: true}, `{"tool":{"Name":"web_fetch","Args":"https://example.com/official"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(bound.Research) != 1 || len(bound.Research[0].Sources) != 1 || bound.Research[0].Sources[0].URL != "https://example.com/official" {
		t.Fatalf("evidence binding retained unsupported source: %+v", bound.Research)
	}
	if got := strings.Join(bound.Research[0].Rejected, "\n"); !strings.Contains(got, "https://unobserved.example/paper") {
		t.Fatalf("unsupported source rejection was not recorded: %q", got)
	}
}

func TestNormalizeAttributableResearchDropsOnlySourceLessRecords(t *testing.T) {
	report, err := parseReflectionReport(validReflectionJSON(), reflection.PhasePre, "input-hash", "", "model")
	if err != nil {
		t.Fatal(err)
	}
	report.Research = append(report.Research, reflection.ResearchRecord{
		Query: "platform default directory", Findings: []string{"uses a convention"}, Relevance: "context only",
	})
	normalized := normalizeAttributableResearch(report)
	if len(normalized.Research) != 1 {
		t.Fatalf("research records = %#v", normalized.Research)
	}
	if got := strings.Join(normalized.Research[0].Rejected, "\n"); !strings.Contains(got, "host-dropped research record without an attributed HTTPS source: platform default directory") {
		t.Fatalf("missing host audit rejection: %q", got)
	}
	if err := reflection.ValidateReport(normalized, reflection.ResearchTrigger{Required: true}); err != nil {
		t.Fatalf("normalized report should retain source-backed research: %v", err)
	}
}

func TestNormalizeAttributableResearchDropsInvalidSourcesFromAnOtherwiseValidRecord(t *testing.T) {
	report, err := parseReflectionReport(validReflectionJSON(), reflection.PhasePre, "input-hash", "", "model")
	if err != nil {
		t.Fatal(err)
	}
	report.Research[0].Sources = append(report.Research[0].Sources, reflection.ResearchSource{URL: "http://untrusted.example", Title: "Untrusted", Kind: "blog"})
	normalized := normalizeAttributableResearch(report)
	if len(normalized.Research) != 1 || len(normalized.Research[0].Sources) != 1 {
		t.Fatalf("invalid source survived normalization: %#v", normalized.Research)
	}
	if got := strings.Join(normalized.Research[0].Rejected, "\n"); !strings.Contains(got, "host-rejected unattributed research source: http://untrusted.example") {
		t.Fatalf("missing invalid-source audit rejection: %q", got)
	}
	if err := reflection.ValidateReport(normalized, reflection.ResearchTrigger{Required: true}); err != nil {
		t.Fatalf("normalized source-backed record should validate: %v", err)
	}
}

func TestNormalizeAttributableResearchDoesNotInventRequiredResearch(t *testing.T) {
	report, err := parseReflectionReport(validReflectionJSON(), reflection.PhasePre, "input-hash", "", "model")
	if err != nil {
		t.Fatal(err)
	}
	report.Research = []reflection.ResearchRecord{{Query: "unsupported", Findings: []string{"claim"}, Relevance: "none"}}
	normalized := normalizeAttributableResearch(report)
	if len(normalized.Research) != 1 {
		t.Fatalf("normalization must leave all-invalid research for the repair path: %#v", normalized.Research)
	}
	if err := reflection.ValidateReport(normalized, reflection.ResearchTrigger{Required: true}); err == nil {
		t.Fatal("all-unattributed research was incorrectly accepted")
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
