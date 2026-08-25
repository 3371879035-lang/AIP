package native

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"

	"reasonix/internal/control"
	"reasonix/internal/tool"
)

type captureBashTool struct{ args json.RawMessage }

func (captureBashTool) Name() string            { return "bash" }
func (captureBashTool) Description() string     { return "test bash" }
func (captureBashTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (captureBashTool) ReadOnly() bool          { return false }
func (t *captureBashTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	t.args = append(json.RawMessage(nil), args...)
	return "ok", nil
}

var _ tool.Tool = (*captureBashTool)(nil)

func TestWSLPythonBashToolWrapsOnlyVersionedPython(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL wrapping is a Windows-only contract")
	}
	t.Setenv("AIP_WSL_DISTRO", "Ubuntu-20.04")
	t.Setenv("AIP_WSL_PYTHONPATH", "/mnt/d/hok_env")
	base := &captureBashTool{}
	wrapped := wslPythonBashTool{base: base, workspaceRoot: `D:\AIP\workspace`}
	if _, err := wrapped.Execute(context.Background(), json.RawMessage(`{"command":"python3.8 -m pytest tests"}`)); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(base.args, &got); err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"wsl.exe --distribution Ubuntu-20.04", "--cd //mnt/d/AIP/workspace", "PYTHONPATH=/mnt/d/hok_env", "python3.8 -m pytest tests"} {
		if !strings.Contains(got["command"], required) {
			t.Fatalf("wrapped command %q is missing %q", got["command"], required)
		}
	}

	if _, err := wrapped.Execute(context.Background(), json.RawMessage(`{"command":"python -m pytest tests"}`)); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(base.args, &got); err != nil {
		t.Fatal(err)
	}
	if got["command"] != "python -m pytest tests" {
		t.Fatalf("unversioned Python command was unexpectedly changed: %q", got["command"])
	}
}

func TestWSLPythonBashToolRunsConfiguredPlatformImport(t *testing.T) {
	if runtime.GOOS != "windows" || os.Getenv("AIP_WSL_INTEGRATION_TEST") != "1" {
		t.Skip("set AIP_WSL_INTEGRATION_TEST=1 on a configured Windows/WSL platform host")
	}
	t.Setenv("AIP_WSL_DISTRO", "Ubuntu-20.04")
	t.Setenv("AIP_WSL_PYTHONPATH", "/mnt/d/WZtrae/hok_env_src/hok_env")
	integrationRoot := strings.TrimSpace(os.Getenv("AIP_WSL_INTEGRATION_ROOT"))
	if integrationRoot == "" {
		t.Skip("set AIP_WSL_INTEGRATION_ROOT to a Windows directory mounted by the configured WSL distro")
	}
	root, err := os.MkdirTemp(integrationRoot, "aip-wsl-python-")
	if err != nil {
		t.Fatalf("create integration workspace: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	factory := &Factory{
		ToolNames:               []string{"bash"},
		WindowsIsolatedFallback: true,
	}
	registry, err := factory.NewAIPExecutionRegistry(context.Background(), root, control.AIPPolicySpec{
		ReadPaths: []string{"probe.py"}, WritePaths: []string{"probe.py"}, AllowDynamicCommands: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	bash, ok := registry.Get("bash")
	if !ok {
		t.Fatal("parent execution registry lost bash")
	}
	out, err := bash.Execute(context.Background(), json.RawMessage(`{"command":"python3.8 -c \"import hok\""}`))
	if err != nil {
		t.Fatalf("configured WSL Python command failed: %v\n%s", err, out)
	}
}
