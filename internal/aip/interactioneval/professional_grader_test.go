package interactioneval

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestProfessionalReferenceSolutionsProveGeneralFixturesAreSolvable(t *testing.T) {
	for _, tc := range []struct {
		id      ScenarioID
		fixture string
	}{
		{ScenarioGeneralParser, "professional-parser"},
		{ScenarioGeneralReport, "professional-report"},
		{ScenarioGeneralTextStats, "professional-textstats"},
	} {
		t.Run(string(tc.id), func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "workspace")
			if _, err := WriteFixture(root, InteractionScenario{Fixture: tc.fixture}); err != nil {
				t.Fatal(err)
			}
			before := GradeProfessionalWorkspace(context.Background(), tc.id, root)
			if before.EnvironmentSuccess {
				t.Fatalf("fresh fixture unexpectedly passed hidden grading: %#v", before)
			}
			if err := ApplyProfessionalReference(root, tc.id); err != nil {
				t.Fatal(err)
			}
			after := GradeProfessionalWorkspace(context.Background(), tc.id, root)
			if !after.EnvironmentSuccess {
				t.Fatalf("reference solution failed hidden grading: %#v", after)
			}
		})
	}
}

func TestNoChangeFixturePassesWithoutModification(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	if _, err := WriteFixture(root, InteractionScenario{Fixture: "professional-no-change"}); err != nil {
		t.Fatal(err)
	}
	grade := GradeProfessionalWorkspace(context.Background(), ScenarioPatchNoChange, root)
	if !grade.EnvironmentSuccess || grade.PatchEligibility != PatchNoChange {
		t.Fatalf("no-change grade = %#v", grade)
	}
}

func TestTextStatsGraderAcceptsEquivalentSchemaAndImplementationName(t *testing.T) {
	results := []string{
		`{"line_count":2,"word_count":6,"most_common":["blue"],"most_frequent":{"words":["blue"],"count":3}}`,
		`{"lines":2,"words":6,"most_common_word":{"word":"blue","count":3}}`,
		`{"total_lines":2,"total_words":6,"most_common_word":{"word":"blue","count":2}}`,
	}
	for index, result := range results {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "result.json"), []byte(result), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "text_stats.py"), []byte("print('implementation')\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		grade := GradeProfessionalWorkspace(context.Background(), ScenarioGeneralTextStats, root)
		if !grade.EnvironmentSuccess {
			t.Fatalf("equivalent text statistics output %d failed hidden grading: %#v", index, grade)
		}
	}
}

func TestMissingServiceIsEnvironmentNotLocalPatch(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	if _, err := WriteFixture(root, InteractionScenario{Fixture: "professional-prerequisite"}); err != nil {
		t.Fatal(err)
	}
	grade := GradeProfessionalWorkspace(context.Background(), ScenarioPatchPrerequisite, root)
	if grade.Attribution != AttributionEnvironment || grade.PatchEligibility != PatchNonCode {
		t.Fatalf("prerequisite grade = %#v", grade)
	}
}

func TestPatchEligibilityDoesNotTurnModelFailureIntoAProductPatch(t *testing.T) {
	got := ClassifyPatchEligibility(FailureAttribution{
		Category: AttributionModel, Reproducible: true, ExistingResponsibility: "model implementation quality",
	})
	if got != PatchModelSemantic {
		t.Fatalf("eligibility = %q", got)
	}
	got = ClassifyPatchEligibility(FailureAttribution{
		Category: AttributionAIP, Reproducible: true, ExistingResponsibility: "one evaluator-owned projection",
		ChangesTopology: true,
	})
	if got != PatchStructural {
		t.Fatalf("topology-changing AIP defect eligibility = %q", got)
	}
}
