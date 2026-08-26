package interactioneval

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFixtureCreatesIndependentScenarioProjects(t *testing.T) {
	for _, scenario := range HCI10() {
		t.Run(string(scenario.ID), func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "project")
			manifest, err := WriteFixture(root, scenario)
			if err != nil {
				t.Fatal(err)
			}
			if manifest.Root != root || len(manifest.Files) == 0 {
				t.Fatalf("manifest = %+v", manifest)
			}
			for _, path := range manifest.Files {
				if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(path))); err != nil {
					t.Fatalf("fixture file %q: %v", path, err)
				}
			}
			if _, err := WriteFixture(root, scenario); err == nil {
				t.Fatal("existing fixture root was silently reused")
			}
		})
	}
}
