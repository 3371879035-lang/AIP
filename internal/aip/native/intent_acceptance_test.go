package native

import (
	"slices"
	"testing"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestAcceptanceCoversEveryFrozenVerificationCommand(t *testing.T) {
	draft := contract.IntentDraft{
		ID: "intent-multi-command", Goal: "Run a bounded experiment.",
		ObservableOutcomes: []string{"Tests and smoke both complete."},
		Requirements: []contract.IntentRequirement{{
			ID: "req-run-tests-and-smoke", Description: "Run unit tests and the bounded smoke.",
		}},
	}
	proposal := contract.ScopeProposal{
		ID: "scope-multi-command", CommandIDs: []string{"bootstrap-unittest", "bootstrap-smoke"},
	}
	commands := []aipruntime.CommandSpec{
		{ID: "bootstrap-unittest", Command: "python -m unittest"},
		{ID: "bootstrap-smoke", Command: "python experiments/demo/run_platform_smoke.py"},
	}
	bundle, err := acceptanceFromIntent(draft, proposal, commands)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, criterion := range bundle.Criteria {
		got = append(got, criterion.CommandID)
	}
	if !slices.Equal(got, []string{"bootstrap-unittest", "bootstrap-smoke"}) {
		t.Fatalf("acceptance command coverage = %#v", got)
	}
}
