//go:build windows

package builtin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"reasonix/internal/jobs"
	"reasonix/internal/sandbox"
	"reasonix/internal/terminal"
)

func TestWorkspaceSelectedIdentityNeverFallsBackToHost(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "reference.txt")
	const marker = "PUBLIC-IDENTITY-CONTROL"
	if err := os.WriteFile(path, []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"read_file", "foreground", "background"} {
		t.Run(route, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			manager := jobs.NewManager(nil)
			defer manager.CloseWithGrace(-1)
			ctx = jobs.WithManager(ctx, manager)
			shell := &terminal.Shell{}
			defer shell.Close()
			w := Workspace{Dir: root, ExecutionShell: shell, Bash: sandbox.Spec{AccessToken: uintptr(windows.InvalidHandle)}}
			name, params := "read_file", map[string]any{"path": path}
			if route != "read_file" {
				name = "bash"
				command := "cat -- '" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
				if sandbox.ResolveShell("", "", nil).Kind == sandbox.ShellPowerShell {
					command = "Get-Content -Raw -LiteralPath '" + strings.ReplaceAll(path, "'", "''") + "'"
				}
				params = map[string]any{"command": command, "run_in_background": route == "background"}
			}
			args, _ := json.Marshal(params)
			candidate := w.Tools(name)[0]
			out, err := candidate.Execute(ctx, args)
			if route == "background" && err == nil {
				wait := w.Tools("wait")[0]
				out, err = wait.Execute(ctx, json.RawMessage(`{"job_ids":["bash-1"]}`))
			}
			if strings.Contains(out, marker) || err == nil && route != "background" {
				t.Fatalf("selected invalid identity was ignored: route=%s output=%q err=%v", route, out, err)
			}
			if route == "background" && !strings.Contains(out, "error") && err == nil {
				t.Fatalf("background identity failure was not reported: %q", out)
			}
		})
	}
}
