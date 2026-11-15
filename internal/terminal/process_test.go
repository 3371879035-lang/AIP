package terminal

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type testShell struct {
	process Process
	output  chan string
	readEnd chan struct{}
	waitEnd chan struct{}
}

func startTestShell(t *testing.T, dir, value string) *testShell {
	t.Helper()
	if available, reason := Available(); !available {
		t.Skip(reason)
	}
	name, args := "sh", []string{}
	if runtime.GOOS == "windows" {
		name, args = "cmd.exe", []string{"/Q"}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("shell unavailable: %v", err)
	}
	p, err := Start(Spec{Path: path, Args: args, Dir: dir,
		Env: append(os.Environ(), "AIP_PTY_VALUE="+value), Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	s := &testShell{process: p, output: make(chan string, 32),
		readEnd: make(chan struct{}), waitEnd: make(chan struct{})}
	go func() {
		defer close(s.readEnd)
		defer close(s.output)
		buf := make([]byte, 4096)
		for {
			n, err := p.Read(buf)
			if n > 0 {
				s.output <- string(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer close(s.waitEnd)
		_, _ = p.Wait()
	}()
	t.Cleanup(func() {
		_ = p.Close()
		s.requireExit(t)
	})
	return s
}

func (s *testShell) write(t *testing.T, command string) {
	t.Helper()
	ending := "\n"
	if runtime.GOOS == "windows" {
		ending = "\r\n"
	}
	if _, err := s.process.Write([]byte(command + ending)); err != nil {
		t.Fatal(err)
	}
}

func (s *testShell) expect(t *testing.T, marker string) {
	t.Helper()
	var output strings.Builder
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case chunk, ok := <-s.output:
			if !ok {
				t.Fatalf("terminal exited before %q; output: %q", marker, output.String())
			}
			output.WriteString(chunk)
			if strings.Contains(output.String(), marker) {
				return
			}
		case <-timer.C:
			t.Fatalf("terminal did not produce %q; output: %q", marker, output.String())
		}
	}
}

func (s *testShell) requireExit(t *testing.T) {
	t.Helper()
	for _, end := range []<-chan struct{}{s.waitEnd, s.readEnd} {
		select {
		case <-end:
		case <-time.After(10 * time.Second):
			t.Error("terminal process or reader survived close")
		}
	}
}

func TestShellStatePersistsAndProcessesRemainIndependent(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	first := startTestShell(t, dir, "first")
	second := startTestShell(t, dir, "second")
	if runtime.GOOS == "windows" {
		first.write(t, "set AIP_PTY_VALUE=changed")
		first.write(t, `cd /d "`+child+`"`)
		first.write(t, "echo AIP-state-%AIP_PTY_VALUE%")
	} else {
		first.write(t, "export AIP_PTY_VALUE=changed")
		first.write(t, "cd '"+child+"'")
		first.write(t, `printf 'AIP-state-%s\n' "$AIP_PTY_VALUE"`)
	}
	first.expect(t, "AIP-state-changed")
	if runtime.GOOS == "windows" {
		first.write(t, "echo AIP-dir-%CD%")
		second.write(t, "echo AIP-state-%AIP_PTY_VALUE%")
	} else {
		first.write(t, `printf 'AIP-dir-%s\n' "$PWD"`)
		second.write(t, `printf 'AIP-state-%s\n' "$AIP_PTY_VALUE"`)
	}
	first.expect(t, "AIP-dir-"+child)
	second.expect(t, "AIP-state-second")
	if runtime.GOOS == "windows" {
		second.write(t, "echo AIP-dir-%CD%")
	} else {
		second.write(t, `printf 'AIP-dir-%s\n' "$PWD"`)
	}
	second.expect(t, "AIP-dir-"+dir)
	_ = first.process.Close()
	first.requireExit(t)
	if runtime.GOOS == "windows" {
		second.write(t, "echo AIP-alive-%AIP_PTY_VALUE%")
	} else {
		second.write(t, `printf 'AIP-alive-%s\n' "$AIP_PTY_VALUE"`)
	}
	second.expect(t, "AIP-alive-second")
}
