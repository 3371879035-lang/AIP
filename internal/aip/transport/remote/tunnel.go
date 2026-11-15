// Package remote carries the AIP ACP protocol over an SSH process channel.
// It owns no task or product state; the remote process is the same AIP product
// session used by local ACP clients.
package remote

import (
	"context"
	"fmt"
	"io"
	"strings"

	baseremote "reasonix/internal/remote"
)

type Tunnel interface {
	Run(context.Context, string, io.Reader, io.Writer, io.Writer) error
}

type PipeOptions struct {
	Executable string
	Workspace  string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
}

func Pipe(ctx context.Context, tunnel Tunnel, options PipeOptions) error {
	if tunnel == nil {
		return fmt.Errorf("AIP remote tunnel is required")
	}
	executable := strings.TrimSpace(options.Executable)
	if executable == "" {
		executable = "aip"
	}
	command := shellQuote(executable) + " acp"
	if workspace := strings.TrimSpace(options.Workspace); workspace != "" {
		command += " --workspace " + shellQuote(workspace)
	}
	return tunnel.Run(ctx, command, options.Stdin, options.Stdout, options.Stderr)
}

// SSHTunnel adapts the mature low-level SSH client into a byte-stream tunnel.
// The low-level client performs authentication, host-key verification, and
// process transport only; it cannot interpret AIP messages or outcomes.
type SSHTunnel struct {
	Client *baseremote.Client
}

func (tunnel *SSHTunnel) Run(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error {
	if tunnel == nil || tunnel.Client == nil {
		return fmt.Errorf("AIP SSH client is required")
	}
	if err := tunnel.Client.Start(ctx); err != nil {
		return err
	}
	defer tunnel.Client.Close()
	client, err := tunnel.Client.SSH()
	if err != nil {
		return err
	}
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	session.Stdin = stdin
	session.Stdout = stdout
	session.Stderr = stderr
	if err := session.Start(command); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	select {
	case <-ctx.Done():
		_ = session.Close()
		<-done
		return ctx.Err()
	case err := <-done:
		return err
	}
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
