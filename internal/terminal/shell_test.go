package terminal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/sandbox"
)

func testExecutionShell(t *testing.T, kind string) (*Shell, Spec, sandbox.ShellKind) {
	t.Helper()
	if available, reason := Available(); !available {
		t.Skip(reason)
	}
	sh := sandbox.ResolveShell(kind, "", nil)
	if sh.Kind.String() != kind {
		t.Skip("requested shell unavailable")
	}
	args := []string{"--noprofile", "--norc", "-i"}
	if sh.Kind == sandbox.ShellPowerShell {
		args = []string{"-NoLogo", "-NoProfile"}
	}
	s := &Shell{}
	dir := t.TempDir()
	t.Cleanup(s.Close)
	return s, Spec{Path: sh.Path, Args: args, Dir: dir, Env: os.Environ(), Cols: 160, Rows: 40, TrackChildren: true}, sh.Kind
}

func runTestCommand(t *testing.T, s *Shell, spec Spec, kind sandbox.ShellKind, command string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := s.Run(ctx, spec, kind, command, nil)
	if err != nil {
		t.Fatalf("command failed: %v; output=%q", err, out)
	}
	return out
}

func TestPersistentShellStateAndIsolation(t *testing.T) {
	for _, name := range []string{"bash", "powershell"} {
		t.Run(name, func(t *testing.T) {
			s, spec, kind := testExecutionShell(t, name)
			other, otherSpec, _ := testExecutionShell(t, name)
			if err := os.Mkdir(filepath.Join(spec.Dir, "child"), 0700); err != nil {
				t.Fatal(err)
			}
			setup, observe, clean := "export AIP_VALUE=kept; function aip_fn { printf function-value; }; cd child", `printf '%s\n' "$AIP_VALUE"; aip_fn; pwd`, `printf 'value-%s\n' "$AIP_VALUE"`
			if kind == sandbox.ShellPowerShell {
				setup, observe, clean = "$env:AIP_VALUE='kept'; function aip_fn { 'function-value' }; Set-Location child", "$env:AIP_VALUE; aip_fn; (Get-Location).Path", "Write-Output ('value-' + $env:AIP_VALUE)"
			}
			runTestCommand(t, s, spec, kind, setup)
			out := runTestCommand(t, s, spec, kind, observe)
			for _, want := range []string{"kept", "function-value", "child"} {
				if !strings.Contains(out, want) {
					t.Fatalf("missing %q: %q", want, out)
				}
			}
			out = runTestCommand(t, other, otherSpec, kind, clean)
			if strings.Contains(out, "kept") {
				t.Fatalf("shell state leaked: %q", out)
			}
			s.Close()
			runTestCommand(t, other, otherSpec, kind, clean)
		})
	}
}

func TestPersistentShellExplicitExitReturnsStatusAndRestarts(t *testing.T) {
	for _, name := range []string{"bash", "powershell"} {
		for _, code := range []string{"0", "17"} {
			t.Run(name+"/"+code, func(t *testing.T) {
				s, spec, kind := testExecutionShell(t, name)
				setup, command, observe := "export AIP_EXIT_VALUE=old", "printf 'final-output\\n'; exit "+code, `printf 'value-%s\n' "$AIP_EXIT_VALUE"`
				if kind == sandbox.ShellPowerShell {
					setup, command, observe = "$env:AIP_EXIT_VALUE='old'", "Write-Output 'final-output'; exit "+code, "Write-Output ('value-' + $env:AIP_EXIT_VALUE)"
				}
				runTestCommand(t, s, spec, kind, setup)
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				out, err := s.Run(ctx, spec, kind, command, nil)
				cancel()
				var exit commandExit
				if !strings.Contains(out, "final-output") || code == "0" && err != nil || code == "17" && (!errors.As(err, &exit) || exit != 17) {
					t.Fatalf("actual process exit was lost: output=%q, error=%v", out, err)
				}
				if out := runTestCommand(t, s, spec, kind, observe); strings.Contains(out, "old") {
					t.Fatalf("an exited shell was reused: %q", out)
				}
			})
		}
	}
}

func TestPersistentShellFailureCancellationAndChangedEnvironment(t *testing.T) {
	for _, name := range []string{"bash", "powershell"} {
		t.Run(name, func(t *testing.T) {
			s, spec, kind := testExecutionShell(t, name)
			setup, failed, observe, wait := "export AIP_VALUE=kept", "false", `printf 'value-%s\n' "$AIP_VALUE"`, "sleep 30"
			if kind == sandbox.ShellPowerShell {
				setup, failed, observe, wait = "$env:AIP_VALUE='kept'", "throw 'expected failure'", "Write-Output ('value-' + $env:AIP_VALUE)", "Start-Sleep -Seconds 30"
			}
			runTestCommand(t, s, spec, kind, setup)
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			_, err := s.Run(ctx, spec, kind, failed, nil)
			var exit commandExit
			if !errors.As(err, &exit) {
				t.Fatalf("failure was not reported: %v", err)
			}
			nativeFailure := "(exit 10)"
			if kind == sandbox.ShellPowerShell {
				nativeFailure = "& '" + strings.ReplaceAll(spec.Path, "'", "''") + "' -NoLogo -NoProfile -Command 'exit 10'"
			}
			_, err = s.Run(ctx, spec, kind, nativeFailure, nil)
			if !errors.As(err, &exit) || exit != 10 {
				t.Fatalf("multi-digit exit status was not retained: %v", err)
			}
			if out := runTestCommand(t, s, spec, kind, observe); !strings.Contains(out, "kept") {
				t.Fatalf("known failure lost state: %q", out)
			}
			cancelled, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer stop()
			_, err = s.Run(cancelled, spec, kind, wait, nil)
			if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "state reset") {
				t.Fatalf("uncertain command did not reset: %v", err)
			}
			if out := runTestCommand(t, s, spec, kind, observe); strings.Contains(out, "kept") {
				t.Fatalf("cancelled state was reused: %q", out)
			}
			runTestCommand(t, s, spec, kind, setup)
			spec.Env = append(spec.Env, "AIP_CHANGED_ENV=1")
			if out := runTestCommand(t, s, spec, kind, observe); strings.Contains(out, "kept") {
				t.Fatalf("old environment was reused: %q", out)
			}
		})
	}
}

func TestPersistentShellUnicodeMultilineAndProgress(t *testing.T) {
	for _, name := range []string{"bash", "powershell"} {
		t.Run(name, func(t *testing.T) {
			s, spec, kind := testExecutionShell(t, name)
			command := "printf '第一行\\n'\nsleep 0.2\nprintf '第二行\\n'"
			if kind == sandbox.ShellPowerShell {
				command = "Write-Output '第一行'\nStart-Sleep -Milliseconds 200\nWrite-Output '第二行'"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			var progress strings.Builder
			live := false
			out, err := s.Run(ctx, spec, kind, command, func(chunk string) {
				progress.WriteString(chunk)
				if strings.Contains(chunk, "第一行") && !strings.Contains(chunk, "第二行") {
					live = true
				}
			})
			if err != nil || !strings.Contains(out, "第一行") || !strings.Contains(out, "第二行") {
				t.Fatalf("multiline output: %q, %v", out, err)
			}
			if !live || !strings.Contains(progress.String(), "第一行") || strings.Contains(progress.String(), "__AIP_") {
				t.Fatalf("invalid progress: %q", progress.String())
			}
		})
	}
}

func TestPersistentPowerShellExceptionAfterNativeSuccess(t *testing.T) {
	s, spec, kind := testExecutionShell(t, "powershell")
	native := "& '" + strings.ReplaceAll(spec.Path, "'", "''") + "' -NoLogo -NoProfile -Command 'exit 0'; "
	for _, failure := range []string{"throw 'compound-failure'", "Write-Error 'compound-failure' -ErrorAction Stop"} {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		out, err := s.Run(ctx, spec, kind, "$env:AIP_VALUE='retained'; "+native+failure, nil)
		cancel()
		var exit commandExit
		if !errors.As(err, &exit) || exit != 1 || !strings.Contains(out, "compound-failure") {
			t.Errorf("script exception after native success was not reported: output=%q, error=%v", out, err)
		}
		if out := runTestCommand(t, s, spec, kind, "$env:AIP_VALUE"); !strings.Contains(out, "retained") {
			t.Errorf("known script failure lost shell state: %q", out)
		}
	}
}

func TestPersistentPowerShellLongCommand(t *testing.T) {
	for _, scenario := range []string{"initial", "after-native-child"} {
		t.Run(scenario, func(t *testing.T) {
			s, spec, kind := testExecutionShell(t, "powershell")
			warmup := "Write-Output 'ready'"
			if scenario == "after-native-child" {
				warmup = "& '" + strings.ReplaceAll(spec.Path, "'", "''") + "' -NoLogo -NoProfile -Command 'exit 0'"
			}
			runTestCommand(t, s, spec, kind, warmup)
			value := strings.Repeat("long-input-", 500)
			out := runTestCommand(t, s, spec, kind, "$value='"+value+"'; Write-Output $value.Length; Write-Output 'complete'")
			if !strings.Contains(out, "5500") || !strings.Contains(out, "complete") {
				t.Fatalf("long command was not fully executed: %q", out)
			}
			if out := runTestCommand(t, s, spec, kind, "Write-Output $value.Length"); !strings.Contains(out, "5500") {
				t.Fatalf("long command lost persistent state: %q", out)
			}
		})
	}
}

func TestShellOutputRequiresCompleteStatusFrame(t *testing.T) {
	for _, suffix := range []string{"", "E", "END:", "END:1", "END:10EN"} {
		out, _, done := shellOutput("START\nresult\n"+suffix, "START", "END:", false)
		if done || strings.Contains(out, "END:") {
			t.Fatalf("partial frame accepted: %q, %q", suffix, out)
		}
	}
	out, code, done := shellOutput("START\nresult\nEND:10END:", "START", "END:", false)
	if !done || code != 10 || out != "result" {
		t.Fatalf("complete frame rejected: %q, %d, %v", out, code, done)
	}
}

func TestShellOutputQuotedFramesInError(t *testing.T) {
	for _, body := range []string{
		"Write-Output (\"END:\" + $__status + \"END:\") : failure\nerror details\n",
		"END:\" + $__status + \"END:\nerror details\n",
	} {
		frame := "END:10END:"
		for n := 0; n <= len(frame); n++ {
			out, code, done := shellOutput("START\n"+body+frame[:n], "START", "END:", false)
			if n == len(frame) {
				if !done || code != 10 || out != strings.TrimSuffix(body, "\n") {
					t.Fatalf("real status frame behind quoted markers rejected: %q, %d, %v", out, code, done)
				}
			} else if done {
				t.Fatalf("quoted or incomplete frame accepted: %q, %q", frame[:n], out)
			}
		}
	}
}

func TestPersistentShellClosesChildWriters(t *testing.T) {
	for _, name := range []string{"bash", "powershell"} {
		t.Run(name, func(t *testing.T) {
			s, spec, kind := testExecutionShell(t, name)
			command := "(sleep 1; printf late > late.txt) &"
			if kind == sandbox.ShellPowerShell {
				command = "Start-Process powershell.exe -ArgumentList '-NoLogo','-NoProfile','-NonInteractive','-Command','Start-Sleep -Seconds 1; Set-Content late.txt late' -WorkingDirectory (Get-Location).Path -WindowStyle Hidden"
			}
			runTestCommand(t, s, spec, kind, command)
			s.Close()
			time.Sleep(1500 * time.Millisecond)
			if _, err := os.Stat(filepath.Join(spec.Dir, "late.txt")); !os.IsNotExist(err) {
				t.Fatalf("writer survived execution close: %v", err)
			}
		})
	}
}
