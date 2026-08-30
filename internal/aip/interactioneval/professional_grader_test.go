package interactioneval

import (
	"context"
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
