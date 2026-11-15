package e2e_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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
	testDeliveryStateProjection(t, false)
}

func TestBlockedDeliveryKeepsEvidenceAcrossQueryApplyCancelAndRestart(t *testing.T) {
	testDeliveryStateProjection(t, true)
}

func TestReverificationPreservesDelivery(t *testing.T) {
	for _, result := range []string{"pass", "verified", "fail", "cancel"} {
		t.Run(result, func(t *testing.T) { testDeliveryStateProjection(t, true, result) })
	}
}

func testDeliveryStateProjection(t *testing.T, blocked bool, retry ...string) {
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
	var harness outcome.Harness = newAppConfigHarness(t, source)
	if blocked {
		harness = &outageHarness{}
	}
	if len(retry) != 0 {
		harness = &deliveryRetryHarness{result: retry[0]}
	}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{
			Disposition: interaction.Run, Message: "I will update the configuration.", Contract: &draft,
		}},
		Engine:    newScriptedEngine(t, engineScript{WorkerMessage: "candidate prepared"}),
		Diagnoser: rejectingDiagnoser{}, Harness: harness,
		Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
		ApplyManager: applyManager, CandidateRoot: candidateRoot,
		Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{
		ConversationID: "conversation-apply", UserInput: "Enable export.", Workspace: source,
		Authority: customSelection(authority.Scope{
			Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
			ReadRoots:    []string{source}, DisclosureRoots: []string{source}, WriteRoots: []string{source},
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	queried, err := turnHost.InspectRun(receipt.ConversationID, receipt.RunID)
	if err != nil || queried.AcceptanceID != receipt.AcceptanceID ||
		!reflect.DeepEqual(queried.EvidenceIDs, receipt.EvidenceIDs) || !reflect.DeepEqual(queried.View, receipt.View) {
		t.Fatalf("query changed published outcome: initial=%+v queried=%+v err=%v", receipt, queried, err)
	}
	before, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) == correctConfig || receipt.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("Worker changed source or skipped candidate Delivery: receipt=%+v", receipt)
	}

	for _, unauthorized := range []string{"", "another-conversation"} {
		if _, err := turnHost.ApplyDelivery(ctx, unauthorized, receipt.RunID, receipt.DeliveryID); err == nil {
			t.Fatalf("application accepted unauthorized conversation %q", unauthorized)
		}
		if _, err := turnHost.CancelRun(ctx, unauthorized, receipt.RunID, "unauthorized cancellation"); err == nil {
			t.Fatalf("cancellation accepted unauthorized conversation %q", unauthorized)
		}
	}
	applied, err := turnHost.ApplyDelivery(ctx, receipt.ConversationID, receipt.RunID, receipt.DeliveryID)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Delivery != outcome.Delivered {
		t.Fatalf("application receipt = %+v", applied)
	}
	queried, err = turnHost.InspectRun(receipt.ConversationID, receipt.RunID)
	if err != nil || !reflect.DeepEqual(applied, queried) {
		t.Fatalf("application receipt differs from fresh inspection: applied=%+v queried=%+v err=%v", applied, queried, err)
	}
	after, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil || string(after) != correctConfig {
		t.Fatalf("source Delivery = %q, %v", after, err)
	}
	if len(retry) != 0 {
		// A later verification must not reapply a candidate over the user's edits.
		if err := os.WriteFile(filepath.Join(source, "config", "app.json"), []byte("user changes after delivery\n"), 0600); err != nil {
			t.Fatal(err)
		}
		retryCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		harness.(*deliveryRetryHarness).cancel = cancel
		second, err := turnHost.HandleTurn(retryCtx, host.TurnRequest{ConversationID: receipt.ConversationID, ContinueRunID: receipt.RunID})
		if err != nil {
			t.Fatal(err)
		}
		if second.DeliveryID != receipt.DeliveryID || second.Delivery != outcome.Delivered || second.AttemptID != receipt.AttemptID {
			t.Fatalf("reverification replaced delivered work: first=%+v second=%+v", receipt, second)
		}
		if second.AcceptanceID == receipt.AcceptanceID || reflect.DeepEqual(second.EvidenceIDs, receipt.EvidenceIDs) {
			t.Fatalf("reverification did not publish a new assessment: %+v", second)
		}
		wantStatus, wantStrength := work.RunBlocked, outcome.Unverified
		if retry[0] == "pass" {
			wantStatus, wantStrength = work.RunCompleted, outcome.PartiallyVerified
		} else if retry[0] == "verified" {
			wantStatus, wantStrength = work.RunCompleted, outcome.Verified
		}
		if second.RunStatus != wantStatus || second.Verification != wantStrength {
			t.Fatalf("reverification outcome = %+v", second)
		}
		if retry[0] == "verified" && len(second.View.Limits) != 0 {
			t.Fatalf("old verification limits survived new assessment: %+v", second.View)
		}
		delivery, err := store.LoadDelivery(og, wg, receipt.RunID, receipt.DeliveryID)
		if err != nil || delivery.AcceptanceID() != receipt.AcceptanceID {
			t.Fatalf("reverification rewrote the historical delivery assessment: %+v %v", delivery, err)
		}
		reapplied, err := turnHost.ApplyDelivery(ctx, receipt.ConversationID, receipt.RunID, receipt.DeliveryID)
		if err != nil {
			t.Fatal(err)
		}
		queried, err := turnHost.InspectRun(receipt.ConversationID, receipt.RunID)
		if err != nil || !reflect.DeepEqual(reapplied, queried) {
			t.Fatalf("reapplication receipt differs from fresh inspection: reapplied=%+v queried=%+v err=%v", reapplied, queried, err)
		}
		if contents, err := os.ReadFile(filepath.Join(source, "config", "app.json")); err != nil || string(contents) != "user changes after delivery\n" {
			t.Fatalf("reverification/repeated application overwrote user changes: %q %v", contents, err)
		}
		current, err := store.LoadRun(wg, receipt.RunID)
		if err != nil || len(current.DeliveryRecordIDs()) != 1 || len(current.AttemptIDs()) != 1 {
			t.Fatalf("reverification duplicated work: %+v %v", current, err)
		}
		receipt.AcceptanceID, receipt.EvidenceIDs = second.AcceptanceID, second.EvidenceIDs
		blocked = wantStatus == work.RunBlocked
	}
	if blocked {
		cancelled, err := turnHost.CancelRun(ctx, receipt.ConversationID, receipt.RunID, "stop further work")
		if err != nil || cancelled.RunStatus != work.RunCancelled || cancelled.Delivery != outcome.Delivered ||
			cancelled.DeliveryID != applied.DeliveryID || cancelled.AcceptanceID != receipt.AcceptanceID ||
			cancelled.AttemptID != receipt.AttemptID || !reflect.DeepEqual(cancelled.EvidenceIDs, receipt.EvidenceIDs) {
			t.Fatalf("cancellation erased existing work: %+v, %v", cancelled, err)
		}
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
	if restored.AcceptanceID != receipt.AcceptanceID || !reflect.DeepEqual(restored.EvidenceIDs, receipt.EvidenceIDs) {
		t.Fatalf("restart erased verification evidence: %+v", restored)
	}
	if blocked && restored.RunStatus != work.RunCancelled {
		t.Fatalf("restart lost explicit cancellation: %+v", restored)
	}
}

type deliveryRetryHarness struct {
	calls  int
	result string
	cancel context.CancelFunc
}

func (h *deliveryRetryHarness) Verify(_ context.Context, request outcome.VerifyRequest) ([]outcome.Finding, error) {
	h.calls++
	if h.calls == 1 {
		return nil, context.DeadlineExceeded
	}
	if h.result == "cancel" {
		h.cancel()
		return nil, context.Canceled
	}
	if h.result == "verified" {
		draft := request.Contract.Draft()
		var findings []outcome.Finding
		for index, condition := range append(draft.ObservableResults, draft.Constraints...) {
			findings = append(findings, outcome.Finding{ID: fmt.Sprintf("check-%d", index), Condition: condition, Required: true, Status: outcome.FindingPass})
		}
		return findings, nil
	}
	status := outcome.FindingPass
	if h.result == "fail" {
		status = outcome.FindingFail
	}
	return []outcome.Finding{{ID: "export-check", Condition: "export is enabled", Required: true, Status: status}}, nil
}
