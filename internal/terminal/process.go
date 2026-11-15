// Package terminal provides the shared local PTY process implementation.
// Callers own authorization, command construction, lifetime and presentation.
package terminal

import "io"

type Spec struct {
	Path string
	Args []string
	Dir  string
	Env  []string
	Cols int
	Rows int
	// TrackChildren requires owned descendants to exit when the process closes.
	TrackChildren bool
	// AccessToken is a borrowed Windows primary token supplied by the trusted
	// execution boundary. The process must not fall back to Host on failure.
	AccessToken uintptr
}

type Process interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	Wait() (int, error)
}
