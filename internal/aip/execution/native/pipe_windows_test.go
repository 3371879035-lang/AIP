//go:build windows

package native

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"reasonix/internal/tool/builtin"
)

func TestWindowsPipeWorkerRoundTrip(t *testing.T) {
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	names, handles, err := createWorkerPipes(owner.User.Sid.String(), owner.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, handle := range handles {
			if handle != 0 {
				_ = windows.CloseHandle(handle)
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		child, err := OpenWorkerPipes(names[0], names[1])
		if err != nil {
			done <- err
			return
		}
		defer child.Close()
		done <- Serve(ctx, child)
	}()
	var files []*os.File
	defer func() {
		for _, file := range files {
			_ = file.Close()
		}
	}()
	for n, handle := range handles {
		if err := connectWorkerPipe(ctx, handle, uint32(os.Getpid())); err != nil {
			t.Fatal(err)
		}
		files = append(files, os.NewFile(uintptr(handle), names[n]))
		handles[n] = 0
	}
	parent := &pipeStream{reader: files[1], writer: files[0]}
	root := t.TempDir()
	w := builtin.Workspace{Dir: root, WriteRoots: []string{root}, ReadAllowed: func(_, _ string) bool { return true }}
	c, err := newClient(ctx, parent, func() {}, w, []string{"write_file", "read_file", "grep"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	// Exceed the native pipe buffer and exercise both normal and reverse RPC.
	content := strings.Repeat("native round trip\n", 10000)
	raw, _ := json.Marshal(map[string]string{"path": "large.txt", "content": content})
	if _, err := c.bind(w.Tools("write_file")[0]).Execute(ctx, raw); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(root + string(os.PathSeparator) + "large.txt")
	if err != nil || string(actual) != content {
		t.Fatalf("pipe changed file content: %v", err)
	}
	if output, err := c.bind(w.Tools("grep")[0]).Execute(ctx, json.RawMessage(`{"path":".","pattern":"native round trip"}`)); err != nil || !strings.Contains(output, "large.txt") {
		t.Fatalf("reverse RPC failed: %q %v", output, err)
	}
	c.close()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("worker failed to close")
	}
}

func TestWindowsPipeConnectCancellation(t *testing.T) {
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	_, handles, err := createWorkerPipes(owner.User.Sid.String(), owner.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, handle := range handles {
			_ = windows.CloseHandle(handle)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := connectWorkerPipe(ctx, handles[0], uint32(os.Getpid())); err != context.DeadlineExceeded {
		t.Fatalf("pending connection not cancelled: %v", err)
	}
}

func TestWindowsPipeRejectsUnexpectedProcess(t *testing.T) {
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	names, handles, err := createWorkerPipes(owner.User.Sid.String(), owner.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, handle := range handles {
			_ = windows.CloseHandle(handle)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		stream, err := OpenWorkerPipes(names[0], names[1])
		if err == nil {
			defer stream.Close()
			<-ctx.Done()
		}
		done <- err
	}()
	if err := connectWorkerPipe(ctx, handles[0], uint32(os.Getpid())+1); err == nil || !strings.Contains(err.Error(), "not the launched worker") {
		t.Fatalf("different process accepted: %v", err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
