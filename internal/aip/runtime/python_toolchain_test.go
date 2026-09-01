package runtime

import (
	"runtime"
	"strings"
	"testing"
)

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
