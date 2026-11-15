package terminal

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/x/vt"

	"reasonix/internal/sandbox"
)

// Shell owns one execution's foreground process, not Authority or task state.
// Framing follows DeepSeek Harness's persistent Bash/PowerShell tools: random
// boundaries, captured exit status, and reset on an uncertain outcome.
type Shell struct {
	mu     sync.Mutex
	live   *shellProcess
	spec   Spec
	closed bool
}

type shellProcess struct {
	Process
	output    chan string
	stop      chan struct{}
	readDone  chan struct{}
	waitDone  chan struct{}
	inputDone chan struct{}
	exitCode  int
	waitErr   error
	screen    *vt.Emulator
	writeMu   sync.Mutex
}

func (p *shellProcess) Write(data []byte) (int, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.Process.Write(data)
}

func (s *Shell) reset() {
	if s.live == nil {
		return
	}
	p := s.live
	s.live = nil
	close(p.stop)
	_ = p.screen.InputPipe().(io.Closer).Close()
	_ = p.Close()
	<-p.readDone
	<-p.waitDone
	<-p.inputDone
	_ = p.screen.Close()
}

func (s *Shell) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.reset()
}

// Run accepts the caller's already-confined launch spec and filtered environment.
// Changed launch configuration starts fresh rather than retaining old access.
func (s *Shell) Run(ctx context.Context, spec Spec, kind sandbox.ShellKind, command string, progress func(string)) (output string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.closed {
		return "", fmt.Errorf("execution shell is closed")
	}
	if s.live != nil && !reflect.DeepEqual(s.spec, spec) {
		s.reset()
	}
	if s.live == nil {
		process, startErr := Start(spec)
		if startErr != nil {
			return "", startErr
		}
		s.spec = spec
		p := &shellProcess{Process: process, output: make(chan string, 16), stop: make(chan struct{}),
			readDone: make(chan struct{}), waitDone: make(chan struct{}), inputDone: make(chan struct{}),
			screen: vt.NewEmulator(spec.Cols, spec.Rows)}
		p.screen.SetScrollbackSize(1000)
		s.live = p
		go func() { defer close(p.inputDone); _, _ = io.Copy(p, p.screen) }()
		go func() {
			defer close(p.readDone)
			defer close(p.output)
			buf := make([]byte, 8192)
			for {
				n, readErr := p.Read(buf)
				if n > 0 {
					select {
					case p.output <- string(buf[:n]):
					case <-p.stop:
						return
					}
				}
				if readErr != nil {
					return
				}
			}
		}()
		go func() { defer close(p.waitDone); p.exitCode, p.waitErr = p.Wait() }()
		setup := "stty -echo 2>/dev/null; PS1=''; PS2=''; PROMPT_COMMAND=''; "
		if kind == sandbox.ShellPowerShell {
			setup = "Remove-Module PSReadLine -ErrorAction SilentlyContinue; function prompt { '' }; "
		}
		command = setup + command
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	start, end := "__AIP_START_"+hex.EncodeToString(nonce)+"__", "__AIP_END_"+hex.EncodeToString(nonce)+":"
	defer func() {
		if err != nil {
			if _, reported := err.(commandExit); reported {
				return
			}
			s.reset()
			err = fmt.Errorf("%w; shell state reset; prior side effects may remain, inspect before retrying", err)
		}
	}()
	if _, err = s.live.Write([]byte(shellCommand(kind, command, start, end))); err != nil {
		return "", err
	}
	previous := ""
	started := false
	for {
		select {
		case chunk, open := <-s.live.output:
			if !open {
				p := s.live
				select {
				case <-p.waitDone:
				case <-ctx.Done():
					return output, ctx.Err()
				}
				if !started || p.exitCode < 0 {
					return output, fmt.Errorf("shell output closed before command completion: %v", p.waitErr)
				}
				code := p.exitCode
				s.reset()
				if code != 0 {
					return output, commandExit(code)
				}
				return output, nil
			}
			_, _ = s.live.screen.WriteString(chunk)
			var rendered strings.Builder
			if sb := s.live.screen.Scrollback(); sb != nil {
				for _, line := range sb.Lines() {
					rendered.WriteString(strings.TrimRight(line.String(), " "))
					rendered.WriteByte('\n')
				}
			}
			rendered.WriteString(strings.TrimRight(s.live.screen.String(), " \n"))
			if s.live.screen.CursorPosition().X == 0 {
				rendered.WriteByte('\n')
			}
			text := rendered.String()
			started = started || strings.Contains(text, start+"\n")
			lost := !strings.Contains(text, start) && s.live.screen.ScrollbackLen() >= 1000
			var complete bool
			var code int
			output, code, complete = shellOutput(text, start, end, lost)
			if lost {
				output = "[earlier terminal output truncated]\n" + output
			}
			if progress != nil {
				// Only publish complete output lines, never a partial protocol marker.
				stable := output
				if !complete {
					if line := strings.LastIndex(stable, "\n"); line >= 0 {
						stable = stable[:line+1]
					} else {
						stable = ""
					}
				}
				if strings.HasPrefix(stable, previous) && len(stable) > len(previous) {
					progress(stable[len(previous):])
					previous = stable
				}
			}
			if complete {
				if code != 0 {
					// A reported command failure does not make the shell state uncertain.
					return output, commandExit(code)
				}
				return output, nil
			}
		case <-ctx.Done():
			return output, ctx.Err()
		}
	}
}

type commandExit int

func (e commandExit) Error() string { return fmt.Sprintf("command exited with code %d", e) }
func (e commandExit) ExitCode() int { return int(e) }

func shellCommand(kind sandbox.ShellKind, command, start, end string) string {
	if kind == sandbox.ShellPowerShell {
		body := base64.StdEncoding.EncodeToString([]byte(sandbox.PowerShellUTF8Script(command)))
		return "Write-Output (\"`n" + start + "\"); $LASTEXITCODE=$null; $__aip_status=1; try { Invoke-Expression ([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + body + "'))); $__aip_ok=$? } catch { Write-Output $_; $__aip_ok=$false }; if ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { $__aip_status=[int]$LASTEXITCODE } else { $__aip_status=if ($__aip_ok) { 0 } else { 1 } }; Write-Output (\"`n" + end + "\" + $__aip_status + \"" + end + "\")\r\n"
	}
	quote := func(value string) string {
		return "$'" + strings.NewReplacer("\\", "\\\\", "'", "\\'", "\r", "\\r", "\n", "\\n").Replace(value) + "'"
	}
	return "printf '\\n%s\\n' " + quote(start) + "; eval -- " + quote(command) + "; __aip_status=$?; printf '\\n%s%s%s\\n' " + quote(end) + " \"$__aip_status\" " + quote(end) + "\n"
}

func shellOutput(text, start, end string, truncated bool) (string, int, bool) {
	begin := strings.LastIndex(text, start+"\n")
	if begin < 0 && !truncated {
		return "", 0, false
	}
	if begin >= 0 {
		text = text[begin+len(start)+1:]
	}
	// Error output can quote the wrapper; only a line-start status frame ends it.
	for offset := 0; offset < len(text); {
		next := strings.Index(text[offset:], end)
		if next < 0 {
			break
		}
		finish := offset + next
		offset = finish + len(end)
		if finish > 0 && text[finish-1] != '\n' {
			continue
		}
		status, _, terminated := strings.Cut(text[finish+len(end):], end)
		code, err := strconv.Atoi(strings.TrimSpace(status))
		if terminated && err == nil {
			return strings.TrimSuffix(text[:finish], "\n"), code, true
		}
		if !terminated {
			text = text[:finish]
			break
		}
	}
	for n := min(len(text), len(end)-1); n > 0; n-- {
		if strings.HasSuffix(text, end[:n]) {
			text = text[:len(text)-n]
			break
		}
	}
	return text, 0, false
}
