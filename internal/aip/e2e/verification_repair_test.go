package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestFailedAcceptanceContinuesImplementationInSameRun(t *testing.T) {
	wrong := `{"name":"sample","export":{"enabled":false,"directory":"wrong"},"retention_days":14}`
	worker := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "wrong", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(wrong) + `}`}}},
		testutil.Turn{Text: "done"},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "repaired"},
	)
	result := runWorkerOwnershipScenario(t, mustEngine(t, worker))
	first := result.receipt
	if first.RunStatus != work.RunBlocked {
		t.Fatalf("first = %+v", first)
	}
	second, err := result.host.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil {
		t.Fatal(err)
	}
	if second.RunID != first.RunID || second.AttemptID == first.AttemptID || second.RunStatus != work.RunCompleted || second.Verification != outcome.Verified {
		t.Fatalf("verification failure did not resume implementation: %+v", second)
	}
	if worker.CallCount() != 4 || !requestContains(worker.Requests()[2], "export is enabled") || !requestContains(worker.Requests()[2], "failed") {
		t.Fatal("repair did not receive failed acceptance conditions")
	}
	if second.DeliveryID == first.DeliveryID {
		t.Fatal("new candidate reused stale delivery")
	}
	if second.View.Report != "repaired" || first.View.Report != "done" {
		t.Fatal("repair result did not use the current attempt's explanation")
	}
	old, err := result.store.LoadDelivery(result.outcomeGovernor, result.workGovernor, first.RunID, first.DeliveryID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(old.CandidatePath(), "config/app.json"))
	if err != nil || string(data) != wrong {
		t.Fatalf("old evidence candidate changed: %s %v", data, err)
	}
}

func TestRepairInspectionDoesNotAttributeOldAssessmentToNewAttempt(t *testing.T) {
	worker := testutil.NewMock("worker", testutil.Turn{Text: "done"}, testutil.ErrorTurn(errors.New("repair interrupted")))
	result := runWorkerOwnershipScenario(t, mustEngine(t, worker))
	first := result.receipt
	second, err := result.host.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil {
		t.Fatal(err)
	}
	view, err := result.host.InspectRun(first.ConversationID, first.RunID)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(view)
	var fields map[string]any
	_ = json.Unmarshal(data, &fields)
	if view.AttemptID != second.AttemptID || view.AcceptanceID != "" || fields["outcome_attempt_id"] != first.AttemptID || len(view.View.Limits) != 0 {
		t.Fatalf("old assessment mislabeled as current repair: %s", data)
	}
	if view.View.Report != "" {
		t.Fatal("old work explanation mislabeled as current repair")
	}
}

func TestAcceptanceDiagnosisReceivesObservedFailureNotOnlyConditionName(t *testing.T) {
	write := testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "broken", Name: "write_file", Arguments: `{"path":"config/app.json","content":"{"}`}}}
	worker := testutil.NewMock("worker", write, testutil.Turn{Text: "done"}, write, testutil.Turn{Text: "done again"}, testutil.Turn{Text: "The result still needs repair."})
	model := testutil.NewMock("diagnosis", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "diagnose", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"no-change","explanation":"Inspect the parser failure first.","next_step":"Review the observed failure."}`}}})
	diagnoser, err := diagnosis.NewProviderDiagnoser(model)
	if err != nil {
		t.Fatal(err)
	}
	result := runWorkerOwnershipScenario(t, mustEngine(t, worker), diagnoser)
	for i := 0; i < 2; i++ {
		_, err = result.host.HandleTurn(context.Background(), host.TurnRequest{ConversationID: result.receipt.ConversationID, ContinueRunID: result.receipt.RunID})
		if err != nil {
			t.Fatal(err)
		}
	}
	if model.CallCount() != 1 || !requestContains(model.Requests()[0], "unexpected end of JSON input") || worker.CallCount() != 5 || !requestContains(worker.Requests()[4], "Inspect the parser failure first.") {
		t.Fatal("diagnosis lost the actual finding or did not inform the worker")
	}
	view, err := result.host.InspectRun(result.receipt.ConversationID, result.receipt.RunID)
	if err != nil || view.RunStatus != work.RunBlocked || view.Verification == outcome.Verified {
		t.Fatalf("diagnostic advice overrode failed verification: %+v %v", view, err)
	}
}

func TestTwoFailedAcceptancesRequireDiagnosisBeforeThirdImplementation(t *testing.T) {
	worker := testutil.NewMock("worker", testutil.Turn{Text: "done"}, testutil.Turn{Text: "done again"}, testutil.Turn{Text: "blind third try"})
	result := runWorkerOwnershipScenario(t, mustEngine(t, worker))
	first := result.receipt
	second, err := result.host.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil || second.AttemptID == first.AttemptID {
		t.Fatalf("first repair: %+v %v", second, err)
	}
	_, err = result.host.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err == nil || worker.CallCount() != 2 {
		t.Fatalf("third implementation bypassed rejecting diagnoser: calls=%d err=%v", worker.CallCount(), err)
	}
}

func TestSemanticRepairAdviceRetainsAssessedCandidateOnActualInterruption(t *testing.T) {
	worker := testutil.NewMock("worker", testutil.Turn{Text: "first candidate"}, testutil.Turn{Text: "second candidate"}, testutil.ErrorTurn(errors.New("connection interrupted after diagnosis")))
	model := testutil.NewMock("diagnosis", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "diagnose", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"semantic","explanation":"The intended result needs clarification.","next_step":"Clarify the intended outcome."}`}}})
	diagnoser, err := diagnosis.NewProviderDiagnoser(model)
	if err != nil {
		t.Fatal(err)
	}
	result := runWorkerOwnershipScenario(t, mustEngine(t, worker), diagnoser)
	request := host.TurnRequest{ConversationID: result.receipt.ConversationID, ContinueRunID: result.receipt.RunID}
	second, err := result.host.HandleTurn(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if second.Delivery != outcome.DeliveryCandidate || second.AcceptanceID == "" || second.View.Report != "second candidate" {
		t.Fatalf("missing assessed candidate before diagnosis: %+v", second)
	}
	before, err := result.store.LoadDelivery(result.outcomeGovernor, result.workGovernor, second.RunID, second.DeliveryID)
	if err != nil {
		t.Fatal(err)
	}
	paused, err := result.host.HandleTurn(context.Background(), request)
	if err != nil || paused.RunStatus != work.RunBlocked || paused.RunID != second.RunID || paused.AttemptID == second.AttemptID || worker.CallCount() != 3 || model.CallCount() != 1 || !requestContains(worker.Requests()[2], "The intended result needs clarification.") {
		t.Fatalf("diagnosis vetoed work or erased actual interruption: %+v %v", paused, err)
	}
	for i := 0; i < 2; i++ {
		inspected, err := result.host.InspectRun(request.ConversationID, request.ContinueRunID)
		if err != nil {
			t.Fatal(err)
		}
		if worker.CallCount() != 3 || model.CallCount() != 1 {
			t.Fatal("inspection reran work or diagnosis")
		}
		if paused.Delivery != inspected.Delivery || paused.DeliveryID != second.DeliveryID || paused.OutcomeAttemptID != second.AttemptID || paused.Verification != second.Verification || !reflect.DeepEqual(paused.EvidenceIDs, inspected.EvidenceIDs) {
			t.Fatalf("semantic pause replaced authoritative outcome: paused=%+v inspected=%+v", paused, inspected)
		}
		if !reflect.DeepEqual(paused.View, inspected.View) || paused.Message != inspected.Message {
			t.Fatalf("inspection lost the persisted semantic pause: %+v vs %+v", paused.View, inspected.View)
		}
	}
	after, err := result.store.LoadDelivery(result.outcomeGovernor, result.workGovernor, second.RunID, second.DeliveryID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("diagnosis rewrote assessed candidate: %+v %v", after, err)
	}
}
