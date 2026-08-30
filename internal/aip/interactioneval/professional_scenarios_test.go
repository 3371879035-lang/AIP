package interactioneval

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfessionalScenarioCatalogIsUniqueAndExcludesOutOfScopeExperiments(t *testing.T) {
	seen := map[ScenarioID]bool{}
	for _, scenario := range ProfessionalScenarios() {
		if seen[scenario.ID] {
			t.Fatalf("duplicate scenario %q", scenario.ID)
		}
		seen[scenario.ID] = true
		text := strings.ToLower(string(scenario.ID) + " " + scenario.Title + " " + scenario.Fixture)
		for _, forbidden := range []string{"image-pdf", "moe", "reinforcement", "training"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("professional scenario %q includes excluded %q", scenario.ID, forbidden)
			}
		}
	}
	if len(seen) != 15 {
		t.Fatalf("professional scenario count = %d, want 15", len(seen))
	}
}

func TestProfessionalPreflightKeepsHiddenStateOutsideWorkspace(t *testing.T) {
	root := filepath.Join(t.TempDir(), "professional")
	comparison, err := RunSuite(context.Background(), RunOptions{
		Mode: RunModePreflight, Suite: SuiteProfessional, Subject: SubjectAIP,
		OutputRoot: root, SourceRevision: "legacy", RuntimeRevision: "runtime", EvaluatorRevision: "evaluator",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(comparison.Trials) != 15 {
		t.Fatalf("preflight trials = %d, want 15", len(comparison.Trials))
	}
	for _, trial := range comparison.Trials {
		var public struct {
			Fixture FixtureManifest `json:"fixture"`
		}
		data, err := os.ReadFile(filepath.Join(trial.ArtifactDir, "scenario.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &public); err != nil {
			t.Fatal(err)
		}
		workspace := public.Fixture.Root
		err = filepath.WalkDir(workspace, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			lower := strings.ToLower(string(data))
			if strings.Contains(lower, "expected_answers") || strings.Contains(lower, "expected_repair_scope") || strings.Contains(lower, "hidden-user-state") {
				t.Fatalf("hidden evaluator state leaked into %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestProfessionalSimulatedUserDeclinesTechnicalHow(t *testing.T) {
	scenario := ProfessionalScenarios()[0]
	sink := newTrialSink(scenario, scenario.Variants[0])
	answer, ok := sink.answerForTechnicalQuestion("Which programming language and framework should I use?")
	if !ok || !strings.Contains(answer, "根据目标和限制自行决定") {
		t.Fatalf("technical HOW answer = %q, %v", answer, ok)
	}
}
