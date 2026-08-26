package interactioneval

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	aipruntime "reasonix/internal/aip/runtime"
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

func TestWriteFixtureKeepsExpectedRuntimeOutputsOutOfTheCandidateDiff(t *testing.T) {
	scenario, ok := FindScenario(ScenarioOfflineImagePDF)
	if !ok {
		t.Fatal("missing offline image to PDF scenario")
	}
	root := filepath.Join(t.TempDir(), "project")
	manifest, err := WriteFixture(root, scenario)
	if err != nil {
		t.Fatal(err)
	}
	ignore, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ignore), "Downloads/*.pdf") {
		t.Fatalf("expected PDF runtime product is not ignored: %q", ignore)
	}
	if !containsFixturePath(manifest.Files, ".gitignore") {
		t.Fatalf("manifest did not record generated .gitignore: %+v", manifest)
	}
	workspace, err := aipruntime.PrepareIsolatedWorkspace(root, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	pdf := filepath.Join(workspace.Root, "Downloads", "example.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.4\nfixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace.Root, "image_to_pdf.py"), []byte("print('tool')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changes, err := workspace.Changes()
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range changes {
		if change.Path == "Downloads/example.pdf" {
			t.Fatalf("expected runtime PDF leaked into candidate changes: %+v", changes)
		}
	}
	diff, _, err := workspace.CanonicalDiff()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diff), "Downloads/example.pdf") || !strings.Contains(string(diff), "image_to_pdf.py") {
		t.Fatalf("candidate diff did not preserve source/runtime boundary:\n%s", diff)
	}
}

func containsFixturePath(paths []string, wanted string) bool {
	for _, path := range paths {
		if path == wanted {
			return true
		}
	}
	return false
}
