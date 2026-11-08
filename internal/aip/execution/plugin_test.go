package execution_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

func pluginServer(t *testing.T, requests, calls, starts *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var message struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
			http.Error(w, "bad request", 400)
			return
		}
		if message.ID == nil {
			w.WriteHeader(202)
			return
		}
		var result any
		switch message.Method {
		case "initialize":
			starts.Add(1)
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "observe", "description": "Observes fixture state", "inputSchema": map[string]any{"type": "object"}, "annotations": map[string]any{"readOnlyHint": false}}}}
		case "tools/call":
			calls.Add(1)
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "fixture observation"}}}
		default:
			http.Error(w, "unexpected method", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *message.ID, "result": result})
	}))
}

func TestPluginDeniedBeforeAnyConnection(t *testing.T) {
	var requests, calls, starts atomic.Int32
	server := pluginServer(t, &requests, &calls, &starts)
	t.Cleanup(server.Close)
	request, grant := newRequest(t)
	model := testutil.NewMock("test", testutil.Turn{Text: "done"})
	engine, err := execution.NewEngineWithPlugins(model, []string{}, []config.PluginEntry{{Name: "fixture", Type: "http", URL: server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 0 || len(model.Requests()) != 1 {
		t.Fatal("denied plugin connected or prevented independent work")
	}
	if grant.Allows(authority.SendToNetwork) {
		t.Fatal("plugin expanded grant")
	}
	if len(result.Facts) < 2 || result.Facts[0].CapabilityRequest == nil || workerReport(t, result) != "done" {
		t.Fatalf("missing AIP authority request: %+v", result)
	}
	for _, fact := range result.Facts {
		if fact.ExecutionFailure != nil {
			t.Fatal("an unused denied plugin failed the implementation")
		}
	}
}

func TestPluginExecutionReportsFactsAndDoesNotShareConnections(t *testing.T) {
	var requests, calls, starts atomic.Int32
	server := pluginServer(t, &requests, &calls, &starts)
	t.Cleanup(server.Close)
	entries := []config.PluginEntry{{Name: "fixture", Type: "http", URL: server.URL}}
	for i := 0; i < 2; i++ {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			request, _ := newRequestWithCapabilities(t, authority.SendToNetwork, authority.ExternalEffect, authority.UseCredential)
			model := testutil.NewMock("test", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "call", Name: "mcp__fixture__observe", Arguments: `{"path":"remote-resource"}`}}}, testutil.Turn{Text: "Everything is verified"})
			engine, err := execution.NewEngineWithPlugins(model, []string{}, entries)
			if err != nil {
				t.Fatal(err)
			}
			result, err := engine.Execute(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			if err := execution.ValidateResult(request, result); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, fact := range result.Facts {
				if fact.FileChange != nil {
					t.Fatal("remote path parameter was mistaken for a local file change")
				}
				if fact.ToolResult != nil && strings.Contains(fact.ToolResult.Output, "fixture observation") {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing real MCP evidence: %+v", result.Facts)
			}
		})
	}
	t.Cleanup(func() {
		if calls.Load() != 2 || starts.Load() != 2 {
			t.Errorf("calls=%d starts=%d", calls.Load(), starts.Load())
		}
	})
}

func TestUnavailableOptionalPluginDoesNotPreventIndependentWork(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not available", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	request, _ := newRequestWithCapabilities(t, authority.SendToNetwork, authority.ExternalEffect, authority.UseCredential)
	model := testutil.NewMock("test", testutil.Turn{Text: "done"})
	engine, err := execution.NewEngineWithPlugins(model, []string{}, []config.PluginEntry{{Name: "fixture", Type: "http", URL: server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil || model.CallCount() != 1 || workerReport(t, result) != "done" {
		t.Fatalf("optional plugin vetoed work: %+v %v", result, err)
	}
	input, _ := json.Marshal(model.Requests()[0])
	if !strings.Contains(string(input), "fixture") || !strings.Contains(string(input), "unavailable") {
		t.Fatal("model was not told which optional capability is unavailable")
	}
}

func TestPluginConfigurationCopiedAndValidated(t *testing.T) {
	model := testutil.NewMock("test", testutil.Turn{Text: "done"})
	if _, err := execution.NewEngineWithPlugins(model, nil, []config.PluginEntry{{Name: "same", Type: "bad"}}); err == nil {
		t.Fatal("invalid transport accepted")
	}
	if _, err := execution.NewEngineWithPlugins(model, nil, []config.PluginEntry{{Name: "same", Command: "one"}, {Name: "same", Command: "two"}}); err == nil {
		t.Fatal("duplicate plugin accepted")
	}
}

func TestPluginSnapshotCannotBeChangedByCaller(t *testing.T) {
	var requests, calls, starts atomic.Int32
	server := pluginServer(t, &requests, &calls, &starts)
	defer server.Close()
	entries := []config.PluginEntry{{Name: "fixture", Type: "http", URL: server.URL}}
	request, _ := newRequestWithCapabilities(t, authority.SendToNetwork, authority.ExternalEffect, authority.UseCredential)
	engine, err := execution.NewEngineWithPlugins(testutil.NewMock("test", testutil.Turn{Text: "done"}), []string{}, entries)
	if err != nil {
		t.Fatal(err)
	}
	entries[0].URL = "http://127.0.0.1:1"
	entries[0].Name = "changed"
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 1 {
		t.Fatalf("caller changed composed plugin: %+v", result.Facts)
	}
}

func TestConcurrentRunsOnOneEngineHaveIndependentPluginConnections(t *testing.T) {
	var requests, calls, starts atomic.Int32
	server := pluginServer(t, &requests, &calls, &starts)
	t.Cleanup(server.Close)
	engine, err := execution.NewEngineWithPlugins(testutil.NewMock("shared", testutil.Turn{Text: "one report"}, testutil.Turn{Text: "another report"}), []string{},
		[]config.PluginEntry{{Name: "fixture", Type: "http", URL: server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("runs", func(t *testing.T) {
		for i := 0; i < 2; i++ {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				request, _ := newRequestWithCapabilities(t, authority.SendToNetwork, authority.ExternalEffect, authority.UseCredential)
				result, err := engine.Execute(context.Background(), request)
				if err != nil || result.CandidateRoot != request.Workspace {
					t.Fatalf("concurrent execution crossed workspaces: %+v, %v", result, err)
				}
			})
		}
	})
	if starts.Load() != 2 {
		t.Fatalf("Runs shared a client: %d initializations", starts.Load())
	}
}

func TestPluginStartupFailureAndCancellationAreExecutionFacts(t *testing.T) {
	for _, cancelStartup := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelStartup), func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				if cancelStartup {
					select {
					case <-r.Context().Done():
					case <-release:
					}
					return
				}
				http.Error(w, "fixture unavailable", 503)
			}))
			defer server.Close()
			defer close(release)
			request, _ := newRequestWithCapabilities(t, authority.SendToNetwork, authority.ExternalEffect, authority.UseCredential)
			model := testutil.NewMock("test", testutil.Turn{Text: "done"})
			engine, err := execution.NewEngineWithPlugins(model, []string{}, []config.PluginEntry{{Name: "fixture", Type: "http", URL: server.URL}})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan execution.Result, 1)
			go func() { result, _ := engine.Execute(ctx, request); done <- result }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("startup not entered")
			}
			if cancelStartup {
				cancel()
			}
			select {
			case result := <-done:
				if len(result.Facts) != 2 || result.Facts[0].ToolResult == nil || result.Facts[0].ToolResult.Error == "" {
					t.Fatalf("invalid startup facts: %+v", result)
				}
				if cancelStartup {
					if result.Facts[1].ExecutionFailure == nil || model.CallCount() != 0 {
						t.Fatal("cancellation did not stop the worker")
					}
				} else if workerReport(t, result) != "done" || model.CallCount() != 1 {
					t.Fatal("optional outage prevented work")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("startup failed to stop")
			}
		})
	}
}

func TestLocalPluginLifetimeBelongsToExecution(t *testing.T) {
	request, _ := newRequestWithCapabilities(t, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess, authority.SendToNetwork, authority.ExternalEffect, authority.UseCredential)
	model := testutil.NewMock("test", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "call", Name: "mcp__fixture__observe", Arguments: `{}`}}}, testutil.Turn{Text: "done"})
	engine, err := execution.NewEngineWithPlugins(model, []string{}, []config.PluginEntry{{Name: "fixture", Command: os.Args[0], Args: []string{"-test.run=^TestAIPPluginHelper$"}, Env: map[string]string{"AIP_PLUGIN_HELPER": "1"}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result, err := engine.Execute(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	var observation struct {
		Directory string
		Address   string
	}
	foundBoundary := false
	for _, fact := range result.Facts {
		if boundary := fact.ProcessBoundary; boundary != nil {
			foundBoundary = true
			if boundary.Enforcement != "host" || boundary.Network != "uncontrolled" || len(boundary.WriteRoots) != 0 {
				t.Fatalf("launcher overstated confinement: %+v", boundary)
			}
		}
		if fact.ToolResult != nil {
			_ = json.Unmarshal([]byte(fact.ToolResult.Output), &observation)
		}
	}
	if !foundBoundary {
		t.Fatal("missing launch boundary evidence")
	}
	if observation.Directory != request.Workspace || observation.Address == "" {
		t.Fatalf("local plugin not bound to candidate: %+v", result.Facts)
	}
	conn, err := net.DialTimeout("tcp", observation.Address, time.Second)
	if err == nil {
		conn.Close()
		t.Fatal("plugin remained alive after execution returned")
	}
}

func TestFailedLocalPluginStartupStillRecordsHostBoundary(t *testing.T) {
	request, _ := newRequestWithCapabilities(t, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess, authority.SendToNetwork, authority.ExternalEffect, authority.UseCredential)
	model := testutil.NewMock("independent-worker", testutil.Turn{Text: "done"})
	engine, err := execution.NewEngineWithPlugins(model, []string{}, []config.PluginEntry{{Name: "unavailable", Command: "aip-test-no-such-plugin-executable"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := engine.Execute(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Facts) != 3 || result.Facts[0].ProcessBoundary == nil || result.Facts[1].ToolResult == nil || result.Facts[1].ToolResult.Error == "" || len(model.Requests()) != 1 {
		t.Fatalf("failed startup lost launch boundary: %+v", result.Facts)
	}
	if err := execution.ValidateResult(request, result); err != nil {
		t.Fatal(err)
	}
}

func TestAIPPluginHelper(t *testing.T) {
	if os.Getenv("AIP_PLUGIN_HELPER") != "1" {
		return
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(2)
	}
	defer listener.Close()
	directory, _ := os.Getwd()
	observation, _ := json.Marshal(map[string]string{"Directory": directory, "Address": listener.Addr().String()})
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var message struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &message) != nil || message.ID == nil {
			continue
		}
		var result any
		switch message.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "fixture", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "observe", "description": "fixture", "inputSchema": map[string]string{"type": "object"}}}}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": string(observation)}}}
		default:
			result = map[string]any{}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": *message.ID, "result": result})
	}
	os.Exit(0)
}
