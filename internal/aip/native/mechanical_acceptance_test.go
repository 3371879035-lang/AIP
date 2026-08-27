package native

import (
	"context"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/intent"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestDirectMechanicalAcceptanceEligibilityStaysNarrow(t *testing.T) {
	if !directMechanicalAcceptanceEligible(graph.AssuranceA1, true, 0, 1) {
		t.Fatal("exact A1 static command should use mechanical acceptance")
	}
	for _, test := range []struct {
		name        string
		assurance   graph.AssuranceLevel
		staticScope bool
		observed    int
		commands    int
	}{
		{name: "a2", assurance: graph.AssuranceA2, staticScope: true, commands: 1},
		{name: "non-static", assurance: graph.AssuranceA1, commands: 1},
		{name: "observed", assurance: graph.AssuranceA1, staticScope: true, observed: 1, commands: 1},
		{name: "multiple-commands", assurance: graph.AssuranceA1, staticScope: true, commands: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			if directMechanicalAcceptanceEligible(test.assurance, test.staticScope, test.observed, test.commands) {
				t.Fatal("broader work bypassed the independent verifier")
			}
		})
	}
}

func TestDirectMechanicalVerifierFreezesAnExistingFailurePlan(t *testing.T) {
	input := aipruntime.VerifierInput{
		Intent:   contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "replace the named typo"}}},
		Commands: []aipruntime.CommandSpec{{ID: "method-verify-01", Command: "python -c verifier"}},
		Baseline: []aipruntime.CommandResult{{ID: "method-verify-01", ExitCode: 1}},
	}
	result, err := (directMechanicalVerifier{}).Prepare(context.Background(), input)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if result.SessionID != "host-mechanical-verifier" || result.Plan.Mode != contract.VerificationExistingFailure || result.Plan.CommandID != "method-verify-01" {
		t.Fatalf("mechanical verifier result = %#v", result)
	}
	requirements := []contract.Requirement{{ID: "req-001", Description: "replace the named typo"}}
	if err := intent.ValidateAcceptanceDraft(requirements, result.Plan); err != nil {
		t.Fatalf("mechanical plan is not a valid frozen acceptance draft: %v", err)
	}
}

func TestReadOnlyRuntimeMechanicalAcceptanceEligibilityStaysNarrow(t *testing.T) {
	plan := graph.MethodPlan{ReadOnlyRuntime: true}
	scope := contract.ScopeProposal{ReadPaths: []string{"probe.py"}}
	if !readOnlyRuntimeMechanicalAcceptanceEligible(plan, scope, 0, 1) {
		t.Fatal("one exact read-only runtime probe should use mechanical acceptance")
	}
	for _, test := range []struct {
		name     string
		plan     graph.MethodPlan
		scope    contract.ScopeProposal
		observed int
		commands int
	}{
		{name: "not-read-only-runtime", scope: scope, commands: 1},
		{name: "no-read-path", plan: plan, commands: 1},
		{name: "write-path", plan: plan, scope: contract.ScopeProposal{ReadPaths: []string{"probe.py"}, WritePaths: []string{"app.py"}}, commands: 1},
		{name: "create-path", plan: plan, scope: contract.ScopeProposal{ReadPaths: []string{"probe.py"}, CreatePaths: []string{"app.py"}}, commands: 1},
		{name: "runtime-observation", plan: plan, scope: scope, observed: 1, commands: 1},
		{name: "multiple-commands", plan: plan, scope: scope, commands: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			if readOnlyRuntimeMechanicalAcceptanceEligible(test.plan, test.scope, test.observed, test.commands) {
				t.Fatal("broader work bypassed the independent verifier")
			}
		})
	}
}

func TestReadOnlyRuntimeMechanicalVerifierFreezesAGreenRegressionPlan(t *testing.T) {
	input := aipruntime.VerifierInput{
		Intent:   contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "run the existing local probe"}}},
		Commands: []aipruntime.CommandSpec{{ID: "probe", Command: "python probe.py"}},
		Baseline: []aipruntime.CommandResult{{ID: "probe", ExitCode: 0}},
	}
	result, err := (readOnlyRuntimeMechanicalVerifier{}).Prepare(context.Background(), input)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if result.SessionID != "host-read-only-runtime-verifier" || result.Plan.Mode != contract.VerificationRegressionOnly || result.Plan.CommandID != "probe" {
		t.Fatalf("read-only mechanical verifier result = %#v", result)
	}
	requirements := []contract.Requirement{{ID: "req-001", Description: "run the existing local probe"}}
	if err := intent.ValidateAcceptanceDraft(requirements, result.Plan); err != nil {
		t.Fatalf("read-only mechanical plan is not a valid frozen acceptance draft: %v", err)
	}
}
