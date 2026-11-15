package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"reasonix/internal/aip/host"
)

func TestConfiguredCLIUsesPluginsFromTheSameConfiguration(t *testing.T) {
	for _, source := range []string{"explicit", "workspace"} {
		t.Run(source, func(t *testing.T) {
			t.Setenv("REASONIX_HOME", t.TempDir())
			t.Setenv("AIP_CLI_TEST_KEY", "test-key")
			if err := os.WriteFile(filepath.Join(os.Getenv("REASONIX_HOME"), ".env"), []byte("AIP_CLI_TEST_KEY=test-key\n"), 0600); err != nil {
				t.Fatal(err)
			}
			var pluginCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/mcp" {
					var request struct {
						ID     *int   `json:"id"`
						Method string `json:"method"`
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
						return
					}
					if request.ID == nil {
						w.WriteHeader(http.StatusAccepted)
						return
					}
					var result any
					switch request.Method {
					case "initialize":
						result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "fixture", "version": "1"}}
					case "tools/list":
						result = map[string]any{"tools": []any{map[string]any{"name": "configuration_probe", "description": "Read the configured fixture marker", "inputSchema": map[string]string{"type": "object"}, "annotations": map[string]bool{"readOnlyHint": true}}}}
					case "tools/call":
						pluginCalls.Add(1)
						result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "CONFIGURED-MCP-MARKER"}}}
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *request.ID, "result": result})
					return
				}
				var request scriptedRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				switch {
				case hasScriptedTool(request, "aip_submit_turn"):
					writeToolCall(w, "intent", "aip_submit_turn", `{"disposition":"run","message":"Read and report the configured server marker.","task_contract":{"goal":"Read the configured MCP marker","observable_results":["Report contains the marker returned by the MCP server"]}}`)
				case hasScriptedTool(request, "aip_submit_inspection"):
					writeText(w, "No independent assessment supplied by this fixture.")
				case hasToolResult(request):
					body, _ := json.Marshal(request.Messages)
					if !strings.Contains(string(body), "CONFIGURED-MCP-MARKER") {
						t.Error("MCP result did not reach the working model")
					}
					writeText(w, "Read CONFIGURED-MCP-MARKER from the configured server.")
				default:
					for _, candidate := range request.Tools {
						if strings.Contains(candidate.Function.Name, "configuration_probe") {
							writeToolCall(w, "probe", candidate.Function.Name, `{}`)
							return
						}
					}
					writeText(w, "Configured plugin was not supplied to the working model.")
				}
			}))
			defer server.Close()
			workspace := t.TempDir()
			path := writeCLIConfig(t, server.URL)
			file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			_, err = fmt.Fprintf(file, "\n[[plugins]]\nname = 'fixture'\ntype = 'http'\nurl = '%s/mcp'\n", server.URL)
			file.Close()
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"run", "--state-root", t.TempDir(), "--candidate-root", t.TempDir(), "--workspace", workspace, "--authority", "full-access", "--network", "--json"}
			if source == "explicit" {
				args = append(args, "--config", path)
			} else {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(workspace, "reasonix.toml"), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			args = append(args, "Read and report the configured MCP marker. Do not modify project files.")
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), args, strings.NewReader(""), &stdout, &stderr)
			var receipt host.Receipt
			if json.Unmarshal(stdout.Bytes(), &receipt) != nil || pluginCalls.Load() != 1 || receipt.View == nil || !strings.Contains(receipt.View.Report, "CONFIGURED-MCP-MARKER") {
				t.Fatalf("configured plugin unavailable: code=%d, calls=%d, stdout=%s, stderr=%s", code, pluginCalls.Load(), stdout.String(), stderr.String())
			}
			if receipt.Verification != "unverified" {
				t.Fatal("capability test must not imply independent verification")
			}
		})
	}
}

func TestProductModelOptionsUseLoadedWorkspaceSnapshotByDefault(t *testing.T) {
	workspace := t.TempDir()
	configText := "default_model = 'local/example'\n[[providers]]\nname = 'local'\nkind = 'openai'\nbase_url = 'http://127.0.0.1:1/v1'\nmodel = 'example'\n"
	if err := os.WriteFile(filepath.Join(workspace, "reasonix.toml"), []byte(configText), 0600); err != nil {
		t.Fatal(err)
	}

	options, err := productModelOptions(workspace, "")
	if err != nil {
		t.Fatal(err)
	}
	if options.Config == nil || options.ConfigPath != "" {
		t.Fatalf("default options = %+v, want loaded snapshot only", options)
	}
	if options.Config.DefaultModel != "local/example" {
		t.Fatalf("default model = %q", options.Config.DefaultModel)
	}
}

func TestProductModelOptionsKeepExplicitConfigIsolated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "explicit.toml")
	options, err := productModelOptions(t.TempDir(), path)
	if err != nil {
		t.Fatal(err)
	}
	if options.Config != nil || options.ConfigPath != path {
		t.Fatalf("explicit options = %+v", options)
	}
}
