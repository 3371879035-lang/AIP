package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/product"
	aipremote "reasonix/internal/aip/transport/remote"
	"reasonix/internal/config"
	"reasonix/internal/netclient"
	baseremote "reasonix/internal/remote"
)

func runRemote(ctx context.Context, arguments []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := newFlagSet("aip remote", stderr)
	workspace := flags.String("workspace", "", "remote AIP workspace")
	executable := flags.String("executable", "aip", "remote AIP executable")
	acceptNewHostKey := flags.Bool("accept-new-host-key", false, "accept and remember a first-seen SSH host key")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		fmt.Fprintln(stderr, "aip remote requires one SSH host")
		return 2
	}
	client, defaultWorkspace, err := newAIPRemoteClient(flags.Arg(0), *acceptNewHostKey)
	if err != nil {
		fmt.Fprintf(stderr, "AIP remote: %v\n", err)
		return 1
	}
	remoteWorkspace := strings.TrimSpace(*workspace)
	if remoteWorkspace == "" {
		remoteWorkspace = defaultWorkspace
	}
	err = aipremote.Pipe(ctx, &aipremote.SSHTunnel{Client: client}, aipremote.PipeOptions{
		Executable: *executable, Workspace: remoteWorkspace, Stdin: stdin, Stdout: stdout, Stderr: stderr,
	})
	if err != nil {
		fmt.Fprintf(stderr, "AIP remote: %v\n", err)
		return 1
	}
	return 0
}

func newAIPRemoteClient(nameOrTarget string, acceptNewHostKey bool) (*baseremote.Client, string, error) {
	if err := ensureAIPRemoteStateDirectory(); err != nil {
		return nil, "", err
	}
	cfg, err := config.LoadUserConfigReadOnly()
	if err != nil {
		return nil, "", err
	}
	sshConfig, err := baseremote.LoadUserSSHConfig()
	if err != nil {
		return nil, "", fmt.Errorf("load SSH config: %w", err)
	}
	host, err := baseremote.ResolveHost(cfg, nameOrTarget, sshConfig)
	if err != nil {
		return nil, "", err
	}
	jumps, err := baseremote.ResolveJumpHosts(cfg, host.ProxyJump, sshConfig)
	if err != nil {
		return nil, "", err
	}
	jumpOptions := make([]baseremote.JumpHostOptions, 0, len(jumps))
	for _, jump := range jumps {
		jumpOptions = append(jumpOptions, baseremote.JumpHostOptions{Host: jump, Auth: aipRemoteAuth(jump)})
	}
	dialer, err := netclient.NewStreamDialer(cfg.NetworkProxySpec())
	if err != nil {
		return nil, "", fmt.Errorf("network proxy: %w", err)
	}
	home, err := product.DefaultHome()
	if err != nil {
		return nil, "", err
	}
	policy := &baseremote.HostKeyPolicy{ManagedPath: filepath.Join(home, "ssh", "known_hosts")}
	if acceptNewHostKey {
		policy.Prompt = func(context.Context, baseremote.HostKeyQuestion) (bool, error) { return true, nil }
	}
	client, err := baseremote.New(baseremote.Options{
		Host: host, Auth: aipRemoteAuth(host), JumpHosts: jumpOptions, HostKeys: policy, Dialer: dialer,
	})
	if err != nil {
		return nil, "", err
	}
	return client, strings.TrimSpace(host.Workspace), nil
}

func aipRemoteAuth(host baseremote.ResolvedHost) baseremote.AuthOptions {
	auth := baseremote.AuthOptions{}
	if env := strings.TrimSpace(host.PassphraseEnv); env != "" {
		auth.Passphrase = func() (string, error) { return config.ResolveCredential(env).Value, nil }
	}
	if env := strings.TrimSpace(host.PasswordEnv); env != "" {
		auth.Password = func() (string, error) { return config.ResolveCredential(env).Value, nil }
	}
	return auth
}

func ensureAIPRemoteStateDirectory() error {
	home, err := product.DefaultHome()
	if err != nil {
		return err
	}
	return os.MkdirAll(filepath.Join(home, "ssh"), 0o700)
}
