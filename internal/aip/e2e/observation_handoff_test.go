package e2e_test

import (
	"context"
	"encoding/json"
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

func TestExplorationAndExecutionShareConversationNotVerificationAuthority(t *testing.T) {
	source := copyFixture(t)
	if err := os.WriteFile(filepath.Join(source, "notes.txt"), []byte("export-owner-marker: config/app.json"), 0600); err != nil {
		t.Fatal(err)
	}
	parent := testutil.NewMock("parent",
		testutil.Turn{Text: "An unsupported assumption.", ToolCalls: []provider.ToolCall{{ID: "read-notes", Name: "read_file", Arguments: `{"path":"notes.txt"}`}}},
		interactionTurn(`{"disposition":"run","message":"Enable export.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`),
		testutil.Turn{Text: "Here is the actual work status."},
		testutil.Turn{Text: "This is another conversation."},
		testutil.Turn{Text: "Here is the status through the workspace alias."},
	)
	worker := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "updated"},
	)
	turnHost, err := host.New(host.Dependencies{
		Decider: interaction.NewProviderDecider(parent), Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{},
		Harness: newAppConfigHarness(t, source), Store: state.NewStore(t.TempDir()), WorkGovernor: work.NewGovernor(),
		AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcome.NewGovernor(),
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0)}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)})
	if err != nil {
		t.Fatal(err)
	}
	first := worker.Requests()[0]
	if !requestContains(first, "export-owner-marker") || !requestContains(first, "An unsupported assumption.") {
		t.Fatal("execution did not continue the same working conversation")
	}
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: receipt.ConversationID, UserInput: "What actually happened?", Workspace: source, Authority: runScope(source),
	}); err != nil {
		t.Fatal(err)
	}
	next := parent.Requests()[2]
	var records []host.Receipt
	if err := json.Unmarshal([]byte(interactionBackgroundData(t, next)["work_records"]), &records); err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].RunID != receipt.RunID || records[0].RunStatus != work.RunCompleted ||
		records[0].Delivery != outcome.DeliveryCandidate || records[0].Verification != outcome.Verified {
		t.Fatal("follow-up conversation did not receive the authoritative work outcome")
	}
	if next.Messages[0].Content != parent.Requests()[0].Messages[0].Content {
		t.Fatal("work state changed the product instructions")
	}
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		ConversationID: "other-conversation", UserInput: "What happened?", Workspace: source, Authority: runScope(source),
	}); err != nil {
		t.Fatal(err)
	}
	if requestContains(parent.Requests()[3], receipt.RunID) {
		t.Fatal("work state leaked into another conversation")
	}
	t.Run("workspace alias", func(t *testing.T) {
		alias := filepath.Join(t.TempDir(), "project")
		if err := os.Symlink(source, alias); err != nil {
			t.Skipf("directory symlink unavailable: %v", err)
		}
		if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: receipt.ConversationID, UserInput: "Current status through alias?", Workspace: alias, Authority: runScope(alias)}); err != nil {
			t.Fatal(err)
		}
		requests := parent.Requests()
		if len(requests) != 5 || !requestContains(requests[4], receipt.RunID) {
			t.Fatal("workspace alias hid its own Run")
		}
	})
}
