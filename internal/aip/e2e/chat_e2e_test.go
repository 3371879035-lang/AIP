package e2e_test

import (
	"context"
	"errors"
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
	"reasonix/internal/provider"
)

type unusedHarness struct{}

func (unusedHarness) Verify(context.Context, outcome.VerifyRequest) ([]outcome.Finding, error) {
	panic("chat or invalid interaction invoked Harness")
}

func interactionTurn(arguments string) testutil.Turn {
	return testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "submit-1", Name: "aip_submit_turn", Arguments: arguments,
	}}}
}

func newInteractionHost(t *testing.T, model provider.Provider, stateRoot string) *host.TurnHost {
	t.Helper()
	turnHost, err := host.New(host.Dependencies{
		Decider: interaction.NewProviderDecider(model), Engine: mustEngine(t, testutil.NewMock("unused-execution")), Diagnoser: rejectingDiagnoser{}, Harness: unusedHarness{},
		Store: state.NewStore(stateRoot), WorkGovernor: work.NewGovernor(),
		AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcome.NewGovernor(),
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	return turnHost
}

func assertDirectoryEmpty(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if (entry.Name() != ".conversation-leases" && entry.Name() != ".request-leases") || !entry.IsDir() {
			t.Fatalf("state root contains %d entries: %v", len(entries), entries)
		}
		children, readErr := os.ReadDir(filepath.Join(path, entry.Name()))
		if readErr != nil || len(children) != 0 {
			t.Fatalf("lease directory %q is not empty: %v", entry.Name(), children)
		}
	}
}

func TestScenarioE_ChatCreatesNoPersistentWork(t *testing.T) {
	model := testutil.NewMock("interaction", interactionTurn(`{
		"disposition":"chat",
		"message":"A direct AIP answer."
	}`))
	stateRoot := t.TempDir()
	receipt, err := newInteractionHost(t, model, stateRoot).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Explain this function.", Workspace: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d, want 1", model.CallCount())
	}
	if receipt.Disposition != interaction.Chat || receipt.Message != "A direct AIP answer." {
		t.Fatalf("receipt = %+v", receipt)
	}
	if receipt.RunID != "" || receipt.AttemptID != "" || len(receipt.EvidenceIDs) != 0 ||
		receipt.AcceptanceID != "" || receipt.DeliveryID != "" {
		t.Fatalf("chat created persistent identifiers: %+v", receipt)
	}
	assertDirectoryEmpty(t, stateRoot)
}

func TestScenarioF_MissingDispositionStopsWithoutFallback(t *testing.T) {
	model := testutil.NewMock("interaction", interactionTurn(`{"message":"ambiguous envelope"}`))
	stateRoot := t.TempDir()
	receipt, err := newInteractionHost(t, model, stateRoot).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Hello.", Workspace: t.TempDir(),
	})
	if !errors.Is(err, interaction.ErrInteractionFormat) {
		t.Fatalf("error = %v, want ErrInteractionFormat", err)
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d, want exactly 1", model.CallCount())
	}
	if strings.TrimSpace(receipt.Message) == "" || len(receipt.Message) > 100 {
		t.Fatalf("visible error is not concise: %q", receipt.Message)
	}
	if receipt.RunID != "" || receipt.AttemptID != "" || len(receipt.EvidenceIDs) != 0 {
		t.Fatalf("invalid interaction created work: %+v", receipt)
	}
	assertDirectoryEmpty(t, stateRoot)
}
