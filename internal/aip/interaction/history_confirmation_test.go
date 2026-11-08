package interaction

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"reasonix/internal/agent/testutil"
)

func TestHistoryProjectsCurrentConfirmationAfterCorrectionAndRestart(t *testing.T) {
	root := t.TempDir()
	model := testutil.NewMock("confirmation",
		submitTurn(`{"disposition":"clarify","message":"Replace the original?","task_contract":{"goal":"Replace the original report.","observable_results":["The original report changes."]}}`),
		testutil.ErrorTurn(errors.New("connection lost")),
		submitTurn(`{"disposition":"clarify","message":"Create a separate report?","task_contract":{"goal":"Create a separate report.","observable_results":["A new report exists."],"constraints":["Preserve the original."]}}`),
	)
	d, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	request := interactionRequest("Prepare a report.")
	request.RequestID = "initial"
	first, err := d.Decide(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want []bool) {
		t.Helper()
		items, err := d.History(request.ConversationID)
		if err != nil || len(items) != len(want) {
			t.Fatalf("history=%+v, error=%v", items, err)
		}
		for i, item := range items {
			if item.ConfirmedUnderstanding != (item.RequestID == "confirm") {
				t.Fatalf("history item %d confused a generated ID with user confirmation", i)
			}
			encoded, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			var projected struct {
				PendingUnderstanding bool `json:"pending_understanding"`
			}
			if err := json.Unmarshal(encoded, &projected); err != nil {
				t.Fatal(err)
			}
			if projected.PendingUnderstanding != want[i] {
				t.Fatalf("history item %d pending=%t, want %t", i, projected.PendingUnderstanding, want[i])
			}
		}
		if items[0].UnderstandingID != first.UnderstandingID || items[0].Contract.Goal != first.Contract.Goal {
			t.Fatal("projection erased the historical interpretation")
		}
	}
	check([]bool{true})
	request.RequestID, request.TurnID, request.InReplyToTurnID = "correction", "correction-turn", first.TurnID
	request.UserInput = "Create a separate report; preserve the original."
	if _, err := d.Decide(context.Background(), request); err == nil {
		t.Fatal("expected connection failure")
	}
	check([]bool{false})
	d, err = NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	check([]bool{false})
	revised, err := d.Decide(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	check([]bool{false, true})
	request.RequestID, request.TurnID, request.UserInput = "confirm", "confirm-turn", "Yes"
	request.InReplyToTurnID, request.ConfirmUnderstandingID = revised.TurnID, revised.UnderstandingID
	if _, err := d.Decide(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	check([]bool{false, false, false})
	d, err = NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	check([]bool{false, false, false})
	if model.CallCount() != 3 {
		t.Fatal("history or confirmation made extra model calls")
	}
}
