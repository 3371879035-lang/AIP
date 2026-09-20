package remote_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	aipremote "reasonix/internal/aip/transport/remote"
)

type recordingTunnel struct {
	command string
	input   string
	err     error
}

func (tunnel *recordingTunnel) Run(_ context.Context, command string, stdin io.Reader, stdout, _ io.Writer) error {
	tunnel.command = command
	data, _ := io.ReadAll(stdin)
	tunnel.input = string(data)
	_, _ = io.WriteString(stdout, `{"jsonrpc":"2.0","id":1,"result":{"agentInfo":{"name":"AIP"}}}`+"\n")
	return tunnel.err
}

func TestPipeStartsOnlyRemoteAIPACPAndPreservesFrames(t *testing.T) {
	tunnel := &recordingTunnel{}
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n"
	var output bytes.Buffer
	if err := aipremote.Pipe(context.Background(), tunnel, aipremote.PipeOptions{
		Executable: "/opt/aip/bin/aip", Workspace: "/srv/project", Stdin: strings.NewReader(input), Stdout: &output, Stderr: io.Discard,
	}); err != nil {
		t.Fatal(err)
	}
	if tunnel.command != "'/opt/aip/bin/aip' acp --workspace '/srv/project'" {
		t.Fatalf("command = %q", tunnel.command)
	}
	if tunnel.input != input || !strings.Contains(output.String(), `"name":"AIP"`) {
		t.Fatalf("input=%q output=%q", tunnel.input, output.String())
	}
}

func TestPipeReturnsTransportFailureWithoutInventingRunState(t *testing.T) {
	want := errors.New("ssh disconnected")
	err := aipremote.Pipe(context.Background(), &recordingTunnel{err: want}, aipremote.PipeOptions{
		Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard,
	})
	if !errors.Is(err, want) {
		t.Fatalf("error = %v", err)
	}
}

func TestRemoteTransportDoesNotDependOnLegacyProductOwners(t *testing.T) {
	goName := "go"
	if runtime.GOOS == "windows" {
		goName += ".exe"
	}
	command := exec.Command(filepath.Join(runtime.GOROOT(), "bin", goName), "list", "-deps", ".")
	data, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, data)
	}
	dependencies := string(data)
	for _, forbidden := range []string{"reasonix/internal/remote/workbench", "reasonix/internal/remote/bootstrap", "reasonix/internal/control", "reasonix/internal/boot"} {
		if strings.Contains(dependencies, forbidden+"\n") || strings.HasSuffix(dependencies, forbidden) {
			t.Fatalf("remote AIP transport depends on %s", forbidden)
		}
	}
}
