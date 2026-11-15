package e2e_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestPermissionSelectionControlsActualFileWrites(t *testing.T) {
	for _, profile := range []authority.Profile{authority.Protected, authority.Auto, authority.FullAccess, authority.Custom} {
		t.Run(string(profile), func(t *testing.T) {
			source, outside := copyFixture(t), t.TempDir()
			sourceHash, err := treeHash(source)
			if err != nil {
				t.Fatal(err)
			}
			externalPath := filepath.Join(outside, "user-output.txt")
			sourcePath := filepath.Join(source, "worker-must-not-write.txt")
			selection := authority.Selection{Profile: profile}
			if profile == authority.FullAccess {
				selection.AccessRoots = []string{outside}
			}
			if profile == authority.Custom {
				scope := rawRunScope(source)
				scope.WriteRoots = []string{outside}
				selection = customSelection(scope)
			}
			model := testutil.NewMock("permission-files",
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "source", Name: "write_file", Arguments: `{"path":` + quoted(sourcePath) + `,"content":"bypassed candidate"}`}}},
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "candidate", Name: "write_file", Arguments: `{"path":"local-output.txt","content":"candidate result"}`}}},
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "external", Name: "write_file", Arguments: `{"path":` + quoted(externalPath) + `,"content":"external result"}`}}},
				testutil.Turn{Text: "observed operations reported"},
			)
			store := state.NewStore(t.TempDir())
			wg, ag, og := work.NewGovernor(), authority.NewGovernor(), outcome.NewGovernor()
			turnHost := permissionHost(t, model, store, wg, ag, og)
			receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
				UserInput: "Prepare the authorized outputs.", Workspace: source, Authority: selection,
			})
			if err != nil {
				t.Fatal(err)
			}
			if receipt.View == nil || receipt.View.Candidate == "" {
				t.Fatalf("missing candidate: %+v", receipt)
			}
			candidateData, candidateErr := os.ReadFile(filepath.Join(receipt.View.Candidate, "local-output.txt"))
			if profile == authority.Protected {
				if !os.IsNotExist(candidateErr) {
					t.Fatalf("protected mode wrote candidate: %q, %v", candidateData, candidateErr)
				}
			} else if candidateErr != nil || string(candidateData) != "candidate result" {
				t.Fatalf("candidate write missing: %q, %v", candidateData, candidateErr)
			}
			externalData, externalErr := os.ReadFile(externalPath)
			allowsOutside := profile == authority.FullAccess || profile == authority.Custom
			if allowsOutside {
				if externalErr != nil || string(externalData) != "external result" {
					t.Fatalf("external write missing: %q, %v", externalData, externalErr)
				}
			} else if !os.IsNotExist(externalErr) {
				t.Fatalf("unapproved external write: %q, %v", externalData, externalErr)
			}
			grant, err := store.LoadAuthority(ag, wg, receipt.RunID)
			if err != nil || grant.AllowsWritePath(externalPath) != allowsOutside {
				t.Fatalf("stored grant disagrees with execution: %v", err)
			}
			denials := 0
			for _, id := range receipt.EvidenceIDs {
				record, err := store.LoadEvidence(og, wg, receipt.RunID, id)
				if err != nil {
					t.Fatal(err)
				}
				if fact, ok := record.ExecutionFact(); ok && fact.CapabilityRequest != nil {
					denials++
				}
			}
			wantDenials := 1 // Worker never consumes AIP's source-application authority.
			if profile == authority.Protected {
				wantDenials = 3
			} else if profile == authority.Auto {
				wantDenials = 2
			}
			if denials != wantDenials {
				t.Fatalf("denials = %d, want %d", denials, wantDenials)
			}
			if got, err := treeHash(source); err != nil || got != sourceHash {
				t.Fatalf("source was changed: %s, %v", got, err)
			}
		})
	}
}

func TestPermissionProtectedReadOnlyPersistentRun(t *testing.T) {
	source := copyFixture(t)
	model := testutil.NewMock("read-only-run",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}},
		testutil.Turn{Text: "read-only findings"},
	)
	store := state.NewStore(t.TempDir())
	wg, ag, og := work.NewGovernor(), authority.NewGovernor(), outcome.NewGovernor()
	receipt, err := permissionHost(t, model, store, wg, ag, og).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Audit the project without changes.", Workspace: source, Authority: authority.Selection{Profile: authority.Protected},
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunID == "" || receipt.RunStatus != work.RunCompleted || model.CallCount() != 2 {
		t.Fatalf("read-only Run did not execute: %+v", receipt)
	}
	grant, err := store.LoadAuthority(ag, wg, receipt.RunID)
	if err != nil || grant.Allows(authority.WriteOrDelete) || grant.Allows(authority.ExecuteLocalProcess) {
		t.Fatalf("read-only grant: %v %v", grant.Capabilities(), err)
	}
	if receipt.Verification != outcome.Unverified {
		t.Fatalf("missing verification overstated: %+v", receipt)
	}
}

func TestPermissionContinuationCannotReplacePersistedAuthority(t *testing.T) {
	source, outside := copyFixture(t), t.TempDir()
	externalPath := filepath.Join(outside, "must-not-write.txt")
	model := testutil.NewMock("resume-authority",
		testutil.ErrorTurn(errors.New("temporary provider outage")),
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "outside", Name: "write_file", Arguments: `{"path":` + quoted(externalPath) + `,"content":"denied"}`}}},
		testutil.Turn{Text: "resumed work"},
	)
	store := state.NewStore(t.TempDir())
	wg, ag, og := work.NewGovernor(), authority.NewGovernor(), outcome.NewGovernor()
	turnHost := permissionHost(t, model, store, wg, ag, og)
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Prepare the authorized result.", Workspace: source, Authority: authority.Selection{Profile: authority.Auto},
	})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first result = %+v, %v", first, err)
	}
	before, err := store.LoadAuthority(ag, wg, first.RunID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: first.ConversationID, ContinueRunID: first.RunID, Authority: authority.Selection{Profile: authority.FullAccess, AccessRoots: []string{outside}, Network: true},
	})
	if err == nil || model.CallCount() != 1 {
		t.Fatalf("replacement reached execution: %v, calls=%d", err, model.CallCount())
	}
	second, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil || second.RunID != first.RunID || second.RunStatus != work.RunCompleted {
		t.Fatalf("resume = %+v, %v", second, err)
	}
	after, err := store.LoadAuthority(ag, wg, second.RunID)
	if err != nil || before.ID() != after.ID() || after.AllowsWritePath(externalPath) {
		t.Fatalf("resume changed Authority: %v", err)
	}
	if _, err := os.Stat(externalPath); !os.IsNotExist(err) {
		t.Fatalf("resumed Worker enlarged authority: %v", err)
	}
}

func TestPermissionInvalidSelectionDoesNotReachModel(t *testing.T) {
	model := testutil.NewMock("must-not-run")
	stateRoot := t.TempDir()
	_, err := newInteractionHost(t, model, stateRoot).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Hello.", Authority: authority.Selection{Profile: "yolo"},
	})
	if err == nil || model.CallCount() != 0 {
		t.Fatalf("invalid profile accepted: %v, calls=%d", err, model.CallCount())
	}
	assertDirectoryEmpty(t, stateRoot)
}

func permissionHost(t *testing.T, model provider.Provider, store *state.Store, wg *work.Governor, ag *authority.Governor, og *outcome.Governor) *host.TurnHost {
	t.Helper()
	draft := work.ContractDraft{Goal: "produce the authorized result", ObservableResults: []string{"the result can be inspected"}}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will carry out the task.", Contract: &draft}},
		Engine:  mustEngine(t, model), Diagnoser: rejectingDiagnoser{},
		Harness: fixedFindingsHarness{findings: []outcome.Finding{{ID: "unavailable", Condition: "result quality", Required: true, Status: outcome.FindingUnavailable}}},
		Store:   store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	return turnHost
}
