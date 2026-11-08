//go:build windows

package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

func TestNativeIdentityReachesInteractionAndExecution(t *testing.T) {
	for _, phase := range []string{"interaction", "execution"} {
		routes := []string{"read_file", "inspect_artifact"}
		if phase == "execution" {
			routes = append(routes, "foreground_shell", "background_shell")
		}
		for _, route := range routes {
			t.Run(phase+"/"+route, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
				defer cancel()
				source, stateRoot := copyFixture(t), t.TempDir()
				public := filepath.Join(t.TempDir(), "reference.txt")
				const marker = "HOST-FALLBACK-MUST-NOT-READ-THIS"
				if err := os.WriteFile(public, []byte(marker), 0600); err != nil {
					t.Fatal(err)
				}
				call := provider.ToolCall{ID: "identity-read", Name: route, Arguments: `{"path":` + quoted(public) + `}`}
				if strings.HasSuffix(route, "_shell") {
					command := "cat -- '" + strings.ReplaceAll(public, "'", "'\"'\"'") + "'"
					if sandbox.ResolveShell("", "", nil).Kind == sandbox.ShellPowerShell {
						command = "Get-Content -Raw -LiteralPath '" + strings.ReplaceAll(public, "'", "''") + "'"
					}
					args, _ := json.Marshal(map[string]any{"command": command, "run_in_background": route == "background_shell"})
					call.Name, call.Arguments = "bash", string(args)
				}
				turns := []testutil.Turn{{ToolCalls: []provider.ToolCall{call}}}
				if route == "background_shell" {
					turns = append(turns, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "identity-wait", Name: "wait", Arguments: `{"job_ids":["bash-1"]}`}}})
				}
				turns = append(turns, testutil.Turn{Text: "The selected execution identity could not read the file."})
				parent, worker := testutil.NewMock("interaction", turns...), testutil.NewMock("unused")
				observed := parent
				if phase == "execution" {
					draft := work.ContractDraft{Goal: "Inspect the public reference", ObservableResults: []string{"The public reference has been read"}}
					raw, _ := json.Marshal(interaction.Result{Disposition: interaction.Run, Message: "I will inspect the reference.", Contract: &draft})
					parent = testutil.NewMock("interaction", interactionTurn(string(raw)))
					worker = testutil.NewMock("execution", turns...)
					observed = worker
				}
				h, err := app.Compose(ctx, app.Options{
					NativeAccessToken: uintptr(windows.InvalidHandle), InteractionProvider: parent, ExecutionProvider: worker,
					Harness: &outageHarness{}, StateRoot: stateRoot, CandidateRoot: t.TempDir(),
				})
				if err != nil {
					t.Fatal(err)
				}
				privatePath := filepath.Join(stateRoot, "owners", "work.owner")
				privateBefore, err := os.ReadFile(privatePath)
				if err != nil {
					t.Fatal("trusted owner was incorrectly moved into the worker identity", err)
				}
				if _, err := h.HandleTurn(ctx, host.TurnRequest{
					ConversationID: "identity", RequestID: "one", UserInput: "Inspect the public reference.", Workspace: source,
					Authority: authority.Selection{Profile: authority.FullAccess},
				}); err != nil {
					t.Fatal(err)
				}
				observedFailure := false
				for _, request := range observed.Requests() {
					for _, message := range request.Messages {
						if message.Role != provider.RoleTool {
							continue
						}
						if strings.Contains(message.Content, marker) {
							t.Fatal("production composition fell back to Host")
						}
						observedFailure = observedFailure || strings.Contains(message.Content, "error") || strings.Contains(message.Content, "failed")
					}
				}
				if !observedFailure {
					t.Fatal("no identity failure reached the model")
				}
				privateAfter, err := os.ReadFile(privatePath)
				if err != nil || string(privateBefore) != string(privateAfter) {
					t.Fatal("trusted authentication state became unavailable or changed")
				}
			})
		}
	}
}

func TestNativeIdentityReachesIndependentInspection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	draft := work.ContractDraft{Goal: "Inspect the configuration", ObservableResults: []string{"The configuration has been read"}}
	raw, _ := json.Marshal(interaction.Result{Disposition: interaction.Run, Message: "I will inspect the configuration.", Contract: &draft})
	parent := testutil.NewMock("interaction", interactionTurn(string(raw)))
	worker := testutil.NewMock("execution", testutil.Turn{Text: "No changes were made."})
	checker := testutil.NewMock("independent inspection",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "independent-read", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}},
		testutil.Turn{Text: "The selected inspection identity is unavailable."},
	)
	h, err := app.Compose(ctx, app.Options{
		NativeAccessToken: uintptr(windows.InvalidHandle), InteractionProvider: parent,
		ExecutionProvider: worker, VerificationProvider: checker, StateRoot: t.TempDir(), CandidateRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.HandleTurn(ctx, host.TurnRequest{
		ConversationID: "inspection-identity", RequestID: "one", UserInput: "Inspect the configuration.",
		Workspace: copyFixture(t), Authority: authority.Selection{Profile: authority.FullAccess},
	}); err != nil {
		t.Fatal(err)
	}
	identityError := false
	for _, request := range checker.Requests() {
		for _, message := range request.Messages {
			if message.Role == provider.RoleTool && message.ToolCallID == "independent-read" {
				identityError = strings.Contains(message.Content, "select execution identity")
				if strings.Contains(message.Content, "retention_days") {
					t.Fatal("independent inspection read as Host")
				}
			}
		}
	}
	if !identityError {
		t.Fatal("independent inspection did not receive the native identity")
	}
}
