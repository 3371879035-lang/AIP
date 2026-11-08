package interaction

import (
	"strings"
	"testing"

	"reasonix/internal/aip/work"
)

func validDraft() *work.ContractDraft {
	return &work.ContractDraft{
		Goal:              "Enable export in the application configuration.",
		ObservableResults: []string{"export is enabled", "the export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
	}
}

func TestValidateAcceptsChatWithoutPersistentContract(t *testing.T) {
	if err := Validate(Result{Disposition: Chat, Message: "A direct answer."}); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestValidateAcceptsRunnableContractWithoutOpenDecision(t *testing.T) {
	if err := Validate(Result{Disposition: Run, Message: "I will carry out the requested change.", Contract: validDraft()}); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestValidateRejectsUnknownOrEmptyDisposition(t *testing.T) {
	for _, disposition := range []Disposition{"", "automatic"} {
		err := Validate(Result{Disposition: disposition, Message: "answer"})
		if err == nil || !strings.Contains(err.Error(), "disposition") {
			t.Fatalf("disposition %q error = %v", disposition, err)
		}
	}
}

func TestValidateChatForbidsPersistentContract(t *testing.T) {
	err := Validate(Result{Disposition: Chat, Message: "answer", Contract: validDraft()})
	if err == nil || !strings.Contains(err.Error(), "chat") {
		t.Fatalf("error = %v, want chat contract rejection", err)
	}
}

func TestValidateRunRequiresContract(t *testing.T) {
	err := Validate(Result{Disposition: Run, Message: "working"})
	if err == nil || !strings.Contains(err.Error(), "run") {
		t.Fatalf("error = %v, want missing run contract", err)
	}
}

func TestValidateRunRejectsUnresolvedDecision(t *testing.T) {
	draft := validDraft()
	draft.UnresolvedDecisions = []string{"Which output directory should be used?"}
	err := Validate(Result{Disposition: Run, Message: "working", Contract: draft})
	if err == nil || !strings.Contains(err.Error(), "unresolved") {
		t.Fatalf("error = %v, want unresolved run rejection", err)
	}
}

func TestValidateClarifyAllowsConfirmationOrOneDecision(t *testing.T) {
	for _, decisions := range [][]string{{"first", "second"}} {
		draft := validDraft()
		draft.UnresolvedDecisions = decisions
		err := Validate(Result{Disposition: Clarify, Message: "I need one decision.", Contract: draft})
		if err == nil || !strings.Contains(err.Error(), "at most one") {
			t.Fatalf("decisions %v error = %v", decisions, err)
		}
	}

	draft := validDraft()
	if err := Validate(Result{Disposition: Clarify, Message: "Please confirm this outcome.", Contract: draft}); err != nil {
		t.Fatalf("confirmation of complete draft: %v", err)
	}
	draft.UnresolvedDecisions = []string{"Which output directory should be used?"}
	if err := Validate(Result{Disposition: Clarify, Message: draft.UnresolvedDecisions[0], Contract: draft}); err != nil {
		t.Fatalf("valid clarify: %v", err)
	}
}

func TestValidateExploreForbidsPersistentContract(t *testing.T) {
	err := Validate(Result{Disposition: Explore, Message: "I will inspect the project read-only.", Contract: validDraft()})
	if err == nil || !strings.Contains(err.Error(), "explore") {
		t.Fatalf("error = %v, want explore contract rejection", err)
	}
}
