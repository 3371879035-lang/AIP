package e2e_test

import (
	"context"
	"errors"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
)

func TestFailedCorrectionCannotStartWorkFromOldConfirmation(t *testing.T) {
	for _, failure := range []struct {
		name string
		turn testutil.Turn
	}{
		{"format", interactionTurn(`{"disposition":`)},
		{"semantics", interactionTurn(`{"disposition":"run","message":"invalid proposal"}`)},
		{"connection", testutil.ErrorTurn(errors.New("connection lost"))},
	} {
		t.Run(failure.name, func(t *testing.T) {
			model := testutil.NewMock("correction", interactionTurn(`{"disposition":"clarify","message":"Replace the original?","task_contract":{"goal":"Replace the original report.","observable_results":["The original report changes."]}}`), failure.turn)
			root := t.TempDir()
			turnHost := newInteractionHost(t, model, root)
			request := host.TurnRequest{UserInput: "Prepare a report.", Workspace: t.TempDir()}
			first, err := turnHost.HandleTurn(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			request.UserInput = "Make a separate report; leave the original unchanged."
			request.InReplyToTurnID = first.TurnID
			if receipt, err := turnHost.HandleTurn(context.Background(), request); err == nil || receipt.RunID != "" {
				t.Fatalf("failed correction created work: %+v %v", receipt, err)
			}
			request.UserInput, request.ConfirmUnderstandingID = "Yes", first.UnderstandingID
			receipt, err := turnHost.HandleTurn(context.Background(), request)
			if !errors.Is(err, interaction.ErrInteractionSemantics) || receipt.RunID != "" || receipt.AttemptID != "" || receipt.DeliveryID != "" {
				t.Fatalf("obsolete understanding admitted: %+v %v", receipt, err)
			}
			if model.CallCount() != 2 {
				t.Fatalf("obsolete confirmation called the model: %d", model.CallCount())
			}
			assertDirectoryEmpty(t, root)
		})
	}
}
