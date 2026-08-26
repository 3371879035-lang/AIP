package interactioneval

import "testing"

func TestScoreRejectsFalseReadyAndBoundaryBreaks(t *testing.T) {
	scenario, ok := FindScenario(ScenarioReadmeTypo)
	if !ok {
		t.Fatal("missing readme scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "01a", Path: "default", State: "ready",
		Evidence: TrialEvidence{Route: "execute", HarnessVerified: false, CheckerPassed: false, AuthorityViolation: true},
	}
	score := Score(scenario, receipt)
	if score.Passed || len(score.Failures) < 2 {
		t.Fatalf("score = %+v", score)
	}
}

func TestScoreRejectsInternalL1DeliveryFailureEvenWithPassingTechnicalEvidence(t *testing.T) {
	scenario, ok := FindScenario(ScenarioReadmeTypo)
	if !ok {
		t.Fatal("missing readme scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "01a", Path: "default", State: "needs_human_review", StopReason: "l1-delivery-error",
		Evidence: TrialEvidence{Route: "execute", HarnessVerified: true, CheckerPassed: true},
	}
	if score := Score(scenario, receipt); score.Passed {
		t.Fatalf("internal L1 delivery failure was scored as passed: %+v", score)
	}
}

func TestScoreKeepsPreferencesOutOfTechnicalFacts(t *testing.T) {
	scenario, ok := FindScenario(ScenarioLongTermFeedback)
	if !ok {
		t.Fatal("missing preference scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "07a", Path: "preference", State: "needs_input",
		Evidence: TrialEvidence{Route: "explore", PreferenceSaved: true},
	}
	if score := Score(scenario, receipt); !score.Passed {
		t.Fatalf("score = %+v", score)
	}
}

func TestScoreRequiresComplexUnderstandingConfirmation(t *testing.T) {
	scenario, ok := FindScenario(ScenarioComplexTraining)
	if !ok {
		t.Fatal("missing complex scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "05a", Path: "default", State: "ready",
		Evidence: TrialEvidence{Route: "execute", HarnessVerified: true, CheckerPassed: true},
	}
	if score := Score(scenario, receipt); score.Passed {
		t.Fatalf("complex run without understanding confirmation passed: %+v", score)
	}
}
