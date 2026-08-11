package semantic

import (
	"slices"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
)

func authoringFrame(raw string) MeaningFrame {
	return MeaningFrame{
		ID: "file-advisor", RawRequest: raw, Goal: "produce file organization advice",
		ObservableOutcomes: []string{"return a JSON recommendation without changing files"},
		Requirements: []MeaningRequirement{{
			ID: "recommend", Semantics: contract.RequirementSemantics{
				Subject: "file metadata record", Trigger: "record is submitted",
				ObservableResult: "return category, age explanation, destination, and keep/archive/review recommendation",
				Constraints:      []string{"read-only", "standard library only"},
			}, SourceRefs: []string{"source:user-request"},
		}},
		NonGoals: []string{"do not delete or move files"}, AcceptanceMode: "automated JSON behavior cases",
		ExplanationLevel: contract.ExplanationGuided,
	}
}

func TestMeaningFrameProfilesCompileToSameIntentSemantics(t *testing.T) {
	frames := []MeaningFrame{
		authoringFrame("Implement a read-only JSON file advisor."),
		authoringFrame("我有些文件不知道是什么，也不敢删，请给分类建议。"),
		authoringFrame("我完全不懂编程，只想知道文件该放哪里，并且不要动我的文件。"),
	}
	var semanticHash string
	var auditHashes = map[string]bool{}
	for _, frame := range frames {
		frame = NormalizeMeaningFrame(frame)
		frameHash, err := MeaningFrameSHA256(frame)
		if err != nil {
			t.Fatal(err)
		}
		check := SpecCheckResult{Version: SpecCheckVersion, MeaningFrameSHA256: frameHash, Verdict: SpecCheckPass}
		intent, err := CompileIntent(frame, check)
		if err != nil {
			t.Fatal(err)
		}
		r := RequirementRevision{ID: "req", Version: 1, Status: Frozen, Source: SourceRecord{RawRequest: intent.RawRequest}, Requirements: []Requirement{{ID: "recommend", Description: intent.Requirements[0].Description, Semantics: intent.Requirements[0].Semantics, SourceRefs: intent.Requirements[0].SourceRefs}}}
		a := AcceptanceRevision{ID: "acc", RequirementRevisionID: "req", Status: Frozen, Cases: []BehaviorCase{{ID: "positive", RequirementIDs: []string{"recommend"}, Kind: "positive", Given: "a JSON record", When: "advice is requested", Then: "a recommendation is returned"}}, Assertions: []Acceptance{{ID: "assert", RequirementIDs: []string{"recommend"}, BehaviorIDs: []string{"positive"}, Mode: "command", Description: "JSON recommendation", Expected: "pass"}}}
		compiled, err := Compile(r, a, Implementation{Kind: "pure_function", PureFunctions: []PureFunction{{ID: "advise", Returns: TypeRecord, Body: Expr{Kind: "literal", Type: TypeRecord}}}})
		if err != nil {
			t.Fatal(err)
		}
		if semanticHash == "" {
			semanticHash = compiled.SemanticSHA256
		} else if semanticHash != compiled.SemanticSHA256 {
			t.Fatalf("equivalent profiles diverged: %s != %s", semanticHash, compiled.SemanticSHA256)
		}
		auditHashes[compiled.AuditSHA256] = true
	}
	if len(auditHashes) != 3 {
		t.Fatalf("profile audit records were not distinct: %#v", auditHashes)
	}
}

func TestApplyMeaningDecisionSplitsMixedBoundaryIntoConstraintsAndRequirements(t *testing.T) {
	frame := NormalizeMeaningFrame(MeaningFrame{
		ID: "mixed-boundary", RawRequest: "build an advisor", Goal: "return advice",
		Requirements: []MeaningRequirement{{
			ID: "req-001", Description: "return advice",
			Semantics:  contract.RequirementSemantics{Subject: "intended user", Trigger: "the requested capability is used", ObservableResult: "return advice"},
			SourceRefs: []string{"source:user-request"},
		}},
		Unknowns: []contract.IntentUnknown{{ID: "unknown-boundary", Impact: contract.ImpactHigh}},
	})
	selection := "Only use the supplied record; do not scan or move files. Classify JSON as datasets. Missing dates require review."
	updated, err := ApplyMeaningDecision(frame, contract.GuidanceDecision{
		QuestionID: "unknown-boundary", Selected: selection, Source: "user",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := updated.NonGoals, []string{"Only use the supplied record", "do not scan or move files"}; !slices.Equal(got, want) {
		t.Fatalf("non-goals = %#v, want %#v", got, want)
	}
	if len(updated.Requirements) != 3 {
		t.Fatalf("requirements = %#v, want outcome plus two boundary behaviors", updated.Requirements)
	}
	joined := updated.Requirements[1].Description + "\n" + updated.Requirements[2].Description
	if !strings.Contains(joined, "Classify JSON as datasets") || !strings.Contains(joined, "Missing dates require review") {
		t.Fatalf("positive boundary behavior was not compiled as requirements: %#v", updated.Requirements)
	}
	for _, requirement := range updated.Requirements[1:] {
		if !slices.Contains(requirement.DecisionIDs, "unknown-boundary") || !slices.Contains(requirement.SourceRefs, "source:user-request") {
			t.Fatalf("boundary requirement lost decision provenance: %#v", requirement)
		}
	}
	if err := ValidateMeaningFrame(updated); err != nil {
		t.Fatalf("compiled boundary must pass provenance validation: %v", err)
	}
}

func TestDecisionAgendaReturnsOneQuestionAndCapsAtFive(t *testing.T) {
	frame := authoringFrame("broad request")
	for _, id := range []string{"unknown-visible-outcome", "unknown-boundary", "unknown-privacy", "unknown-reversibility", "unknown-acceptance", "unknown-extra"} {
		frame.Unknowns = append(frame.Unknowns, contract.IntentUnknown{ID: id, Impact: contract.ImpactHigh, Question: id})
	}
	agenda, err := BuildDecisionAgenda(frame, 99)
	if err != nil {
		t.Fatal(err)
	}
	if agenda.MaxQuestions != 5 || len(agenda.Questions) != 5 {
		t.Fatalf("agenda did not cap questions: %#v", agenda)
	}
	if _, ok := NextDecisionQuestion(agenda); !ok {
		t.Fatal("agenda did not return its next single question")
	}
}

func TestGuidanceDoesNotAppendFreeTextRequirement(t *testing.T) {
	frame := authoringFrame("broad request")
	frame.Unknowns = []contract.IntentUnknown{{ID: "unknown-visible-outcome", Impact: contract.ImpactHigh, Question: "result?"}}
	before := len(frame.Requirements)
	updated, err := ApplyMeaningDecision(frame, contract.GuidanceDecision{QuestionID: "unknown-visible-outcome", Selected: "show a read-only JSON recommendation", Source: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Requirements) != before {
		t.Fatalf("free text was appended as a requirement: %#v", updated.Requirements)
	}
	if updated.Goal != "show a read-only JSON recommendation" || len(updated.Unknowns) != 0 {
		t.Fatalf("decision was not structurally applied: %#v", updated)
	}
}

func TestSpecCheckMustBindToFrameAndCannotInventReferences(t *testing.T) {
	frame := NormalizeMeaningFrame(authoringFrame("request"))
	hash, _ := MeaningFrameSHA256(frame)
	valid := SpecCheckResult{Version: SpecCheckVersion, MeaningFrameSHA256: hash, Verdict: SpecCheckPass}
	if err := ValidateSpecCheck(frame, valid); err != nil {
		t.Fatal(err)
	}
	invalid := valid
	invalid.Findings = []SpecFinding{{ID: "invented", Kind: "invention", Summary: "unsupported", ClaimRef: "missing", SourceRef: "source:user-request"}}
	if err := ValidateSpecCheck(frame, invalid); err == nil {
		t.Fatal("spec checker invented an unknown claim reference")
	}
}
