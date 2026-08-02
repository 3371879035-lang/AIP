package observation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

type ToolSpec struct {
	Executable string   `json:"executable"`
	PrefixArgs []string `json:"prefix_args,omitempty"`
	Version    string   `json:"version"`
}

type CommandInvocation struct {
	Executable string
	Args       []string
	Dir        string
	Env        map[string]string
}

type CommandOutput struct {
	ExitCode int
	Stdout   []byte
	Stderr   []byte
}

type CommandRunner interface {
	Run(context.Context, CommandInvocation) (CommandOutput, error)
}

type ProcessStart struct {
	Executable string
	Args       []string
	Dir        string
	Env        map[string]string
	StdoutPath string
	StderrPath string
}

type ManagedProcess interface {
	PID() int
	Stop() error
}

type ProcessLauncher interface {
	Start(context.Context, ProcessStart) (ManagedProcess, error)
}

type ReadyProbe interface {
	Wait(context.Context, string, int) error
}

type execCommandRunner struct{}

func (execCommandRunner) Run(ctx context.Context, call CommandInvocation) (CommandOutput, error) {
	cmd := exec.CommandContext(ctx, call.Executable, call.Args...)
	cmd.Dir = call.Dir
	cmd.Env = mergedEnv(call.Env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := CommandOutput{ExitCode: 0, Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if err == nil {
		return result, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.ExitCode = exitErr.ExitCode()
		return result, nil
	}
	return result, err
}

type execProcessLauncher struct{}

func (execProcessLauncher) Start(ctx context.Context, start ProcessStart) (ManagedProcess, error) {
	if err := os.MkdirAll(filepath.Dir(start.StdoutPath), 0o755); err != nil {
		return nil, err
	}
	stdout, err := os.OpenFile(start.StdoutPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	stderr, err := os.OpenFile(start.StderrPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	executable, err := resolveProcessExecutable(start.Dir, start.Executable)
	if err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, err
	}
	cmd := exec.CommandContext(ctx, executable, start.Args...)
	cmd.Dir = start.Dir
	cmd.Env = mergedEnv(start.Env)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, err
	}
	process := &execManagedProcess{cmd: cmd, stdout: stdout, stderr: stderr, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		_ = stdout.Close()
		_ = stderr.Close()
		close(process.done)
	}()
	return process, nil
}

func resolveProcessExecutable(workingDir, executable string) (string, error) {
	if filepath.IsAbs(executable) || (!strings.ContainsRune(executable, filepath.Separator) && !strings.ContainsRune(executable, '/')) {
		return executable, nil
	}
	root, err := filepath.Abs(workingDir)
	if err != nil {
		return "", err
	}
	candidate, err := filepath.Abs(filepath.Join(root, executable))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, candidate)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("relative process executable escapes the approved working directory")
	}
	return candidate, nil
}

type execManagedProcess struct {
	cmd            *exec.Cmd
	stdout, stderr *os.File
	done           chan struct{}
	once           sync.Once
}

func (p *execManagedProcess) PID() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *execManagedProcess) Stop() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	var stopErr error
	p.once.Do(func() {
		select {
		case <-p.done:
			return
		default:
			stopErr = p.cmd.Process.Kill()
		}
	})
	return stopErr
}

func mergedEnv(overrides map[string]string) []string {
	env := append([]string(nil), os.Environ()...)
	for key, value := range overrides {
		env = append(env, key+"="+value)
	}
	return env
}
