package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

func TestOpenProfileFileOnlyCustomScopeStopsBeforeCandidateCopy(t *testing.T) {
	source := copyFixture(t)
	path := filepath.Join(source, "allowed.txt")
	if err := os.WriteFile(path, []byte("allowed"), 0600); err != nil {
		t.Fatal(err)
	}
	policy := permission.New("allow", nil, nil, nil)
	scope := authority.Scope{ToolPolicy: &policy, Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete}, ReadFiles: []string{path}, DisclosureFiles: []string{path}}
	model := testutil.NewMock("must-not-execute")
	stateRoot := t.TempDir()
	store := state.NewStore(stateRoot)
	wg, ag, og := work.NewGovernor(), authority.NewGovernor(), outcome.NewGovernor()
	_, err := permissionHost(t, model, store, wg, ag, og).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Process the allowed file.", Workspace: source, Authority: customSelection(scope),
	})
	if err == nil || model.CallCount() != 0 {
		t.Fatalf("exact-file scope reached whole-project execution: %v", err)
	}
	assertDirectoryEmpty(t, stateRoot)
}

func TestOpenProfileParentReadsExternalFileWithoutCreatingRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ordinary-reference.txt")
	if err := os.WriteFile(path, []byte("parent-read-observation"), 0600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("parent-read",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: `{"path":` + quoted(path) + `}`}}},
		interactionTurn(`{"disposition":"explore","message":"The local reference was read."}`),
	)
	stateRoot := t.TempDir()
	receipt, err := newInteractionHost(t, model, stateRoot).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Read the ordinary local reference.", Workspace: copyFixture(t), Authority: authority.Selection{Profile: authority.Protected},
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunID != "" || receipt.Disposition != interaction.Explore {
		t.Fatalf("ordinary read created work state: %+v", receipt)
	}
	assertToolResultContains(t, model, "parent-read-observation")
	assertDirectoryEmpty(t, stateRoot)
}

func TestOpenProfileReadsOrdinaryExternalFileThroughHostAndEngine(t *testing.T) {
	for _, profile := range []authority.Profile{authority.Protected, authority.Auto, authority.FullAccess} {
		t.Run(string(profile), func(t *testing.T) {
			source := copyFixture(t)
			path := filepath.Join(t.TempDir(), "ordinary-notes.txt")
			const sentinel = "unregistered ordinary document read successfully"
			if err := os.WriteFile(path, []byte(sentinel), 0600); err != nil {
				t.Fatal(err)
			}
			model := testutil.NewMock("open-reader",
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "external-read", Name: "read_file", Arguments: `{"path":` + quoted(path) + `}`}}},
				testutil.Turn{Text: "read facts reported"},
			)
			store := state.NewStore(t.TempDir())
			wg, ag, og := work.NewGovernor(), authority.NewGovernor(), outcome.NewGovernor()
			receipt, err := permissionHost(t, model, store, wg, ag, og).HandleTurn(context.Background(), host.TurnRequest{
				UserInput: "Read the local notes.", Workspace: source, Authority: authority.Selection{Profile: profile},
			})
			if err != nil {
				t.Fatal(err)
			}
			assertToolResultContains(t, model, sentinel)
			grant, err := store.LoadAuthority(ag, wg, receipt.RunID)
			if err != nil || !grant.AllowsReadPath(path) || grant.AllowsWritePath(path) {
				t.Fatalf("restored read policy differs from execution: %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != sentinel {
				t.Fatal("ordinary read changed input")
			}
		})
	}
}

func TestOpenProfileOfflineRunsActualLocalCommand(t *testing.T) {
	for _, profile := range []authority.Profile{authority.Auto, authority.FullAccess} {
		t.Run(string(profile), func(t *testing.T) {
			model := testutil.NewMock("offline-shell",
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "local-command", Name: "bash", Arguments: `{"command":"echo aip-local-execution-observed"}`}}},
				testutil.Turn{Text: "local execution reported"},
			)
			store := state.NewStore(t.TempDir())
			wg, ag, og := work.NewGovernor(), authority.NewGovernor(), outcome.NewGovernor()
			receipt, err := permissionHost(t, model, store, wg, ag, og).HandleTurn(context.Background(), host.TurnRequest{
				UserInput: "Run the local check without network access.", Workspace: copyFixture(t), Authority: authority.Selection{Profile: profile},
			})
			if err != nil {
				t.Fatal(err)
			}
			assertToolResultContains(t, model, "aip-local-execution-observed")
			grant, err := store.LoadAuthority(ag, wg, receipt.RunID)
			if err != nil || grant.Allows(authority.SendToNetwork) {
				t.Fatalf("local command enabled network: %v", err)
			}
			observed := false
			for _, id := range receipt.EvidenceIDs {
				record, err := store.LoadEvidence(og, wg, receipt.RunID, id)
				if err != nil {
					t.Fatal(err)
				}
				if fact, ok := record.ExecutionFact(); ok && fact.ProcessBoundary != nil {
					observed = true
					if !sandbox.Available() && (fact.ProcessBoundary.Enforcement != "host" || fact.ProcessBoundary.Network != "uncontrolled") {
						t.Fatal("trusted host command falsely claimed network isolation")
					}
				}
			}
			if !observed {
				t.Fatal("no actual process boundary evidence")
			}
		})
	}
}

func assertToolResultContains(t *testing.T, model *testutil.MockProvider, sentinel string) {
	t.Helper()
	for _, request := range model.Requests() {
		for _, message := range request.Messages {
			if message.Role == provider.RoleTool && strings.Contains(message.Content, sentinel) {
				return
			}
		}
	}
	t.Fatalf("actual tool result did not reach model: %q", sentinel)
}
