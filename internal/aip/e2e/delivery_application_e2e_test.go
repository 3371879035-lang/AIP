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
)

func TestAIPAppliesAuthenticatedDeliveryAndRestoresDeliveredState(t *testing.T) {
	ctx := context.Background()
	source := copyFixture(t)
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	applyManager, err := outcome.NewApplyManager(stateRoot, store)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{
		Goal:              "enable export in the application configuration",
		ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
	}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{
			Disposition: interaction.Run, Message: "I will update the configuration.", Contract: &draft,
		}},
		Engine:    newScriptedEngine(t, engineScript{WorkerMessage: "candidate prepared"}),
		Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source),
		Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
		ApplyManager: applyManager, CandidateRoot: candidateRoot,
		Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{
		ConversationID: "conversation-apply", UserInput: "Enable export.", Workspace: source,
		Authority: authority.Selection{Profile: authority.Auto},
	})
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) == correctConfig || receipt.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("Worker changed source or skipped candidate Delivery: receipt=%+v", receipt)
	}

	applied, err := turnHost.ApplyDelivery(ctx, receipt.ConversationID, receipt.RunID, receipt.DeliveryID)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Delivery != outcome.Delivered {
		t.Fatalf("application receipt = %+v", applied)
	}
	after, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil || string(after) != correctConfig {
		t.Fatalf("source Delivery = %q, %v", after, err)
	}

	restartedStore := state.NewStore(stateRoot)
	restartedWG, restartedAG, restartedOG := persistentGovernors(t, ctx, restartedStore)
	restartedApply, err := outcome.NewApplyManager(stateRoot, restartedStore)
	if err != nil {
		t.Fatal(err)
	}
	restartedHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Chat, Message: "unused"}},
		Engine:  mustEngine(t, testutil.NewMock("unused")), Diagnoser: rejectingDiagnoser{},
		Harness: newAppConfigHarness(t, source), Store: restartedStore,
		WorkGovernor: restartedWG, AuthorityGovernor: restartedAG, OutcomeGovernor: restartedOG,
		ApplyManager: restartedApply, CandidateRoot: candidateRoot,
		Clock: &sequenceClock{next: time.Unix(200, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := restartedHost.InspectRun(receipt.ConversationID, receipt.RunID)
	if err != nil || restored.Delivery != outcome.Delivered || restored.DeliveryID != receipt.DeliveryID {
		t.Fatalf("restored Delivery = %+v, %v", restored, err)
	}
}
