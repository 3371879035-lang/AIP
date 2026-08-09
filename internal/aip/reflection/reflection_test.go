package reflection

import "testing"

func TestAssessResearchTriggersOnExternalRisk(t *testing.T) {
	trigger := AssessResearch(ResearchSignals{NewDependency: true, SecurityOrLegal: true})
	if !trigger.Required || len(trigger.Reasons) != 2 {
		t.Fatalf("trigger = %+v", trigger)
	}
}

func TestValidatePreReportRequiresDecisionTradeoffsAndResearch(t *testing.T) {
	trigger := AssessResearch(ResearchSignals{ExternalFact: true})
	report := validPreReport()
	report.Research = nil
	if err := ValidateReport(report, trigger); err == nil {
		t.Fatal("required research was omitted")
	}
	report = validPreReport()
	report.Decisions[0].Mitigations = nil
	if err := ValidateReport(report, trigger); err == nil {
		t.Fatal("decision without risk mitigation was accepted")
	}
	report = validPreReport()
	report.Decisions[0].CannotDo = nil
	if err := ValidateReport(report, trigger); err != nil {
		t.Fatalf("bounded decision with no additional prohibition was rejected: %v", err)
	}
	report = validPreReport()
	report.Decisions[0].Risks = nil
	report.Decisions[0].Unknowns = nil
	if err := ValidateReport(report, trigger); err == nil {
		t.Fatal("decision without either risk or unknown was accepted")
	}
	report = validPreReport()
	report.Research[0].Sources[0].License = ""
	if err := ValidateReport(report, trigger); err == nil {
		t.Fatal("research source without license status was accepted")
	}
}

func TestValidateForecastSeparatesPredictionFromOutcome(t *testing.T) {
	report := validPreReport()
	report.Forecast.Low = 0.9
	report.Forecast.High = 0.7
	if err := ValidateReport(report, AssessResearch(ResearchSignals{ExternalFact: true})); err == nil {
		t.Fatal("inverted forecast interval was accepted")
	}
}

func TestAssessResearchKeepsLocalArchitectureAndPerformanceOptional(t *testing.T) {
	trigger := AssessResearch(ResearchSignals{ArchitectureDecision: true, PerformanceClaim: true, UnfamiliarApproach: true})
	if trigger.Required || len(trigger.Reasons) != 0 {
		t.Fatalf("local design signals unexpectedly required web research: %+v", trigger)
	}
}

func TestLocalRegressionMayRecordResearchSkip(t *testing.T) {
	report := validPreReport()
	report.Research = nil
	report.ResearchSkipReason = "controlled local regression with no external dependency or unstable fact"
	if err := ValidateReport(report, AssessResearch(ResearchSignals{})); err != nil {
		t.Fatal(err)
	}
}

func TestPostReportRequiresReceiptEvidenceAndCannotDeclareSuccess(t *testing.T) {
	report := Report{
		Version: Version, Phase: PhasePost, ProgramSHA256: "program-hash",
		Implemented: []string{"requested behavior"}, ResidualRisks: []string{"manual usability review"},
		EvidenceRefs: []string{"verification-receipt.json"}, ForecastRef: "pre-reflection.json",
	}
	if err := ValidateReport(report, ResearchTrigger{}); err != nil {
		t.Fatal(err)
	}
	report.EvidenceRefs = nil
	if err := ValidateReport(report, ResearchTrigger{}); err == nil {
		t.Fatal("post reflection without harness evidence was accepted")
	}
}

func validPreReport() Report {
	return Report{
		Version: Version, Phase: PhasePre, ProgramSHA256: "candidate-hash",
		Feasibility: []FeasibilityPart{{Category: FeasibilityDirect, Claim: "implement the bounded behavior", Basis: "project evidence"}},
		Decisions: []DecisionExplanation{{
			ID: "decision-1", Choice: "reuse the existing parser", Why: "the project already trusts it",
			Basis: []string{"project:index"}, Benefits: []string{"smaller change"}, Drawbacks: []string{"keeps current parser limits"},
			Risks: []string{"edge case mismatch"}, Mitigations: []string{"freeze boundary tests"},
			Reversibility: "revert the isolated patch", CanDo: []string{"bounded change"}, CannotDo: []string{"guarantee every external input"},
			Unknowns: []string{"unseen production data"},
		}},
		Research: []ResearchRecord{{
			Query: "official parser compatibility guidance", RetrievedAt: "2026-07-18T00:00:00Z",
			Sources:  []ResearchSource{{URL: "https://example.com/official", Title: "Official guidance", Kind: "official-docs", License: "not-stated"}},
			Findings: []string{"the existing API remains supported"}, Relevance: "supports the bounded choice",
		}},
		Forecast: ModelForecast{CapabilityKey: "repository-change", Model: "test-model", Low: 0.6, High: 0.8,
			Basis: []string{"similar verified task"}, Assumptions: []string{"tests remain available"}, FailureFactors: []string{"hidden edge case"}, RecordedBeforeRun: true},
	}
}
