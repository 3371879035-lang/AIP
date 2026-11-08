//go:build !windows

package proc

import (
	"context"
	"fmt"
	"os/exec"
)

func RunAs(ctx context.Context, token uintptr, use func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if token != 0 {
		return fmt.Errorf("Windows execution identity is unavailable on this platform")
	}
	return use(ctx)
}

func ApplyAccessToken(_ *exec.Cmd, token uintptr) error {
	if token != 0 {
		return fmt.Errorf("Windows execution identity is unavailable on this platform")
	}
	return nil
}
