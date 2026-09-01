package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoverExecutionCapabilitiesReportsPathExecutablesUniformly(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"node", "go", "project-check", "python"} {
		path := filepath.Join(dir, executableForPlatform(name))
		if err := os.WriteFile(path, []byte("fixture"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("PATHEXT", ".EXE;.COM;.CMD;.BAT")
	t.Setenv("AIP_PYTHON", "")

	capabilities := DiscoverExecutionCapabilities(filepath.Join(t.TempDir(), "missing"), []CommandSpec{
		{ID: "project-verify", Command: "project-check verify"},
		{ID: "unavailable-verify", Command: "unavailable-project-check verify"},
	})
	for _, executable := range []string{"node", "go", "project-check", "python"} {
		if !capabilities.SupportsExecutable(executable) {
			t.Fatalf("PATH capability %q missing: %#v", executable, capabilities)
		}
	}
	if len(capabilities.ProjectCommandIDs) != 1 || capabilities.ProjectCommandIDs[0] != "project-verify" {
		t.Fatalf("runnable project command facts = %#v", capabilities.ProjectCommandIDs)
	}
}

func TestPinSelectedCommandExecutablesUsesOneRuleAcrossRuntimes(t *testing.T) {
	dir := t.TempDir()
	contents := map[string]string{
		"python": "python runtime", "node": "node runtime", "go": "go runtime", "project-check": "file runtime",
	}
	for name, content := range contents {
		if err := os.WriteFile(filepath.Join(dir, executableForPlatform(name)), []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("PATHEXT", ".EXE;.COM;.CMD;.BAT")
	t.Setenv("AIP_PYTHON", "")
	commands := []CommandSpec{
		{ID: "python", Command: "python verify.py"},
		{ID: "node", Command: "node verify.js"},
		{ID: "go", Command: "go test ./..."},
		{ID: "file", Command: "project-check verify"},
	}
	wantNames := map[string]string{"python": "python", "node": "node", "go": "go", "file": "project-check"}
	capabilities := DiscoverExecutionCapabilities(filepath.Join(t.TempDir(), "missing"), commands)
	pinned, receipts, err := PinSelectedCommandExecutables(commands, filepath.Join(t.TempDir(), "missing"), capabilities)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipts) != len(contents) {
		t.Fatalf("executable receipts = %#v", receipts)
	}
	for index, command := range pinned {
		if command.ExecutableOverride == "" {
			t.Fatalf("command %q was not pinned: %#v", command.ID, command)
		}
		if receipts[index].Name != wantNames[command.ID] || receipts[index].Source != "path" {
			t.Fatalf("command %q receipt = %#v", command.ID, receipts[index])
		}
	}
}

func TestPinSelectedCommandExecutablesHonorsExplicitRuntimeConfiguration(t *testing.T) {
	dir := t.TempDir()
	pathPython := filepath.Join(dir, executableForPlatform("python"))
	configuredPython := filepath.Join(t.TempDir(), executableForPlatform("python"))
	if err := os.WriteFile(pathPython, []byte("path python"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configuredPython, []byte("configured python"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("PATHEXT", ".EXE;.COM;.CMD;.BAT")
	t.Setenv("AIP_PYTHON", configuredPython)
	capabilities := DiscoverExecutionCapabilities(filepath.Join(t.TempDir(), "missing"), nil)
	pinned, receipts, err := PinSelectedCommandExecutables([]CommandSpec{{ID: "verify", Command: "python verify.py"}}, t.TempDir(), capabilities)
	if err != nil {
		t.Fatal(err)
	}
	if pinned[0].ExecutableOverride != configuredPython || len(receipts) != 1 || receipts[0].Source != "explicit-aip-python" {
		t.Fatalf("configured runtime was not pinned: commands=%#v receipts=%#v", pinned, receipts)
	}
}

func TestPinSelectedCommandExecutablesDoesNotIgnoreBrokenExplicitConfiguration(t *testing.T) {
	dir := t.TempDir()
	pathPython := filepath.Join(dir, executableForPlatform("python"))
	if err := os.WriteFile(pathPython, []byte("path python"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("PATHEXT", ".EXE;.COM;.CMD;.BAT")
	t.Setenv("AIP_PYTHON", filepath.Join(t.TempDir(), "missing-python"))
	capabilities := ExecutionCapabilities{Version: ExecutionCapabilitiesVersion, AvailableExecutables: []string{"python"}}
	_, _, err := PinSelectedCommandExecutables([]CommandSpec{{ID: "verify", Command: "python verify.py"}}, t.TempDir(), capabilities)
	if err == nil {
		t.Fatal("broken explicit runtime configuration silently fell back to PATH")
	}
}

func TestPinSelectedCommandExecutablesRejectsUnobservedCandidateWithoutReplacement(t *testing.T) {
	commands := []CommandSpec{{ID: "verify", Command: "missing-runtime verify"}}
	capabilities := ExecutionCapabilities{Version: ExecutionCapabilitiesVersion, AvailableExecutables: []string{"available-runtime"}}
	_, _, err := PinSelectedCommandExecutables(commands, t.TempDir(), capabilities)
	if err == nil {
		t.Fatal("unobserved runtime was silently accepted or replaced")
	}
}

func TestExecutionCapabilitiesMatchesExecutableNamesWithoutHostPaths(t *testing.T) {
	capabilities := ExecutionCapabilities{Version: ExecutionCapabilitiesVersion, AvailableExecutables: []string{"project-check"}}
	if !capabilities.SupportsExecutable(`C:\\Tools\\project-check.exe`) {
		t.Fatal("absolute executable did not match its path-free capability")
	}
	if capabilities.SupportsExecutable("different-tool") {
		t.Fatal("unobserved executable was accepted")
	}
}

func TestRunnableProjectCommandsExcludeUnavailableSiblingsWithoutChoosingAReplacement(t *testing.T) {
	commands := []CommandSpec{
		{ID: "available-check", Command: "available-tool verify"},
		{ID: "unavailable-check", Command: "unavailable-tool verify"},
	}
	capabilities := ExecutionCapabilities{
		Version: ExecutionCapabilitiesVersion, AvailableExecutables: []string{"available-tool"},
	}
	runnable := RunnableProjectCommands(commands, capabilities)
	if len(runnable) != 1 || runnable[0].ID != "available-check" {
		t.Fatalf("runnable project commands = %#v", runnable)
	}
	if runnable[0].Command != commands[0].Command {
		t.Fatalf("Host rewrote the selected project command: %#v", runnable[0])
	}
}
