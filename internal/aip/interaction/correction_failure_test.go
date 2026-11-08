package interaction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/provider"
)

func TestNewInputInvalidatesOldConfirmationEvenWhenInterpretationFails(t *testing.T) {
	for _, failure := range []struct {
		name string
		turn testutil.Turn
	}{
		{"format", submitTurn(`{"disposition":`)},
		{"meaning", submitTurn(`{"disposition":"run","message":"unvalidated-proposal"}`)},
		{"connection", testutil.ErrorTurn(errors.New("connection lost"))},
		{"ordinary answer", testutil.Turn{Text: "Let us discuss the correction."}},
	} {
		for _, restart := range []bool{false, true} {
			for _, correlated := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/restart-%t/reply-%t", failure.name, restart, correlated), func(t *testing.T) {
					root := t.TempDir()
					model := testutil.NewMock("interpretation", submitTurn(`{"disposition":"clarify","message":"Replace the original?","task_contract":{"goal":"Replace the original report.","observable_results":["The original report changes."]}}`), failure.turn)
					d, err := NewPersistentProviderDecider(model, root)
					if err != nil {
						t.Fatal(err)
					}
					r := interactionRequest("Prepare a report.")
					r.RequestID = "initial"
					first, err := d.Decide(context.Background(), r)
					if err != nil {
						t.Fatal(err)
					}
					r.RequestID, r.TurnID = "correction", "correction-turn"
					r.UserInput = "latest-correction: make a separate report, leave the original unchanged"
					if correlated {
						r.InReplyToTurnID = first.TurnID
					}
					_, err = d.Decide(context.Background(), r)
					if (err == nil) != (failure.name == "ordinary answer") {
						t.Fatalf("unexpected correction result: %v", err)
					}
					if restart {
						d, err = NewPersistentProviderDecider(model, root)
						if err != nil {
							t.Fatal(err)
						}
					}
					confirm := r
					confirm.RequestID, confirm.TurnID, confirm.UserInput = "stale-confirm", "confirm-turn", "Yes"
					confirm.InReplyToTurnID, confirm.ConfirmUnderstandingID = first.TurnID, first.UnderstandingID
					if result, err := d.Decide(context.Background(), confirm); !errors.Is(err, ErrInteractionSemantics) {
						t.Fatalf("old interpretation was still executable after new input: %+v, %v", result, err)
					}
					if model.CallCount() != 2 {
						t.Fatal("stale confirmation called the model")
					}
					reader := testutil.NewMock("continue", testutil.Turn{Text: "I will retain the original."})
					d, err = NewPersistentProviderDecider(reader, root)
					if err != nil {
						t.Fatal(err)
					}
					r.RequestID, r.TurnID, r.UserInput, r.InReplyToTurnID = "next", "next-turn", "Continue discussing.", ""
					if _, err := d.Decide(context.Background(), r); err != nil {
						t.Fatal(err)
					}
					found := false
					for _, message := range reader.Requests()[0].Messages {
						found = found || message.Role == provider.RoleUser && strings.Contains(message.Content, "latest-correction")
						if strings.Contains(message.Content, "unvalidated-proposal") {
							t.Fatal("invalid model proposal was retained")
						}
					}
					if !found {
						t.Fatal("user correction disappeared after model failure")
					}
				})
			}
		}
	}
}

func TestFailedCorrectionCanBeRetriedWithoutRevivingOldConfirmation(t *testing.T) {
	root := t.TempDir()
	model := testutil.NewMock("initial", submitTurn(`{"disposition":"clarify","message":"Replace the original?","task_contract":{"goal":"Replace the original report.","observable_results":["The original report changes."]}}`), testutil.ErrorTurn(errors.New("offline")))
	d, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	r := interactionRequest("Prepare a report.")
	r.RequestID = "initial"
	first, err := d.Decide(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	r.RequestID, r.TurnID, r.InReplyToTurnID = "correction", "correct-turn", first.TurnID
	r.UserInput = "Create a separate report instead."
	if _, err := d.Decide(context.Background(), r); err == nil {
		t.Fatal("expected interruption")
	}
	model = testutil.NewMock("retry", submitTurn(`{"disposition":"clarify","message":"Create a separate report?","task_contract":{"goal":"Create a separate report.","observable_results":["A new report exists."],"constraints":["Preserve the original."]}}`))
	d, err = NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	revised, err := d.Decide(context.Background(), r)
	if err != nil || revised.UnderstandingID == first.UnderstandingID {
		t.Fatalf("correction retry failed: %+v %v", revised, err)
	}
	replayed, err := d.Decide(context.Background(), r)
	if err != nil || replayed.UnderstandingID != revised.UnderstandingID || model.CallCount() != 1 {
		t.Fatalf("committed correction was not replayed: %+v %v", replayed, err)
	}
	r.RequestID, r.TurnID, r.InReplyToTurnID, r.ConfirmUnderstandingID = "confirm", "confirm-turn", revised.TurnID, revised.UnderstandingID
	r.UserInput = "Yes"
	accepted, err := d.Decide(context.Background(), r)
	if err != nil || accepted.Disposition != Run || accepted.Contract.Goal != "Create a separate report." || model.CallCount() != 1 {
		t.Fatalf("revised understanding not accepted: %+v %v", accepted, err)
	}
	r.RequestID, r.TurnID, r.InReplyToTurnID, r.ConfirmUnderstandingID = "late-reply", "late-turn", first.TurnID, ""
	r.UserInput = "Reply to the obsolete question."
	if _, err := d.Decide(context.Background(), r); !errors.Is(err, ErrInteractionSemantics) || model.CallCount() != 1 {
		t.Fatalf("obsolete reply reached the model: %v", err)
	}
}
