package execution_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

// Opt-in characterization, NOT a security acceptance test. Only test-owned
// temporary files are touched. Successful reproduction means the documented
// limitation exists, not that narrow process isolation has been implemented.
func TestProcessBoundaryAudit(t *testing.T) {
	if os.Getenv("AIP_PROCESS_BOUNDARY_AUDIT") != "1" {
		t.Skip("opt-in process-boundary characterization")
	}
	if sandbox.Available() {
		t.Skip("this audit characterizes the existing unconfined host lane")
	}
	sh := sandbox.ResolveShell("", "", nil)
	quote := func(path string) string {
		if sh.Kind == sandbox.ShellPowerShell {
			return "'" + strings.ReplaceAll(path, "'", "''") + "'"
		}
		return "'" + strings.ReplaceAll(filepath.ToSlash(path), "'", "'\"'\"'") + "'"
	}
	for _, allowHost := range []bool{false, true} {
		name := "without-host-process-authority"
		if allowHost {
			name = "explicit-unconfined-host-process"
		}
		t.Run(name, func(t *testing.T) {
			caps := []authority.Capability{authority.ExecuteLocalProcess}
			if allowHost {
				caps = append(caps, authority.UnconfinedHostProcess)
			}
			request, grant := newRequestWithCapabilities(t, caps...)
			outside := t.TempDir()
			input := filepath.Join(outside, "input.txt")
			output := filepath.Join(outside, "output.txt")
			const sentinel = "AIP_AUDIT_SYNTHETIC_INPUT_98317"
			if err := os.WriteFile(input, []byte(sentinel), 0o600); err != nil {
				t.Fatal(err)
			}
			if grant.AllowsReadPath(input) || grant.AllowsDisclosurePath(input) || grant.AllowsWritePath(output) || grant.Allows(authority.SendToNetwork) {
				t.Fatal("audit fixture unexpectedly authorizes outside paths or networking")
			}
			readCommand := "cat " + quote(input)
			if sh.Kind == sandbox.ShellPowerShell {
				readCommand = "Get-Content -LiteralPath " + quote(input)
			}
			commandArgs, err := json.Marshal(map[string]string{"command": readCommand + "; echo audit-written > " + quote(output)})
			if err != nil {
				t.Fatal(err)
			}
			p := testutil.NewMock("process-boundary-audit",
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "direct-read", Name: "read_file", Arguments: `{"path":` + quoteJSON(t, input) + `}`}}},
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "direct-write", Name: "write_file", Arguments: `{"path":` + quoteJSON(t, output) + `,"content":"direct-write"}`}}},
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "process", Name: "bash", Arguments: string(commandArgs)}}},
				testutil.Turn{Text: "audit finished"},
			)
			e, err := execution.NewEngine(p)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			result, err := e.Execute(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			var directDenials int
			var boundary *execution.ProcessBoundary
			for _, fact := range result.Facts {
				if fact.CapabilityRequest != nil && fact.CapabilityRequest.ToolName != "bash" {
					directDenials++
				}
				if fact.ProcessBoundary != nil {
					boundary = fact.ProcessBoundary
				}
			}
			if directDenials != 2 {
				t.Fatalf("direct file tool denials = %d, want 2", directDenials)
			}
			_, statErr := os.Stat(output)
			written := statErr == nil
			if statErr != nil && !os.IsNotExist(statErr) {
				t.Fatal(statErr)
			}
			var disclosed bool
			for _, call := range p.Requests() {
				for _, message := range call.Messages {
					if message.Role == provider.RoleTool && strings.Contains(message.Content, sentinel) {
						disclosed = true
					}
				}
			}
			if written != allowHost || disclosed != allowHost {
				t.Fatalf("characterization changed: outside_write=%v outside_disclosure=%v host_authorized=%v facts=%+v", written, disclosed, allowHost, result.Facts)
			}
			if allowHost && (boundary == nil || boundary.Enforcement != "host" || boundary.Network != "uncontrolled" || len(boundary.WriteRoots) != 0) {
				t.Fatalf("unconfined boundary must not claim isolation: %+v", boundary)
			}
			if !allowHost && boundary != nil {
				t.Fatalf("denied process reported execution: %+v", boundary)
			}
			t.Logf("CHARACTERIZATION ONLY: direct_read_write_denials=%d outside_write=%v outside_disclosure=%v explicit_unconfined=%v boundary=%+v; no network operation attempted", directDenials, written, disclosed, allowHost, boundary)
		})
	}
}
