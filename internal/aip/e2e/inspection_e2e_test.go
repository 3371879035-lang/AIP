package e2e_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestConcreteInspectionOverridesWorkerDoneWithObservedFailure(t *testing.T) {
	ctx := context.Background()
	source := copyFixture(t)
	store := state.NewStore(t.TempDir())
	wg, ag, og := persistentGovernors(t, ctx, store)
	checker := testutil.NewMock("independent", testutil.Turn{Reasoning: "private-checker-reasoning", ToolCalls: []provider.ToolCall{{ID: "read-config", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}}, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "finding", Name: "aip_submit_inspection", Arguments: `{"findings":[{"id":"export","condition":"export is enabled","status":"fail","explanation":"The observed configuration disables export.","observation_ids":["read-config"]}]}`}}})
	harness, err := outcome.NewInspectionHarness(checker)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{Goal: "enable export", ObservableResults: []string{"export is enabled"}}
	turnHost, err := host.New(host.Dependencies{
		Decider:   fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "Enable export.", Contract: &draft}},
		Engine:    newScriptedEngine(t, engineScript{Content: `{"export":{"enabled":false}}`, WorkerMessage: "worker-private-claim: done, verified"}),
		Diagnoser: rejectingDiagnoser{}, Harness: harness, Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{UserInput: "enable export", Workspace: source, Authority: runScope(source)})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunStatus != work.RunBlocked || receipt.Verification != outcome.Unverified || receipt.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("receipt=%+v", receipt)
	}
	for _, request := range checker.Requests() {
		for _, message := range request.Messages {
			if strings.Contains(message.Content, "worker-private-claim") {
				t.Fatal("worker claim reached checker")
			}
		}
	}
	observed := false
	for _, id := range receipt.EvidenceIDs {
		record, err := store.LoadEvidence(og, wg, receipt.RunID, id)
		if err != nil {
			t.Fatal(err)
		}
		if finding, ok := record.Finding(); ok {
			if strings.Contains(finding.Detail, "private-checker-reasoning") {
				t.Fatal("checker reasoning persisted as evidence")
			}
			observed = strings.Contains(finding.Detail, "enabled") && strings.Contains(finding.Detail, "false") && strings.Contains(finding.Detail, "read-config")
		}
	}
	if !observed {
		t.Fatal("actual inspection output was not persisted")
	}
}
