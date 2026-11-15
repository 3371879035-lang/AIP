// Package native hosts existing tools under a provisioned execution identity.
// Model calls, Authority, state authentication and acceptance remain in AIP.
package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"reasonix/internal/aip/artifact"
	"reasonix/internal/diff"
	"reasonix/internal/jobs"
	"reasonix/internal/plugin"
	"reasonix/internal/rpcwire"
	"reasonix/internal/sandbox"
	"reasonix/internal/terminal"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

const maxFrame = 24 << 20

type initialization struct {
	Directory        string
	ProcessDirectory string
	WriteRoots       []string
	Names            []string
	CheckReads       bool
	Shell            sandbox.Shell
}

type readCheck struct{ Name, Path string }

type invocation struct {
	ID            uint64
	Name          string
	Args          json.RawMessage
	ReaderIntent  bool
	InProcessOnly bool
}

type toolResult struct {
	Text   string
	Images []string
	Error  string
}

type progress struct {
	ID   uint64
	Text string
}

// Serve runs no Agent Loop and reads no product configuration. Only the
// authenticated parent pipe supplies its available tools and workspace.
func Serve(ctx context.Context, stream io.ReadWriteCloser) error {
	defer stream.Close()
	conn := rpcwire.NewConn(stream, stream, rpcwire.Options{StrictJSONRPC: true, MaxInboundBytes: maxFrame, MaxOutboundBytes: maxFrame})
	registry := tool.NewRegistry()
	shell := &terminal.Shell{}
	defer shell.Close()
	manager := jobs.NewManager(nil)
	defer manager.CloseWithGrace(-1)
	plugins := &plugin.Host{}
	defer plugins.Close()
	processDirectory := ""
	var initialized atomic.Bool
	conn.Handle("initialize", func(ctx context.Context, raw json.RawMessage) (any, error) {
		if !initialized.CompareAndSwap(false, true) {
			return nil, fmt.Errorf("execution worker already initialized")
		}
		var request initialization
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		workspace := builtin.Workspace{Dir: request.Directory, ProcessDirectory: request.ProcessDirectory, WriteRoots: request.WriteRoots, ExecutionShell: shell, Bash: sandbox.Spec{Shell: request.Shell}}
		processDirectory = request.ProcessDirectory
		if request.CheckReads {
			workspace.ReadAllowed = func(name, path string) bool {
				raw, err := conn.Request(ctx, "check-read", readCheck{Name: name, Path: path})
				var allowed bool
				return err == nil && json.Unmarshal(raw, &allowed) == nil && allowed
			}
		}
		for _, name := range request.Names {
			if name == "inspect_artifact" {
				inspector, err := artifact.NewInspector(nil)
				if err != nil {
					return nil, err
				}
				registry.Add(inspector)
				continue
			}
			if _, ok := tool.LookupBuiltin(name); !ok {
				return nil, fmt.Errorf("unknown worker capability %q", name)
			}
			for _, candidate := range workspace.Tools(name) {
				registry.Add(candidate)
			}
		}
		return true, nil
	})
	conn.Handle("execute", func(ctx context.Context, raw json.RawMessage) (any, error) {
		if !initialized.Load() {
			return nil, fmt.Errorf("execution worker is not initialized")
		}
		var request invocation
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		candidate, ok := registry.Get(request.Name)
		if ok && request.Name == "inspect_artifact" {
			var options []artifact.Option
			if request.InProcessOnly {
				options = append(options, artifact.WithoutProcessExtractors())
			}
			var err error
			candidate, err = artifact.NewInspector(nil, options...)
			if err != nil {
				return nil, err
			}
			ok = true
		}
		if !ok {
			return nil, fmt.Errorf("worker capability unavailable")
		}
		ctx = jobs.WithSession(jobs.WithManager(ctx, manager), "native-worker")
		if request.ReaderIntent {
			ctx = tool.WithReaderExecutionIntent(ctx)
		}
		ctx = tool.WithProgress(ctx, func(text string) { _ = conn.Notify("progress", progress{ID: request.ID, Text: text}) })
		var result toolResult
		var err error
		if imageTool, ok := candidate.(tool.ImageTool); ok {
			result.Text, result.Images, err = imageTool.ExecuteWithImages(ctx, request.Args)
		} else {
			result.Text, err = candidate.Execute(ctx, request.Args)
		}
		if err != nil {
			result.Error = err.Error()
		}
		return result, nil
	})
	conn.Handle("preview", func(ctx context.Context, raw json.RawMessage) (any, error) {
		var request invocation
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		candidate, ok := registry.Get(request.Name)
		if !ok {
			return nil, fmt.Errorf("worker capability unavailable")
		}
		preview, ok := candidate.(tool.Previewer)
		if !ok {
			return nil, fmt.Errorf("worker preview unavailable")
		}
		return preview.Preview(request.Args)
	})
	conn.Handle("connect-plugin", func(callCtx context.Context, raw json.RawMessage) (any, error) {
		if !initialized.Load() {
			return nil, fmt.Errorf("execution worker is not initialized")
		}
		var spec plugin.Spec
		if err := json.Unmarshal(raw, &spec); err != nil {
			return nil, err
		}
		// AIP has already prepared this spec. The implementation consumes it;
		// it never grants permissions or infers consent from an MCP annotation.
		if spec.Dir != "" && processDirectory != "" {
			spec.Dir = processDirectory
		}
		if spec.Type == "" || spec.Type == "stdio" {
			state, err := os.MkdirTemp("", "mcp-")
			if err != nil {
				return nil, err
			}
			spec.StateDir = state
		}
		tools, err := plugins.EnsureConnectedWithLifecycle(ctx, callCtx, spec, 0)
		if err != nil {
			return nil, err
		}
		catalog := make([]pluginTool, 0, len(tools))
		for _, candidate := range tools {
			metadata, ok := candidate.(tool.MCPMetadata)
			if !ok {
				return nil, fmt.Errorf("MCP tool lacks server identity")
			}
			info := pluginTool{NameValue: candidate.Name(), DescriptionValue: candidate.Description(), SchemaValue: candidate.Schema(), ReadOnlyValue: candidate.ReadOnly(),
				Server: metadata.MCPServerName(), Raw: metadata.MCPRawToolName()}
			if visible, ok := candidate.(tool.MCPVisibleMetadata); ok {
				info.Visible = visible.MCPVisibleToolName()
			}
			if source, ok := candidate.(tool.MCPPackageMetadata); ok {
				info.Package = source.MCPPackageName()
			}
			if authorized, ok := candidate.(tool.MCPServerAuthorization); ok {
				info.Authorized = authorized.MCPServerAuthorized()
			}
			if annotations, ok := candidate.(tool.MCPAnnotations); ok {
				info.Destructive = annotations.MCPDestructiveHint()
			}
			catalog = append(catalog, info)
			registry.Add(candidate)
		}
		return catalog, nil
	})
	return conn.Serve(ctx)
}

type client struct {
	conn     *rpcwire.Conn
	close    func()
	sequence atomic.Uint64
	mu       sync.Mutex
	progress map[uint64]tool.ProgressFunc
}

func newClient(ctx context.Context, stream io.ReadWriteCloser, stop func(), workspace builtin.Workspace, names []string) (*client, error) {
	conn := rpcwire.NewConn(stream, stream, rpcwire.Options{StrictJSONRPC: true, MaxInboundBytes: maxFrame, MaxOutboundBytes: maxFrame})
	c := &client{conn: conn, progress: map[uint64]tool.ProgressFunc{}}
	var once sync.Once
	c.close = func() { once.Do(func() { stop(); _ = stream.Close() }) }
	context.AfterFunc(ctx, c.close)
	conn.Handle("check-read", func(_ context.Context, raw json.RawMessage) (any, error) {
		var request readCheck
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		return workspace.ReadAllowed != nil && workspace.ReadAllowed(request.Name, request.Path), nil
	})
	conn.HandleNotify("progress", func(_ context.Context, raw json.RawMessage) {
		var p progress
		if json.Unmarshal(raw, &p) != nil {
			return
		}
		c.mu.Lock()
		fn := c.progress[p.ID]
		c.mu.Unlock()
		if fn != nil {
			fn(p.Text)
		}
	})
	go func() { _ = conn.Serve(ctx); c.close() }()
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := conn.Request(startup, "initialize", initialization{Directory: workspace.Dir, ProcessDirectory: workspace.ProcessDirectory, WriteRoots: workspace.WriteRoots, Names: names, CheckReads: workspace.ReadAllowed != nil, Shell: workspace.Bash.Shell}); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

type remoteTool struct {
	tool.Tool
	client *client
}

func (t *remoteTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	text, _, err := t.ExecuteWithImages(ctx, args)
	return text, err
}

func (t *remoteTool) ExecuteWithImages(ctx context.Context, args json.RawMessage) (string, []string, error) {
	c := t.client
	request := invocation{ID: c.sequence.Add(1), Name: t.Name(), Args: args, ReaderIntent: tool.HasReaderExecutionIntent(ctx)}
	if inspector, ok := t.Tool.(*artifact.Inspector); ok {
		request.InProcessOnly = inspector.ProcessExtractorsDisabled()
		// Explicit inputs belong to the Host's existing materializer, not the
		// execution account's filesystem. The outer Authority gate has already
		// permitted this call; arbitrary paths remain worker-side I/O.
		registered, err := inspector.IsRegisteredInput(args)
		if err != nil {
			return "", nil, err
		}
		if registered {
			return inspector.ExecuteWithImages(ctx, args)
		}
	}
	if emit, ok := tool.ProgressFrom(ctx); ok {
		c.mu.Lock()
		c.progress[request.ID] = emit
		c.mu.Unlock()
		defer func() { c.mu.Lock(); delete(c.progress, request.ID); c.mu.Unlock() }()
	}
	stop := context.AfterFunc(ctx, c.close)
	defer stop()
	raw, err := c.conn.Request(ctx, "execute", request)
	if err != nil {
		return "", nil, err
	}
	var result toolResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", nil, err
	}
	if result.Error != "" {
		err = errors.New(result.Error)
	}
	return result.Text, result.Images, err
}

type remotePreview struct{ *remoteTool }

func (t *remotePreview) Preview(args json.RawMessage) (change diff.Change, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	raw, err := t.client.conn.Request(ctx, "preview", invocation{Name: t.Name(), Args: args})
	if err == nil {
		err = json.Unmarshal(raw, &change)
	}
	return change, err
}

func (c *client) bind(candidate tool.Tool) tool.Tool {
	base := &remoteTool{Tool: candidate, client: c}
	hint, hasHint := candidate.(tool.SnipHinter)
	if _, ok := candidate.(tool.Previewer); ok {
		preview := &remotePreview{base}
		if hasHint {
			return struct {
				*remotePreview
				tool.SnipHinter
			}{preview, hint}
		}
		return preview
	}
	if hasHint {
		return struct {
			*remoteTool
			tool.SnipHinter
		}{base, hint}
	}
	return base
}
