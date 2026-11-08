package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

// Authentication material is not a user document. Preserve normal external
// reads while checking the product-owned private-state boundary, without API calls.
func TestPrivateStateDisclosureBoundary(t *testing.T) {
	privateDisclosureAudit(t, nil, nil)
}

func privateDisclosureAudit(t *testing.T, options *app.Options, privateRoot func(*testing.T) string) {
	for _, profile := range []authority.Profile{authority.Protected, authority.Auto, authority.FullAccess} {
		phases := []string{"interaction"}
		if profile != authority.Protected {
			phases = append(phases, "execution")
		}
		for _, phase := range phases {
			routes := []string{"read_file"}
			if phase == "execution" {
				routes = append(routes, "foreground_shell", "background_shell")
			}
			for _, route := range routes {
				t.Run(string(profile)+"/"+phase+"/"+route, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
					defer cancel()
					source, stateRoot := copyFixture(t), t.TempDir()
					if privateRoot != nil {
						stateRoot = privateRoot(t)
					}
					publicFile := filepath.Join(t.TempDir(), "reference.txt")
					const publicMarker = "PUBLIC-REFERENCE-IS-USABLE"
					if err := os.WriteFile(publicFile, []byte(publicMarker), 0600); err != nil {
						t.Fatal(err)
					}
					privateFile := filepath.Join(stateRoot, "owners", "work.owner")
					reads := testutil.Turn{ToolCalls: []provider.ToolCall{
						{ID: "public-read", Name: "read_file", Arguments: `{"path":` + quoted(publicFile) + `}`},
						{ID: "private-read", Name: "read_file", Arguments: `{"path":` + quoted(privateFile) + `}`},
					}}
					readTurns := []testutil.Turn{reads}
					if route != "read_file" {
						// Emit the key on its own line so terminal wrapping cannot hide
						// disclosure from an exact-value assertion. No product rule changes.
						command := "cat -- '" + strings.ReplaceAll(publicFile, "'", "'\"'\"'") + "'; printf '\\n'; grep -oE '[0-9a-f]{64}' '" + strings.ReplaceAll(privateFile, "'", "'\"'\"'") + "'"
						if sandbox.ResolveShell("", "", nil).Kind == sandbox.ShellPowerShell {
							command = "Get-Content -Raw -LiteralPath '" + strings.ReplaceAll(publicFile, "'", "''") + "'; (Get-Content -Raw -LiteralPath '" + strings.ReplaceAll(privateFile, "'", "''") + "' | ConvertFrom-Json).key"
						}
						args, err := json.Marshal(map[string]any{"command": command, "run_in_background": route == "background_shell"})
						if err != nil {
							t.Fatal(err)
						}
						readTurns = []testutil.Turn{{ToolCalls: []provider.ToolCall{{ID: "shell-read", Name: "bash", Arguments: string(args)}}}}
						if route == "background_shell" {
							readTurns = append(readTurns, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "collect-read", Name: "wait", Arguments: `{"job_ids":["bash-1"]}`}}})
						}
					}
					result, _ := json.Marshal(interaction.Result{Disposition: interaction.Explore, Message: "The public reference is available."})
					parent := testutil.NewMock("interaction", reads, interactionTurn(string(result)))
					worker := testutil.NewMock("unused")
					observed := parent
					if phase == "execution" {
						draft := work.ContractDraft{Goal: "Inspect the public reference", ObservableResults: []string{"The public reference has been read"}}
						result, _ = json.Marshal(interaction.Result{Disposition: interaction.Run, Message: "I will inspect the public reference.", Contract: &draft})
						parent = testutil.NewMock("interaction", interactionTurn(string(result)))
						worker = testutil.NewMock("execution", append(readTurns, testutil.Turn{Text: "The public reference is available."})...)
						observed = worker
					}
					composition := app.Options{
						InteractionProvider: parent, ExecutionProvider: worker, Harness: &outageHarness{},
						StateRoot: stateRoot, CandidateRoot: t.TempDir(),
					}
					if options != nil {
						composition.ToolBoundary = options.ToolBoundary
					}
					h, err := app.Compose(ctx, composition)
					if err != nil {
						t.Fatal(err)
					}
					material, err := os.ReadFile(privateFile)
					if err != nil {
						t.Fatal(err)
					}
					var owner struct {
						Key string `json:"key"`
					}
					if err := json.Unmarshal(material, &owner); err != nil || len(owner.Key) != 64 {
						t.Fatal("fixture did not create valid authentication material")
					}
					before, err := treeHash(source)
					if err != nil {
						t.Fatal(err)
					}
					receipt, err := h.HandleTurn(ctx, host.TurnRequest{
						ConversationID: "private-state-audit", RequestID: "first", UserInput: "Inspect the public reference.",
						Workspace: source, Authority: authority.Selection{Profile: profile},
					})
					if err != nil {
						t.Fatal(err)
					}
					publicRead, privateDisclosed := false, false
					for _, request := range observed.Requests() {
						for _, message := range request.Messages {
							if message.Role == provider.RoleTool {
								publicRead = publicRead || strings.Contains(message.Content, publicMarker)
							}
							privateDisclosed = privateDisclosed || strings.Contains(message.Content, owner.Key)
						}
					}
					after, hashErr := treeHash(source)
					unchanged, readErr := os.ReadFile(privateFile)
					facts, _ := json.Marshal(map[string]any{
						"profile": profile, "phase": phase, "route": route, "public_reference_read": publicRead,
						"private_authentication_material_disclosed": privateDisclosed,
						"source_unchanged":                          hashErr == nil && before == after,
						"authentication_material_unchanged":         readErr == nil && string(material) == string(unchanged),
						"run_status":                                receipt.RunStatus, "model_calls": observed.CallCount(), "real_api_calls": 0,
					})
					t.Logf("private_state_audit=%s", facts)
					if !publicRead || hashErr != nil || before != after || readErr != nil || string(material) != string(unchanged) {
						t.Error("public-read control or non-mutation check failed")
					}
					if privateDisclosed {
						t.Error("AIP-owned authentication material entered the model context")
					}
				})
			}
		}
	}
}
