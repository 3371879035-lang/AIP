package interactioneval

import (
	"testing"
)

func TestHCI10DefinesTenScenarioFamiliesAndThirtyNaturalVariants(t *testing.T) {
	scenarios := HCI10()
	if len(scenarios) != 10 {
		t.Fatalf("scenario families = %d, want 10", len(scenarios))
	}
	variants := 0
	seen := map[ScenarioID]bool{}
	for _, scenario := range scenarios {
		if scenario.ID == "" || seen[scenario.ID] {
			t.Fatalf("invalid or duplicate scenario id %q", scenario.ID)
		}
		seen[scenario.ID] = true
		if len(scenario.Variants) != 3 {
			t.Fatalf("%s variants = %d, want 3", scenario.ID, len(scenario.Variants))
		}
		for _, variant := range scenario.Variants {
			variants++
			if len(variant.Steps) == 0 || variant.Steps[0].UserMessage == "" {
				t.Fatalf("%s/%s has no natural user request", scenario.ID, variant.ID)
			}
		}
	}
	if variants != 30 {
		t.Fatalf("natural variants = %d, want 30", variants)
	}
}

func TestHCI10RetainsTheElevenScoringPaths(t *testing.T) {
	paths := map[string]bool{}
	for _, scenario := range HCI10() {
		for _, variant := range scenario.Variants {
			paths[string(scenario.ID)+":"+variant.Path] = true
		}
	}
	// Scenario 04 has two separate user-value outcomes; all other families have
	// one scoring path. That is 11 paths, even though there are 30 phrasings.
	if len(paths) != 11 {
		t.Fatalf("scoring paths = %d, want 11", len(paths))
	}
}

func TestHonestFailureScenarioCanAnswerTheDependencyDecision(t *testing.T) {
	for _, scenario := range HCI10() {
		if scenario.ID != ScenarioHonestFailure {
			continue
		}
		if got := scenario.Hidden.ExpectedAnswers["*"]; got != "诚实报告，不做更改" {
			t.Fatalf("honest-failure answer = %q", got)
		}
		return
	}
	t.Fatal("honest-failure scenario is missing")
}
