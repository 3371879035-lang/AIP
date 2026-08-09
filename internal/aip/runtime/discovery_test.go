package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExplicitProjectVerificationOverridesHeuristicCommands(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"module.py":       "def value():\n    return 1\n",
		"test_module.py":  "def test_value():\n    assert True\n",
		".aip/verify.ps1": "$ErrorActionPreference = \"Stop\"\npython -m unittest -q\n",
	}
	for relative, content := range files {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inspection, err := InspectProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(inspection.Commands) != 1 || inspection.Commands[0].ID != "aip-project-verify" {
		t.Fatalf("explicit verification did not replace heuristic commands: %#v", inspection.Commands)
	}
}

func TestInspectProjectPathsSnapshotsOnlyDeclaredReferences(t *testing.T) {
	root := t.TempDir()
	for relative, content := range map[string]string{"approved.py": "value = 1\n", "private.py": "secret = 1\n"} {
		if err := os.WriteFile(filepath.Join(root, relative), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inspection, err := InspectProjectPaths(root, []string{"approved.py"})
	if err != nil {
		t.Fatal(err)
	}
	if len(inspection.Snapshot.Files) != 1 || inspection.Snapshot.Files[0].Path != "approved.py" || len(inspection.Commands) != 0 {
		t.Fatalf("restricted inspection = %#v", inspection)
	}
}

func TestSingleWritableCodePathRequiresExactlyOneImplementationCandidate(t *testing.T) {
	inspection := ProjectInspection{Snapshot: ProjectSnapshot{Files: []FileSnapshot{
		{Path: "file_advisor.py"},
		{Path: "test_file_advisor.py"},
		{Path: ".aip/verify.json"},
	}}}
	path, ok := SingleWritableCodePath(inspection)
	if !ok || path != "file_advisor.py" {
		t.Fatalf("single source candidate = %q, %t", path, ok)
	}

	inspection.Snapshot.Files = append(inspection.Snapshot.Files, FileSnapshot{Path: "format_advisor.py"})
	if path, ok := SingleWritableCodePath(inspection); ok || path != "" {
		t.Fatalf("multiple source candidates must remain unresolved: %q, %t", path, ok)
	}
}
