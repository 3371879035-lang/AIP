package work_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/work"
)

func TestRegisterInputsRecordsStableFileIdentity(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "brief.bin")
	if err := os.WriteFile(path, []byte("task brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{
		Path: path, DisplayName: "Research brief", MediaType: "application/octet-stream",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 1 || inputs[0].ID != "input-0001" || inputs[0].Path != path ||
		inputs[0].DisplayName != "Research brief" || inputs[0].MediaType != "application/octet-stream" ||
		inputs[0].Size != int64(len("task brief")) || !strings.HasPrefix(inputs[0].SHA256, "sha256:") {
		t.Fatalf("registered input = %+v", inputs)
	}
	if err := work.ValidateInputsCurrent(inputs); err != nil {
		t.Fatalf("ValidateInputsCurrent: %v", err)
	}
}

func TestRegisterInputsRejectsLeafSymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target.txt")
	link := filepath.Join(root, "link.txt")
	if err := os.WriteFile(target, []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symbolic links are unavailable on this host: %v", err)
	}
	if _, err := work.RegisterInputs([]work.InputSpec{{Path: link}}); err == nil {
		t.Fatal("leaf symlink was registered as a task input")
	}
}

func TestValidateInputsCurrentRejectsChangedBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brief.txt")
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := work.ValidateInputsCurrent(inputs); err == nil {
		t.Fatal("changed task input passed identity validation")
	}
}

func TestRegisterInputsRejectsDuplicateResolvedPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brief.txt")
	if err := os.WriteFile(path, []byte("brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := work.RegisterInputs([]work.InputSpec{{Path: path}, {Path: path}}); err == nil {
		t.Fatal("duplicate input path was registered twice")
	}
}
