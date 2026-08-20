package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/graph"
)

func TestContainerCommandRequiresTypedHostContract(t *testing.T) {
	if err := validateCommandSpec(CommandSpec{ID: "bad", Command: "docker run example/image python test.py"}); err == nil {
		t.Fatal("raw Docker command was accepted")
	}
	contract := graph.RuntimeEnvironmentContract{
		Version: graph.RuntimeEnvironmentContractVersion, ID: "container-test",
		HostRoot: "D:/AIP/worktree", ContainerRoot: "/workspace", Image: "example/image",
		Mounts:           []graph.RuntimeMount{{HostPath: "D:/AIP/worktree", ContainerPath: "/workspace"}},
		WorkingDirectory: "/workspace", Interpreter: "python3",
	}
	spec := CommandSpec{ID: "container", RuntimeEnvironment: &contract, ContainerArgs: []string{"test.py"}}
	if err := validateCommandSpec(spec); err != nil {
		t.Fatalf("typed container command rejected: %v", err)
	}
	if got := commandDisplay(spec); !strings.Contains(got, "host-managed-container:container-test") || strings.Contains(got, "--mount") {
		t.Fatalf("worker-visible command leaked Host Docker arguments: %q", got)
	}
}

func TestRuntimeEnvironmentPreflightSeparatesMissingMountFromBuilderFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "entry.py"), []byte("print('ok')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	contract := graph.RuntimeEnvironmentContract{
		Version: graph.RuntimeEnvironmentContractVersion, ID: "container-test",
		HostRoot: root, ContainerRoot: "/workspace", Image: "example/image",
		Mounts:           []graph.RuntimeMount{{HostPath: root, ContainerPath: "/workspace", ReadOnly: true}},
		WorkingDirectory: "/workspace", Interpreter: "python3", ExpectedContainerPaths: []string{"/workspace/entry.py"},
	}
	if err := preflightRuntimeEnvironment(contract, root); err != nil {
		t.Fatalf("valid Host/container preflight failed: %v", err)
	}
	broken := contract
	broken.ExpectedContainerPaths = []string{"/workspace/missing.py"}
	if err := preflightRuntimeEnvironment(broken, root); err == nil || !strings.Contains(err.Error(), "expected container path") {
		t.Fatalf("missing mapped entrypoint did not become an environment fact: %v", err)
	}
}

func TestDockerInspectMountsMustMatchTypedContract(t *testing.T) {
	contract := graph.RuntimeEnvironmentContract{
		Version: graph.RuntimeEnvironmentContractVersion, ID: "container-test",
		HostRoot: "D:/AIP/worktree", ContainerRoot: "/workspace", Image: "example/image",
		Mounts:           []graph.RuntimeMount{{HostPath: "D:/AIP/worktree", ContainerPath: "/workspace", ReadOnly: true}},
		WorkingDirectory: "/workspace", Interpreter: "python3",
	}
	mounts, err := parseDockerMounts(`[{"Source":"D:\\AIP\\worktree","Destination":"/workspace","RW":false}]`)
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.ValidateObservedMounts(mounts); err != nil {
		t.Fatalf("matching docker inspect mounts were rejected: %v", err)
	}
	mounts[0].ReadOnly = false
	if err := contract.ValidateObservedMounts(mounts); err == nil {
		t.Fatal("writable mount drift was accepted")
	}
}
