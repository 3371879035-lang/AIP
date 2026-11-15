//go:build windows

package terminal

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsTerminalProcessConPTYSmoke(t *testing.T) {
	available, reason := Available()
	if !available {
		t.Skip(reason)
	}
	commandPath, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Fatal(err)
	}
	proc, err := Start(Spec{
		Path: commandPath,
		Args: []string{"/Q"},
		Dir:  t.TempDir(),
		Env:  os.Environ(),
		Cols: 80,
		Rows: 24,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close()

	if err := proc.Resize(100, 30); err != nil {
		t.Fatalf("resize ConPTY: %v", err)
	}

	const marker = "reasonix-conpty-smoke"
	readResult := make(chan error, 1)
	go func() {
		var output bytes.Buffer
		buf := make([]byte, 4096)
		for {
			n, readErr := proc.Read(buf)
			if n > 0 {
				output.Write(buf[:n])
				if bytes.Contains(output.Bytes(), []byte(marker)) {
					readResult <- nil
					return
				}
			}
			if readErr != nil {
				readResult <- fmt.Errorf("read ConPTY output: %w", readErr)
				return
			}
		}
	}()

	if _, err := proc.Write([]byte("echo " + marker + "\r\n")); err != nil {
		t.Fatalf("write ConPTY command: %v", err)
	}
	select {
	case err := <-readResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for ConPTY output")
	}

	if _, err := proc.Write([]byte("exit\r\n")); err != nil {
		t.Fatalf("write ConPTY exit: %v", err)
	}
	waitResult := make(chan error, 1)
	go func() {
		_, waitErr := proc.Wait()
		waitResult <- waitErr
	}()
	select {
	case err := <-waitResult:
		if err != nil {
			t.Fatalf("wait for ConPTY exit: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for ConPTY process exit")
	}
}

func TestWindowsTerminalRejectsInvalidSelectedIdentity(t *testing.T) {
	path, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(Spec{Path: path, Args: []string{"/Q", "/C", "exit 0"}, Dir: t.TempDir(), Env: os.Environ(), Cols: 80, Rows: 24, AccessToken: uintptr(windows.InvalidHandle)})
	if p != nil {
		_ = p.Close()
	}
	if err == nil || p != nil {
		t.Fatal("invalid selected identity silently started a Host terminal")
	}
}

func TestWindowsTerminalUsesSelectedIdentity(t *testing.T) {
	var base, token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &base); err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	path, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Fatal(err)
	}
	if p, err := Start(Spec{Path: path, Args: []string{"/Q", "/C", "exit 0"}, Dir: t.TempDir(), Cols: 80, Rows: 24, AccessToken: uintptr(base)}); err == nil || p != nil {
		if p != nil {
			_ = p.Close()
		}
		t.Fatal("selected execution identity inherited the Host environment implicitly")
	}
	create := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")
	ok, _, err := create.Call(uintptr(base), 1|4, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&token)))
	if ok == 0 {
		t.Fatal(err)
	}
	defer token.Close()
	sid, err := windows.StringToSid("S-1-16-4096")
	if err != nil {
		t.Fatal(err)
	}
	level := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: sid, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(token, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&level)), level.Size()); err != nil {
		t.Fatal(err)
	}
	for _, selected := range []uintptr{0, uintptr(token)} {
		t.Run(fmt.Sprintf("token-%d", selected), func(t *testing.T) {
			root := t.TempDir()
			p, err := Start(Spec{Path: path, Args: []string{"/Q", "/C", "echo worker>identity-check.txt"}, Dir: root, Env: os.Environ(), Cols: 80, Rows: 24, AccessToken: selected, TrackChildren: true})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			readDone := make(chan struct{})
			go func() {
				defer close(readDone)
				data := make([]byte, 4096)
				for {
					if _, err := p.Read(data); err != nil {
						return
					}
				}
			}()
			wait := make(chan error, 1)
			go func() { _, err := p.Wait(); wait <- err }()
			select {
			case err := <-wait:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				_ = p.Close()
				t.Fatal("selected terminal did not exit")
			}
			_, statErr := os.Stat(filepath.Join(root, "identity-check.txt"))
			if selected == 0 && statErr != nil {
				t.Fatal("Host control did not write")
			}
			if selected != 0 && !os.IsNotExist(statErr) {
				t.Fatal("selected low-privilege identity was ignored or could modify a medium-integrity object")
			}
			_ = p.Close()
			select {
			case <-readDone:
			case <-time.After(10 * time.Second):
				t.Fatal("terminal output did not close")
			}
		})
	}
	if _, err := token.GetTokenUser(); err != nil {
		t.Fatal("terminal closed its caller's borrowed execution identity")
	}
}
