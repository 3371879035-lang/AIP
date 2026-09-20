//go:build windows

package agent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"reasonix/internal/store"

	"golang.org/x/sys/windows"
)

// TestRemoveAndUnlockDeletesViaDispositionNotFallback pins the Windows delete
// path: the lock handle must carry DELETE access so the disposition call
// succeeds and the TOCTOU-free branch is the one actually taken. A fallback
// means the handle was opened without DELETE and the cleanup-vs-saver window
// is silently back.
func TestRemoveAndUnlockDeletesViaDispositionNotFallback(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "session.jsonl.lock")
	before := sessionLockDispositionFallbacks.Load()
	lock, err := tryTakeSessionLockFile(lockPath)
	if err != nil {
		t.Fatalf("tryTakeSessionLockFile: %v", err)
	}
	if err := lock.RemoveAndUnlock(); err != nil {
		t.Fatalf("RemoveAndUnlock: %v", err)
	}
	if got := sessionLockDispositionFallbacks.Load(); got != before {
		t.Fatalf("delete disposition fell back to path removal (%d -> %d); lock handle lacks DELETE access", before, got)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("lock file still present after RemoveAndUnlock (err=%v)", err)
	}
}

// TestTryTakeSessionLockFileTreatsOpenHandleAsHeld pins the sharing-violation
// mapping: a plain Go open (no DELETE sharing) must read as "held", not as an
// error, because reconcile treats held lock files as live and skips them.
func TestTryTakeSessionLockFileTreatsOpenHandleAsHeld(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "session.jsonl.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := tryTakeSessionLockFile(lockPath); !errors.Is(err, ErrSessionFileLockHeld) {
		t.Fatalf("tryTakeSessionLockFile with plain open handle = %v, want ErrSessionFileLockHeld", err)
	}
}

func TestTryLockSessionLeaseFileTreatsDeletePendingSidecarAsHeld(t *testing.T) {
	basePath := filepath.Join(t.TempDir(), "session.jsonl")
	lockPath := store.SessionLeaseLock(basePath)
	pathp, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(pathp,
		windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	info := struct{ DeleteFile uint32 }{DeleteFile: 1}
	if err := windows.SetFileInformationByHandle(handle, windows.FileDispositionInfo,
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		t.Fatal(err)
	}
	if _, err := tryLockSessionLeaseFile(basePath); !errors.Is(err, ErrSessionLeaseHeld) {
		t.Fatalf("delete-pending lease sidecar = %v, want ErrSessionLeaseHeld", err)
	}
}

func TestTryLockSessionLeaseFilePreservesPermanentAccessDenied(t *testing.T) {
	basePath := filepath.Join(t.TempDir(), "session.jsonl")
	lockPath := store.SessionLeaseLock(basePath)
	if err := os.WriteFile(lockPath, []byte("lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockPath, 0o400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(lockPath, 0o600)
	unlock, err := tryLockSessionLeaseFile(basePath)
	if unlock != nil {
		unlock()
	}
	if err == nil || errors.Is(err, ErrSessionLeaseHeld) {
		t.Fatalf("read-only lease sidecar = %v, want permanent access error", err)
	}
}
