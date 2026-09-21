package e2e_test

import (
	"context"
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

func TestAuthorizedExplorationReachesExecutionAsObservations(t *testing.T) {
	source := copyFixture(t)
	if err := os.WriteFile(filepath.Join(source, "notes.txt"), []byte("export-owner-marker: config/app.json"), 0600); err != nil {
		t.Fatal(err)
	}
	parent := testutil.NewMock("parent",
		testutil.Turn{Text: "An unsupported assumption.", ToolCalls: []provider.ToolCall{{ID: "read-notes", Name: "read_file", Arguments: `{"path":"notes.txt"}`}}},
		interactionTurn(`{"disposition":"run","message":"Enable export.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`),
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
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)}); err != nil {
		t.Fatal(err)
	}
	first := worker.Requests()[0]
	if !requestContains(first, "export-owner-marker") || requestContains(first, "An unsupported assumption.") {
		t.Fatal("execution lost the observed file or inherited the assistant's narrative")
	}
}
