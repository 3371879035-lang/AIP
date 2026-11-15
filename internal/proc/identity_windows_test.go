//go:build windows

package proc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func lowIdentity(t *testing.T) windows.Token {
	t.Helper()
	var base, restricted windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &base); err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	create := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")
	if ok, _, err := create.Call(uintptr(base), 1|4, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&restricted))); ok == 0 {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restricted.Close() })
	sid, err := windows.StringToSid("S-1-16-4096")
	if err != nil {
		t.Fatal(err)
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: sid, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(restricted, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size()); err != nil {
		t.Fatal(err)
	}
	return restricted
}

func TestRunAsPreservesOrdinaryReadsAndRestoresHost(t *testing.T) {
	token := lowIdentity(t)
	root := t.TempDir()
	public := filepath.Join(root, "reference.txt")
	if err := os.WriteFile(public, []byte("ordinary reference"), 0600); err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	for n := 0; n < 8; n++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			err := RunAs(context.Background(), uintptr(token), func(ctx context.Context) error {
				if AccessToken(ctx) != uintptr(token) {
					return errors.New("child launch context lost the selected token")
				}
				raw, err := os.ReadFile(public)
				if err != nil || string(raw) != "ordinary reference" {
					return errors.New("ordinary reference became unavailable")
				}
				if err := os.WriteFile(filepath.Join(root, "worker.txt"), []byte("worker"), 0600); !os.IsPermission(err) {
					return errors.New("file I/O ignored the low execution identity")
				}
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	workers.Wait()
	if err := os.WriteFile(filepath.Join(root, "host.txt"), []byte("host"), 0600); err != nil {
		t.Fatalf("Host identity was not restored: %v", err)
	}
	if _, err := token.GetTokenUser(); err != nil {
		t.Fatal("RunAs closed the caller's token")
	}
}

func TestRunAsRejectsInvalidOrCancelledIdentity(t *testing.T) {
	called := false
	use := func(context.Context) error { called = true; return nil }
	if err := RunAs(context.Background(), uintptr(windows.InvalidHandle), use); err == nil || called {
		t.Fatal("invalid identity fell back to Host")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RunAs(ctx, 0, use); !errors.Is(err, context.Canceled) || called {
		t.Fatal("cancelled I/O ran")
	}
}

func TestRunAsRestoresIdentityAfterPanic(t *testing.T) {
	token := lowIdentity(t)
	func() {
		defer func() {
			if recover() != "identity-test" {
				t.Error("callback panic was lost")
			}
		}()
		_ = RunAs(context.Background(), uintptr(token), func(context.Context) error { panic("identity-test") })
	}()
	if err := os.WriteFile(filepath.Join(t.TempDir(), "host.txt"), []byte("host"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRunCommandUsesSelectedPrimaryIdentity(t *testing.T) {
	token := lowIdentity(t)
	for _, selected := range []uintptr{0, uintptr(token), uintptr(windows.InvalidHandle)} {
		root := t.TempDir()
		cmd := exec.CommandContext(context.Background(), "cmd.exe", "/Q", "/C", "echo worker>identity.txt")
		cmd.Dir, cmd.Env = root, os.Environ()
		tracked, err := RunCommand(WithAccessToken(context.Background(), selected), cmd, RunOptions{Track: true})
		if tracked != nil {
			defer tracked.Kill()
		}
		_, statErr := os.Stat(filepath.Join(root, "identity.txt"))
		if selected == 0 && (err != nil || statErr != nil) {
			t.Fatalf("Host control failed: %v / %v", err, statErr)
		}
		if selected != 0 && (err == nil || !os.IsNotExist(statErr)) {
			t.Fatalf("primary identity ignored: %v / %v", err, statErr)
		}
	}
	cmd := exec.Command("cmd.exe", "/C", "exit 0")
	if err := ApplyAccessToken(cmd, uintptr(token)); err == nil {
		t.Fatal("implicit Host environment was accepted")
	}
}
