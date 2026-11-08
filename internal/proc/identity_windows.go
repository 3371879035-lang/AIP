//go:build windows

package proc

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"syscall"

	"golang.org/x/sys/windows"
)

// RunAs confines synchronous file I/O to a disposable, locked OS thread.
// Children require an explicit primary token; thread impersonation alone
// does not change the identity of a newly created process.
func RunAs(ctx context.Context, token uintptr, use func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if token == 0 {
		return use(ctx)
	}
	var result error
	var panicValue any
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { panicValue = recover() }()
		runtime.LockOSThread()
		impersonate := windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateLoggedOnUser")
		if ok, _, err := impersonate.Call(token); ok == 0 {
			result = fmt.Errorf("select execution identity: %w", err)
			runtime.UnlockOSThread()
			return
		}
		defer func() {
			if err := windows.RevertToSelf(); err != nil {
				result = errors.Join(result, fmt.Errorf("restore Host identity: %w", err))
				// A locked goroutine exiting destroys its OS thread. Never return
				// a still-impersonating thread to Go's scheduler.
				return
			}
			runtime.UnlockOSThread()
		}()
		result = use(WithAccessToken(ctx, token))
	}()
	<-done
	if panicValue != nil {
		panic(panicValue)
	}
	return result
}

func ApplyAccessToken(cmd *exec.Cmd, token uintptr) error {
	if token == 0 {
		return nil
	}
	if cmd.Env == nil {
		return fmt.Errorf("selected execution identity requires an explicit environment")
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	if cmd.SysProcAttr.Token != 0 && uintptr(cmd.SysProcAttr.Token) != token {
		return fmt.Errorf("conflicting process execution identities")
	}
	cmd.SysProcAttr.Token = syscall.Token(token)
	return nil
}
