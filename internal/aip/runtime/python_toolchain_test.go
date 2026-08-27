package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

func TestPinManagedPythonCommandsPinsVersionedPythonAlias(t *testing.T) {
	toolchains := t.TempDir()
	interpreter := filepath.Join(t.TempDir(), executableForPlatform("python"))
	if err := os.WriteFile(interpreter, []byte("explicit python"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIP_PYTHON", interpreter)

	commands, receipts, err := PinManagedPythonCommands([]CommandSpec{{ID: "probe", Command: "python3.8 probe.py"}}, toolchains)
	if err != nil {
		t.Fatal(err)
	}
	if got := commands[0].ExecutableOverride; got != interpreter {
		t.Fatalf("versioned Python override = %q, want %q", got, interpreter)
	}
	if len(receipts) != 1 || receipts[0].Path != interpreter || receipts[0].Source != "explicit-aip-python" {
		t.Fatalf("versioned Python receipt = %+v", receipts)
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

func TestWrapVersionedPythonCommandsForWSLUsesHostOwnedDistroAndWorkspace(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL wrapping is a Windows-only contract")
	}
	t.Setenv("AIP_WSL_DISTRO", "Ubuntu-20.04")
	commands, err := WrapVersionedPythonCommandsForWSL([]CommandSpec{{
		ID: "compile", Command: "python3.8 -m compileall experiments/new_run",
	}}, `D:\AIP\workspace`)
	if err != nil {
		t.Fatal(err)
	}
	if len(commands) != 1 {
		t.Fatalf("commands = %#v", commands)
	}
	want := "wsl.exe --distribution Ubuntu-20.04 --cd //mnt/d/AIP/workspace -- env NO_PROXY=127.0.0.1,localhost,::1 no_proxy=127.0.0.1,localhost,::1 python3.8 -m compileall experiments/new_run"
	if got := commands[0].Command; got != want {
		t.Fatalf("command = %q, want %q", got, want)
	}
	if commands[0].ExecutableOverride != "" {
		t.Fatalf("WSL command unexpectedly inherited Windows Python override: %#v", commands[0])
	}
	if pinned, receipts, err := PinManagedPythonCommands(commands, t.TempDir()); err != nil || len(receipts) != 0 || !strings.HasPrefix(pinned[0].Command, "wsl.exe ") {
		t.Fatalf("wrapped command was not left to WSL: commands=%#v receipts=%#v err=%v", pinned, receipts, err)
	}
}

func TestWrapVersionedPythonCommandForWSLIncludesHostOwnedEnvironment(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL wrapping is a Windows-only contract")
	}
	t.Setenv("AIP_WSL_DISTRO", "Ubuntu-20.04")
	t.Setenv("AIP_WSL_PYTHONPATH", "/mnt/d/platform/hok_env:/mnt/d/platform/support")
	command, changed, err := WrapVersionedPythonCommandForWSL("python3.8 -c 'import hok'", `D:\AIP\workspace`)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("versioned Python command was not wrapped")
	}
	for _, required := range []string{
		"wsl.exe --distribution Ubuntu-20.04 --cd //mnt/d/AIP/workspace -- env",
		"NO_PROXY=127.0.0.1,localhost,::1",
		"no_proxy=127.0.0.1,localhost,::1",
		"PYTHONPATH=/mnt/d/platform/hok_env:/mnt/d/platform/support",
		"python3.8 -c",
	} {
		if !strings.Contains(command, required) {
			t.Fatalf("wrapped command %q is missing %q", command, required)
		}
	}
}

func TestWrapVersionedPythonCommandForWSLRejectsUnsafePythonPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL wrapping is a Windows-only contract")
	}
	t.Setenv("AIP_WSL_DISTRO", "Ubuntu-20.04")
	t.Setenv("AIP_WSL_PYTHONPATH", "/mnt/d/platform/../secret")
	if _, _, err := WrapVersionedPythonCommandForWSL("python3.8 -m compileall app", `D:\AIP\workspace`); err == nil {
		t.Fatal("unsafe WSL Python path was accepted")
	}
}

func TestWrapVersionedPythonCommandsForWSLRejectsUnsafeDistro(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL wrapping is a Windows-only contract")
	}
	t.Setenv("AIP_WSL_DISTRO", "Ubuntu; rm -rf /")
	if _, err := WrapVersionedPythonCommandsForWSL([]CommandSpec{{ID: "compile", Command: "python3.8 -m compileall run"}}, `D:\AIP\workspace`); err == nil {
		t.Fatal("unsafe WSL distro was accepted")
	}
}
