package work

import (
	"strings"
	"testing"
)

func TestValidateDraftAcceptsObservableUserMeaning(t *testing.T) {
	draft := ContractDraft{
		Goal:              "Enable export in the application configuration.",
		ObservableResults: []string{"export is enabled", "the export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
		NonGoals:          []string{"do not access the network"},
	}

	if err := ValidateDraft(draft); err != nil {
		t.Fatalf("ValidateDraft: %v", err)
	}
}

func TestValidateDraftRejectsMissingGoal(t *testing.T) {
	err := ValidateDraft(ContractDraft{ObservableResults: []string{"a result exists"}})
	if err == nil || !strings.Contains(err.Error(), "goal") {
		t.Fatalf("error = %v, want missing goal", err)
	}
}

func TestValidateDraftRejectsMissingObservableResult(t *testing.T) {
	err := ValidateDraft(ContractDraft{Goal: "change the configuration"})
	if err == nil || !strings.Contains(err.Error(), "observable") {
		t.Fatalf("error = %v, want missing observable result", err)
	}
}

func TestValidateDraftRejectsBlankListEntries(t *testing.T) {
	draft := ContractDraft{
		Goal:              "change the configuration",
		ObservableResults: []string{"export is enabled", "  "},
	}
	err := ValidateDraft(draft)
	if err == nil || !strings.Contains(err.Error(), "observable_results[1]") {
		t.Fatalf("error = %v, want indexed blank result", err)
	}
}
