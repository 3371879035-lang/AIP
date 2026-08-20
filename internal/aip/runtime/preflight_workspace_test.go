package runtime

import (
	"context"
	"runtime"
	"testing"
	"time"
)

func TestPreflightIsolatedWorkspaceCommandsRunsUnconfinedCommand(t *testing.T) {
	command := "echo aip-isolated-preflight"
	if runtime.GOOS == "windows" {
		command = "[Console]::Out.WriteLine('aip-isolated-preflight')"
	}
	if err := PreflightIsolatedWorkspaceCommands(context.Background(), t.TempDir(), []CommandSpec{{
		ID: "isolated-preflight", Command: command, Timeout: 5 * time.Second,
	}}); err != nil {
		t.Fatalf("isolated workspace preflight failed: %v", err)
	}
}
