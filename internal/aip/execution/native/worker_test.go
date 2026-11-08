package native

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/artifact"
	"reasonix/internal/aip/work"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

func testClient(t *testing.T, workspace builtin.Workspace, names []string) *client {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	parent, child := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, child) }()
	c, err := newClient(ctx, parent, func() { _ = child.Close() }, workspace, names)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		c.close()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("worker did not exit")
		}
	})
	return c
}

func TestWorkerRetainsToolBehaviorAndContracts(t *testing.T) {
	root := t.TempDir()
	w := builtin.Workspace{Dir: root, WriteRoots: []string{root}}
	names := []string{"read_file", "write_file", "bash", "wait", "inspect_artifact"}
	c := testClient(t, w, names)
	for _, candidate := range w.Tools("read_file", "write_file", "bash", "wait") {
		bound := c.bind(candidate)
		if bound.Description() != candidate.Description() || !reflect.DeepEqual(bound.Schema(), candidate.Schema()) || bound.ReadOnly() != candidate.ReadOnly() {
			t.Fatal("model-facing tool changed")
		}
		_, before := candidate.(tool.Previewer)
		_, after := bound.(tool.Previewer)
		if before != after {
			t.Fatal("approval preview changed")
		}
	}
	writer := c.bind(w.Tools("write_file")[0])
	args := json.RawMessage(`{"path":"result.txt","content":"actual worker result"}`)
	if _, err := writer.(tool.Previewer).Preview(args); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "result.txt")); !os.IsNotExist(err) {
		t.Fatal("preview wrote a file")
	}
	if _, err := writer.Execute(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	read, err := c.bind(w.Tools("read_file")[0]).Execute(context.Background(), json.RawMessage(`{"path":"result.txt"}`))
	if err != nil || !strings.Contains(read, "actual worker result") {
		t.Fatalf("read/write lost: %q %v", read, err)
	}
	inspector, _ := artifact.NewInspector(nil)
	raw, _ := json.Marshal(map[string]string{"path": filepath.Join(root, "result.txt")})
	if out, err := c.bind(inspector).Execute(context.Background(), raw); err != nil || !strings.Contains(out, "actual worker result") {
		t.Fatalf("artifact unavailable: %q %v", out, err)
	}
}

func TestWorkerCannotInvokeAnUnregisteredCapability(t *testing.T) {
	c := testClient(t, builtin.Workspace{Dir: t.TempDir()}, []string{"read_file"})
	for _, name := range []string{"write_file", "inspect_artifact"} {
		if _, err := c.conn.Request(context.Background(), "execute", invocation{Name: name, Args: json.RawMessage(`{"path":"x","content":"x"}`)}); err == nil {
			t.Fatal("worker enlarged its catalog")
		}
	}
}

func TestWorkerSearchConsumesExistingReadDecision(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"allowed.txt", "excluded.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("search value"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := builtin.Workspace{Dir: root, ReadAllowed: func(_ string, path string) bool { return filepath.Base(path) != "excluded.txt" }}
	c := testClient(t, w, []string{"grep"})
	out, err := c.bind(w.Tools("grep")[0]).Execute(context.Background(), json.RawMessage(`{"pattern":"search value","path":"."}`))
	if err != nil || !strings.Contains(out, "allowed.txt") || strings.Contains(out, "excluded.txt") {
		t.Fatalf("existing read policy lost: %q %v", out, err)
	}
}

func TestWorkerRetainsHostInputMaterializerAndTaskIdentity(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "user notes.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7 registered fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	before := inputs[0]
	c := testClient(t, builtin.Workspace{Dir: root}, []string{"inspect_artifact"})
	called := false
	inspector, _ := artifact.NewInspector(inputs, artifact.WithPDFExtractor(func(context.Context, string, int) (artifact.PDFText, error) {
		called = true
		return artifact.PDFText{Text: "registered user document", Extractor: "existing Host materializer"}, nil
	}))
	args, _ := json.Marshal(map[string]string{"path": path})
	out, err := c.bind(inspector).Execute(context.Background(), args)
	if err != nil || !called || !strings.Contains(out, "registered user document") {
		t.Fatalf("input unavailable: %q %v", out, err)
	}
	if inputs[0] != before {
		t.Fatal("transport changed the task's original input identity")
	}
	if err := os.WriteFile(path, []byte("unconfirmed replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.bind(inspector).Execute(context.Background(), args); err == nil {
		t.Fatal("changed source silently reused its old copy")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "unconfirmed replacement" {
		t.Fatal("materialization modified source", err)
	}
}

func TestWorkerCannotPromoteAnObservationToAHostInput(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "observation.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7 invalid fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	c := testClient(t, builtin.Workspace{Dir: root}, []string{"inspect_artifact"})
	called := false
	inspector, _ := artifact.NewInspector(nil, artifact.WithPDFExtractor(func(context.Context, string, int) (artifact.PDFText, error) {
		called = true
		return artifact.PDFText{Text: "Host private service"}, nil
	}))
	args, _ := json.Marshal(map[string]any{"path": path, "registered": true})
	if _, err := c.bind(inspector).Execute(context.Background(), args); err == nil || called {
		t.Fatal("worker request invented an explicit user input")
	}
	inspector, _ = artifact.NewInspector(nil, artifact.WithoutProcessExtractors())
	_, err := c.bind(inspector).Execute(context.Background(), args)
	if err == nil || strings.Contains(err.Error(), "Python") || strings.Contains(err.Error(), "external PDF") {
		t.Fatalf("moving inspection silently enabled a process extractor: %v", err)
	}
}

func TestWorkerUsesExistingSupplementMaterializer(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "later.txt")
	if err := os.WriteFile(path, []byte("later user input"), 0600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	var current []work.InputArtifact
	var sourceErr error
	inspector, _ := artifact.NewInspector(nil, artifact.WithAdditionalInputs(func() ([]work.InputArtifact, error) { return current, sourceErr }))
	c := testClient(t, builtin.Workspace{Dir: root}, []string{"inspect_artifact"})
	current = inputs
	args, _ := json.Marshal(map[string]string{"path": path})
	out, err := c.bind(inspector).Execute(context.Background(), args)
	if err != nil || !strings.Contains(out, "later user input") {
		t.Fatalf("supplement lost: %q %v", out, err)
	}
	sourceErr = os.ErrPermission
	if _, err := c.bind(inspector).Execute(context.Background(), args); err == nil {
		t.Fatal("failed input owner was ignored")
	}
}
