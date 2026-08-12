package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestPinManagedPythonCommandsHonorsExplicitInterpreterAndPinsHash(t *testing.T) {
	toolchains := t.TempDir()
	python := filepath.Join(toolchains, "python-3.12-standalone", "python", executableForPlatform("python"))
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("managed python"), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(t.TempDir(), executableForPlatform("python"))
	if err := os.WriteFile(legacy, []byte("legacy python"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIP_PYTHON", legacy)

	commands, receipts, err := PinManagedPythonCommands([]CommandSpec{{ID: "test", Command: "python -m pytest"}}, toolchains)
	if err != nil {
		t.Fatal(err)
	}
	if got := commands[0].ExecutableOverride; got != legacy {
		t.Fatalf("python override = %q, want explicit interpreter %q", got, legacy)
	}
	if len(receipts) != 1 || receipts[0].Source != "explicit-aip-python" || receipts[0].Path != legacy {
		t.Fatalf("receipt = %+v, want explicit interpreter receipt", receipts)
	}
	sum := sha256.Sum256([]byte("legacy python"))
	if got, want := receipts[0].SHA256, hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("receipt hash = %q, want %q", got, want)
	}
}

func TestPinManagedPythonCommandsRejectsPATHFallback(t *testing.T) {
	t.Setenv("AIP_PYTHON", "")
	_, _, err := PinManagedPythonCommands([]CommandSpec{{ID: "test", Command: "python -m pytest"}}, filepath.Join(t.TempDir(), "missing"))
	if err == nil {
		t.Fatal("missing managed Python unexpectedly fell back to PATH")
	}
}

func TestPinManagedPythonCommandsLeavesNonPythonCommandsUntouched(t *testing.T) {
	commands, receipts, err := PinManagedPythonCommands([]CommandSpec{{ID: "test", Command: "go test ./..."}}, filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatal(err)
	}
	if commands[0].ExecutableOverride != "" || len(receipts) != 0 {
		t.Fatalf("non-python command was changed: commands=%+v receipts=%+v", commands, receipts)
	}
}
