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
