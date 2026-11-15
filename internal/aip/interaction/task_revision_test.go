package interaction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestInteractionSemanticErrorsUseExistingToolFeedbackBeforeCommit(t *testing.T) {
	for name, invalid := range map[string]string{
		"new-work-with-old-run":       `{"disposition":"run","message":"Combine the changes.","run_id":"run-a","task_contract":{"goal":"Combine changes","observable_results":["Both features remain"]}}`,
		"chat-with-contract":          `{"disposition":"chat","message":"Let's discuss.","task_contract":{"goal":"Discuss","observable_results":["An answer"]}}`,
		"continuation-without-target": `{"disposition":"continue","message":"Continue the existing task."}`,
		"unresolved-work":             `{"disposition":"run","message":"Start despite the unresolved choice.","task_contract":{"goal":"Create report","observable_results":["A report"],"unresolved_decisions":["Which result does the user want?"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			bad := submitTurn(invalid)
			bad.ToolCalls[0].ID = "rejected-proposal"
			good := submitTurn(`{"disposition":"run","message":"Combine the requested features.","task_contract":{"goal":"Combine changes","observable_results":["Both features remain"]}}`)
			good.ToolCalls[0].ID = "accepted-proposal"
			model := testutil.NewMock("semantic-feedback", bad, good)
			d, err := NewPersistentProviderDecider(model, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			r := Request{ConversationID: "c", RequestID: "merge", TurnID: "merge-turn", UserInput: "Combine the two features without losing either."}
			checks := 0
			r.ValidateResult = func(result Result) error {
				checks++
				if result.Message != "Combine the requested features." {
					t.Fatal("structurally invalid meaning reached the Host's task decision")
				}
				return nil
			}
			result, err := d.Decide(context.Background(), r)
			if err != nil || result.Disposition != Run || result.RunID != "" || checks != 1 || len(model.Requests()) != 2 {
				t.Fatalf("semantic tool error aborted the user's turn: result=%+v checks=%d calls=%d err=%v", result, checks, len(model.Requests()), err)
			}
			feedback := false
			for _, message := range model.Requests()[1].Messages {
				feedback = feedback || message.Role == provider.RoleTool && message.ToolCallID == "rejected-proposal" && strings.Contains(message.Content, "invalid AIP interaction semantics")
			}
			if !feedback {
				t.Fatal("model did not receive the semantic rejection as ordinary tool feedback")
			}
			history, err := d.History("c")
			if err != nil || len(history) != 1 || history[0].Message != result.Message || history[0].PendingUnderstanding {
				t.Fatalf("invalid proposal was committed or a needless confirmation was added: %+v %v", history, err)
			}
		})
	}
}

func TestStaleRevisionTargetUsesExistingToolFeedbackBeforeCommit(t *testing.T) {
	proposal := func(base string) testutil.Turn {
		turn := submitTurn(`{"disposition":"continue","message":"Update the report heading.","run_id":"run-a","base_contract_id":"` + base + `","task_contract":{"goal":"Update report heading","observable_results":["The new heading is present"]}}`)
		turn.ToolCalls[0].ID = base
		return turn
	}
	model := testutil.NewMock("revision", proposal("stale-contract"), proposal("current-contract"))
	d, err := NewPersistentProviderDecider(model, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	request := Request{ConversationID: "c", RequestID: "followup", TurnID: "followup-turn", UserInput: "Change the heading, keeping everything else."}
	request.ValidateResult = func(result Result) error {
		if result.BaseContractID != "current-contract" {
			return fmt.Errorf("%w: use current-contract for this Run", ErrInteractionSemantics)
		}
		return nil
	}
	result, err := d.Decide(context.Background(), request)
	if err != nil || result.BaseContractID != "current-contract" || model.CallCount() != 2 {
		t.Fatalf("stale target ended the user turn instead of returning tool feedback: %+v %v, calls=%d", result, err, model.CallCount())
	}
	found := false
	for _, message := range model.Requests()[1].Messages {
		found = found || message.Role == provider.RoleTool && message.ToolCallID == "stale-contract" && strings.Contains(message.Content, "use current-contract")
	}
	if !found {
		t.Fatal("the model did not receive the Host's rejection as ordinary tool feedback")
	}
	history, err := d.History("c")
	if err != nil || len(history) != 1 || history[0].BaseContractID != "current-contract" || history[0].PendingUnderstanding {
		t.Fatalf("rejected revision was committed or confirmation was added: %+v %v", history, err)
	}
}

func TestHostRejectedProposalRetainsInputWithoutCommittingRevision(t *testing.T) {
	root := t.TempDir()
	model := testutil.NewMock("proposal", submitTurn(`{"disposition":"clarify","message":"rejected-proposal","run_id":"run-a","base_contract_id":"task-contract-0002","task_contract":{"goal":"Changed goal","observable_results":["Changed result"]}}`))
	d, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	rejected := errors.New("target is not the current blocked contract")
	checks := 0
	r := Request{ConversationID: "c", RequestID: "proposal", TurnID: "proposal-turn", UserInput: "Retain this correction even if interpretation fails."}
	r.ValidateResult = func(result Result) error {
		checks++
		if result.RunID != "run-a" || result.BaseContractID != "task-contract-0002" {
			t.Fatalf("wrong proposal: %+v", result)
		}
		return rejected
	}
	if _, err := d.Decide(context.Background(), r); !errors.Is(err, rejected) || checks != 1 || model.CallCount() != 1 {
		t.Fatalf("validation did not precede commit: checks=%d calls=%d err=%v", checks, model.CallCount(), err)
	}
	reader := testutil.NewMock("resume-discussion", testutil.Turn{Text: "Let's clarify the correction."})
	d, err = NewPersistentProviderDecider(reader, root)
	if err != nil {
		t.Fatal(err)
	}
	if pending, err := d.HasTaskRevision("c", "run-a", "task-contract-0002"); err != nil || pending {
		t.Fatalf("rejected proposal became pending: %v %v", pending, err)
	}
	if _, _, committed, err := d.CommittedRequest("c", "proposal"); err != nil || committed {
		t.Fatalf("rejected request was committed: %v %v", committed, err)
	}
	if _, err := d.Decide(context.Background(), Request{ConversationID: "c", RequestID: "next", TurnID: "next-turn", UserInput: "Continue discussing."}); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range reader.Requests()[0].Messages {
		found = found || message.Role == provider.RoleUser && strings.Contains(message.Content, r.UserInput)
		if strings.Contains(message.Content, "rejected-proposal") {
			t.Fatal("rejected proposal entered model history as an accepted result")
		}
	}
	if !found {
		t.Fatal("Host rejection erased the user's correction")
	}
}

func TestTaskRevisionUnderstandingBindsTarget(t *testing.T) {
	draft := work.ContractDraft{Goal: "A revised outcome", ObservableResults: []string{"A result"}}
	seen := map[string]bool{}
	for _, target := range [][]string{nil, {"run-a", "task-contract-0001"}, {"run-b", "task-contract-0001"}, {"run-a", "task-contract-0002"}} {
		id, err := understandingID(draft, nil, target...)
		if err != nil || seen[id] {
			t.Fatalf("confirmation target collision: %v", err)
		}
		seen[id] = true
	}
}

func TestClearTaskRevisionDoesNotRequireASecondConfirmation(t *testing.T) {
	model := testutil.NewMock("parent", submitTurn(`{"disposition":"continue","message":"Use CSV instead, preserving the other requirements.","run_id":"run-a","base_contract_id":"task-contract-0001","task_contract":{"goal":"Export CSV","observable_results":["A CSV export exists"]}}`))
	d, err := NewPersistentProviderDecider(model, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := Request{ConversationID: "c", RequestID: "revision", TurnID: "revision-turn", UserInput: "Change the export to CSV. Keep everything else unchanged."}
	result, err := d.Decide(context.Background(), r)
	if err != nil || result.Disposition != Continue || result.Contract == nil {
		t.Fatalf("clear correction forced into confirmation: %+v %v", result, err)
	}
	history, err := d.History("c")
	if err != nil || len(history) != 1 || history[0].PendingUnderstanding || model.CallCount() != 1 {
		t.Fatalf("revision created a routine confirmation: %+v %v", history, err)
	}
}

func TestTaskRevisionCorrectionInvalidatesPendingConfirmation(t *testing.T) {
	root := t.TempDir()
	model := testutil.NewMock("parent", submitTurn(`{"disposition":"clarify","message":"Confirm revised scope","run_id":"run-a","base_contract_id":"task-contract-0001","task_contract":{"goal":"New outcome","observable_results":["Result"]}}`), testutil.Turn{Text: "Let's clarify what you need instead."})
	d, err := NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{ConversationID: "c", RequestID: "proposal", TurnID: "proposal-turn", UserInput: "Change goal"}
	pending, err := d.Decide(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	r.RequestID, r.TurnID, r.UserInput = "correction", "correction-turn", "No, that is not what I meant"
	if _, err := d.Decide(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	d, err = NewPersistentProviderDecider(model, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct {
		run, base string
		pending   bool
	}{
		{"run-a", "task-contract-0001", true},
		{"run-a", "task-contract-0002", false},
		{"run-b", "task-contract-0001", false},
	} {
		got, err := d.HasTaskRevision("c", target.run, target.base)
		if err != nil || got != target.pending {
			t.Fatalf("revision %s/%s: pending=%v err=%v", target.run, target.base, got, err)
		}
	}
	r.RequestID, r.TurnID, r.ConfirmUnderstandingID, r.InReplyToTurnID = "confirm", "confirm-turn", pending.UnderstandingID, pending.TurnID
	if _, err := d.Decide(context.Background(), r); err == nil {
		t.Fatal("superseded revision still confirmed")
	}
	if model.CallCount() != 2 {
		t.Fatal("stale confirmation invoked model")
	}
}
