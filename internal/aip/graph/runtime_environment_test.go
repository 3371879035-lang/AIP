package graph

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRuntimeEnvironmentGeneratesOnlyHostOwnedExplicitMounts(t *testing.T) {
	contract := RuntimeEnvironmentContract{
		Version: RuntimeEnvironmentContractVersion, ID: "hok-training",
		HostRoot: "D:/AIP/worktree", ContainerRoot: "/workspace",
		Image: "registry.example/hok", ImageDigest: "sha256:" + strings.Repeat("a", 64),
		Mounts: []RuntimeMount{
			{HostPath: "D:/WZtrae/gamecore", ContainerPath: "/platform/gamecore", ReadOnly: true},
			{HostPath: "D:/AIP/worktree", ContainerPath: "/workspace"},
		},
		WorkingDirectory: "/workspace", Interpreter: "python3",
		Environment:            map[string]string{"GAMECORE_SERVER_ADDR": "host.docker.internal:23432"},
		ExpectedContainerPaths: []string{"/workspace/experiments/train.py", "/platform/gamecore"},
	}
	args, err := contract.DockerRunArgs([]string{"experiments/train.py", "--smoke"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"docker", "run", "--rm", "--mount", "type=bind,src=D:/AIP/worktree,dst=/workspace",
		"type=bind,src=D:/WZtrae/gamecore,dst=/platform/gamecore,readonly", "--workdir", "/workspace",
		"--env", "GAMECORE_SERVER_ADDR=host.docker.internal:23432", "registry.example/hok@sha256:" + strings.Repeat("a", 64), "python3", "experiments/train.py", "--smoke",
	} {
		if !slices.Contains(args, want) {
			t.Fatalf("host-generated Docker argv omitted %q: %#v", want, args)
		}
	}
	if got, err := contract.ContainerPathForHost("D:/AIP/worktree/experiments/train.py"); err != nil || got != "/workspace/experiments/train.py" {
		t.Fatalf("host/container mapping = %q, %v", got, err)
	}
	if got, err := contract.HostPathForContainer("/workspace/experiments/train.py"); err != nil || !strings.EqualFold(filepath.Clean(got), filepath.Clean("D:/AIP/worktree/experiments/train.py")) {
		t.Fatalf("container/host mapping = %q, %v", got, err)
	}
	receipt, err := contract.Receipt()
	if err != nil || !receipt.HostGenerated || receipt.ContractHash == "" {
		t.Fatalf("runtime contract receipt=%#v err=%v", receipt, err)
	}
}

func TestRuntimeEnvironmentRejectsPathDriftAndDuplicateMappings(t *testing.T) {
	base := RuntimeEnvironmentContract{
		Version: RuntimeEnvironmentContractVersion, ID: "env", HostRoot: "D:/AIP/worktree", ContainerRoot: "/workspace",
		Image: "example/image", Mounts: []RuntimeMount{{HostPath: "D:/AIP/worktree", ContainerPath: "/workspace"}},
		WorkingDirectory: "/workspace", Interpreter: "python3",
	}
	broken := base
	broken.ExpectedContainerPaths = []string{"/not-mounted/script.py"}
	if err := broken.Validate(); err == nil {
		t.Fatal("unmapped expected container path was accepted")
	}
	broken = base
	broken.Mounts = append(broken.Mounts, RuntimeMount{HostPath: "D:/AIP/other", ContainerPath: "/workspace"})
	if err := broken.Validate(); err == nil {
		t.Fatal("duplicate container mapping was accepted")
	}
	broken = base
	broken.Mounts[0].ContainerPath = "/different"
	if err := broken.Validate(); err == nil {
		t.Fatal("host root mapping drift was accepted")
	}
}
