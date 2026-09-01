package checker

import (
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
)

func TestPostcheckPromptUsesFrozenEvidenceWithoutWorkspaceInspection(t *testing.T) {
	input := Input{
		Phase: "postcheck",
		Intent: contract.IntentDraft{
			Goal: "normalize labels",
			Requirements: []contract.IntentRequirement{
				{ID: "req-1", Description: "the command accepts --label and prints the normalized label"},
			},
		},
		Acceptance: contract.AcceptanceBundle{BehaviorCases: []contract.BehaviorCase{{
			ID: "behavior-1", Kind: "example", RequirementIDs: []string{"req-1"},
			Given: "punctuated input", When: "normalize_label runs", Then: "separators collapse",
		}}},
		CanonicalDiff: "diff --git a/string_tools.py b/string_tools.py",
		TestOutput:    "2 passed",
	}
	prompt := BuildPrompt(input)
	for _, required := range []string{"Confirmed requirements:", "req-1: the command accepts --label", "Frozen acceptance criteria:", "behavior behavior-1", "Canonical diff:", "2 passed", "Do not call tools or inspect workspace files", "must not redefine or narrow"} {
		if !strings.Contains(prompt, required) {
			t.Fatalf("postcheck prompt missing %q:\n%s", required, prompt)
		}
	}
}

func TestCheckerInputHasNoWorkerTranscriptField(t *testing.T) {
	typ := reflect.TypeOf(Input{})
	for i := 0; i < typ.NumField(); i++ {
		name := strings.ToLower(typ.Field(i).Name)
		if strings.Contains(name, "worker") || strings.Contains(name, "transcript") || strings.Contains(name, "reasoning") {
			t.Fatalf("checker input leaks worker context through %q", typ.Field(i).Name)
		}
	}
}

func TestValidateInputRequiresIndependentSessionAndFrozenProgram(t *testing.T) {
	p := contract.NormalizeProgram(contract.Program{Version: contract.Version, ID: "p", State: contract.StateCompiled})
	s := contract.NormalizeScope(contract.ScopeProposal{Version: contract.Version, ID: "s"})
	bundle, err := Freeze(p, s, "hidden")
	if err != nil {
		t.Fatal(err)
	}
	in := Input{CheckerSessionID: "checker", CallID: "call-1", Program: p, Scope: s, Assertions: bundle}
	if err := ValidateInput(in, "worker"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInput(in, "checker"); err == nil {
		t.Fatal("shared worker/checker session was accepted")
	}
	in.Program.Outcome = "changed after freeze"
	if err := ValidateInput(in, "worker"); err == nil {
		t.Fatal("mutated program was accepted")
	}
}

func TestDecisionOnlyRepairsReproducibleFindings(t *testing.T) {
	if Decide(nil) != DecisionPass {
		t.Fatal("empty findings did not pass")
	}
	if Decide([]contract.CheckFinding{{Reproducible: true}}) != DecisionRepair {
		t.Fatal("reproducible finding did not request repair")
	}
	if Decide([]contract.CheckFinding{{Reproducible: false}}) != DecisionHumanReview {
		t.Fatal("non-reproducible finding did not pause for human review")
	}
}

func TestValidateResultBindsCheckerResponseToRequest(t *testing.T) {
	input := Input{CheckerSessionID: "checker-session", CallID: "precheck-1", Phase: "precheck"}
	valid := contract.CheckResult{
		Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID,
		Phase: input.Phase, Verdict: "pass",
	}
	if err := ValidateResult(input, valid, "worker-session"); err != nil {
		t.Fatalf("valid result rejected: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*contract.CheckResult)
	}{
		{"version", func(result *contract.CheckResult) { result.Version = contract.LegacyVersion }},
		{"session", func(result *contract.CheckResult) { result.SessionID = "another-checker" }},
		{"worker-session", func(result *contract.CheckResult) { result.SessionID = "worker-session" }},
		{"call", func(result *contract.CheckResult) { result.CallID = "postcheck-1" }},
		{"phase", func(result *contract.CheckResult) { result.Phase = "postcheck" }},
		{"verdict", func(result *contract.CheckResult) { result.Verdict = "probably" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := valid
			test.mutate(&result)
			if err := ValidateResult(input, result, "worker-session"); err == nil {
				t.Fatalf("mismatched %s was accepted: %+v", test.name, result)
			}
		})
	}
}

func TestFormatAcceptancePreservesFrozenBehaviorCases(t *testing.T) {
	text := formatAcceptance(contract.AcceptanceBundle{
		BehaviorCases: []contract.BehaviorCase{{ID: "edge-empty", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "empty input", When: "normalize", Then: "empty output"}},
		Criteria:      []contract.AcceptanceCriterion{{ID: "assert-1", RequirementIDs: []string{"req-1"}, Kind: "command", Description: "empty input returns empty output", Expected: "pytest exits 0"}},
	}, contract.AssertionBundle{})
	for _, expected := range []string{"edge-empty", "empty input", "empty output", "req-1", "pytest exits 0"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("formatted acceptance omitted %q: %s", expected, text)
		}
	}
}
