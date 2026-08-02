package sandbox

import (
	"strings"
	"sync/atomic"
)

const aipWindowsSandboxFailureMarker = "__reasonix_windows_sandbox_failure__:"

const WindowsHelperCommand = "__reasonix_windows_sandbox"

var helperDispatchRegistered atomic.Bool

func RegisterHelperDispatch() { helperDispatchRegistered.Store(true) }

func HelperDispatchRegistered() bool { return helperDispatchRegistered.Load() }

// IsWindowsSandboxFailureOutput lets AIP classify helper startup failures as
// infrastructure failures. It is kept as a small compatibility boundary while
// the upstream Windows sandbox implementation evolves independently.
func IsWindowsSandboxFailureOutput(output string) bool {
	return strings.Contains(output, aipWindowsSandboxFailureMarker)
}
