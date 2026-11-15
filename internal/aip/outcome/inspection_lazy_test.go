package outcome_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

func authorizeInspectionProcess(t *testing.T, r *outcome.VerifyRequest, deny []string) {
	t.Helper()
	policy := permission.New("allow", nil, nil, deny).WithAllowDynamicBashFallback(true)
	grant, err := authority.NewGovernor().NewRunGrant(r.Run.AuthorityGrantID(), r.Run, authority.Scope{
		ToolPolicy: &policy,
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel,
			authority.WriteOrDelete, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Authority = grant
}

type observingInspectionProvider struct {
	*testutil.MockProvider
	observe func(int) error
}

func (p *observingInspectionProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	if err := p.observe(len(p.Requests())); err != nil {
		return nil, err
	}
	return p.MockProvider.Stream(ctx, request)
}

func TestInspectionCopyFollowsProcessLifetime(t *testing.T) {
	if !sandbox.Available() {
		t.Skip("requires the existing hard sandbox")
	}
	for _, stop := range []string{"complete", "batch", "provider-error", "cancel"} {
		t.Run(stop, func(t *testing.T) {
			r := inspectionRequest(t)
			authorizeInspectionProcess(t, &r, nil)
			root := t.TempDir()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var copyName string
			turns := []testutil.Turn{
				inspectCall("before", "read_file", `{"path":"result.txt"}`),
				inspectCall("write", "bash", `{"command":"echo first-check > result.txt"}`),
				inspectCall("append", "bash", `{"command":"echo second-check >> result.txt"}`),
				inspectCall("after", "read_file", `{"path":"result.txt"}`),
				inspectAnswer("pass", "write", "append", "after"),
			}
			if stop == "batch" {
				turns[1].ToolCalls = append(turns[1].ToolCalls, provider.ToolCall{ID: "between", Name: "read_file", Arguments: `{"path":"result.txt"}`})
				turns[1].ToolCalls = append(turns[1].ToolCalls, turns[2].ToolCalls...)
				turns = append(turns[:2], turns[3:]...)
			}
			p := &observingInspectionProvider{MockProvider: testutil.NewMock("checker", turns...), observe: func(call int) error {
				entries, err := os.ReadDir(root)
				if err != nil {
					t.Fatal(err)
				}
				if call < 2 {
					if len(entries) != 0 {
						t.Fatal("copy created before first authorized process")
					}
					return nil
				}
				if len(entries) != 1 {
					t.Fatalf("expected one reusable copy, got %v", entries)
				}
				if copyName != "" && copyName != entries[0].Name() {
					t.Fatal("successive commands changed verification copy")
				}
				copyName = entries[0].Name()
				if stop == "provider-error" {
					return errors.New("injected provider failure")
				}
				if stop == "cancel" {
					cancel()
					return ctx.Err()
				}
				return nil
			}}
			h, err := outcome.NewInspectionHarnessWithWorkspace(p, root)
			if err != nil {
				t.Fatal(err)
			}
			findings, err := h.Verify(ctx, r)
			if stop == "complete" || stop == "batch" {
				if err != nil || len(findings) != 1 || findings[0].Status != outcome.FindingPass ||
					!strings.Contains(findings[0].Detail, "first-check") || !strings.Contains(findings[0].Detail, "second-check") {
					t.Fatalf("checks and reads did not share their copy: %v %v", findings, err)
				}
			} else if err == nil || len(findings) != 0 {
				t.Fatalf("interrupted inspection published findings: %v %v", findings, err)
			}
			if stop == "batch" {
				requests := p.Requests()
				found := false
				for _, message := range requests[len(requests)-1].Messages {
					if message.Role == provider.RoleTool && message.ToolCallID == "between" {
						found = true
						if !strings.Contains(message.Content, "first-check") || strings.Contains(message.Content, "second-check") || strings.Contains(message.Content, "error:") {
							t.Fatalf("intermediate batch read missed preceding write: %s", message.Content)
						}
					}
				}
				if !found {
					t.Fatal("intermediate batch read was not executed")
				}
			}
			entries, readErr := os.ReadDir(root)
			if readErr != nil || len(entries) != 0 {
				t.Fatalf("disposable copy survived inspection: %v %v", entries, readErr)
			}
			if err := r.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestProcessCapableInspectionDoesNotCopyUntilAuthorizedCommand(t *testing.T) {
	if !sandbox.Available() {
		t.Skip("requires the existing hard sandbox")
	}
	for _, mode := range []string{"read-only", "denied-command", "copy-unavailable"} {
		t.Run(mode, func(t *testing.T) {
			r := inspectionRequest(t)
			var deny []string
			if mode == "denied-command" {
				deny = []string{"bash"}
			}
			authorizeInspectionProcess(t, &r, deny)
			turns := []testutil.Turn{inspectCall("read", "read_file", `{"path":"result.txt"}`)}
			if mode != "read-only" {
				turns = append(turns, inspectCall("check", "bash", `{"command":"echo unexpected > verifier-output.txt"}`))
			}
			answer := inspectAnswer("pass", "read-again")
			if mode == "copy-unavailable" || mode == "denied-command" {
				answer = inspectAnswer("unavailable", "check")
			}
			turns = append(turns, inspectCall("read-again", "read_file", `{"path":"result.txt"}`), answer)
			p := testutil.NewMock("checker", turns...)
			root := filepath.Join(t.TempDir(), "unused-verification")
			h, err := outcome.NewInspectionHarnessWithWorkspace(p, root)
			if err != nil {
				t.Fatal(err)
			}
			if mode != "denied-command" {
				if err := os.Remove(root); err != nil {
					t.Fatal(err)
				}
			}
			findings, err := h.Verify(context.Background(), r)
			if err != nil || len(findings) != 1 {
				t.Fatalf("independent reads depended on a scratch copy: %v %v", findings, err)
			}
			if mode == "read-only" && findings[0].Status != outcome.FindingPass || mode != "read-only" && findings[0].Status != outcome.FindingUnavailable {
				t.Fatalf("incorrect evidence strength: %v", findings)
			}
			if strings.Contains(findings[0].Detail, `"process_boundary"`) || strings.Contains(findings[0].Detail, `"network"`) {
				t.Fatalf("a process which never ran acquired execution metadata: %s", findings[0].Detail)
			}
			if mode == "denied-command" {
				if !strings.Contains(findings[0].Detail, "tool permission: deny") {
					t.Fatalf("command did not report policy denial: %s", findings[0].Detail)
				}
				entries, err := os.ReadDir(root)
				if err != nil || len(entries) != 0 {
					t.Fatalf("denied command materialized a copy: %v %v", entries, err)
				}
			} else if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("verification recreated unavailable scratch storage: %v", err)
			}
			if err := r.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
