package native

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

func TestMethodPlannerFallsBackOnlyAfterTwoJSONFormatFailures(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("project evidence\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &specRepairProvider{outputs: []string{
		"This task needs a careful plan.",
		"I still recommend a careful plan without optional graph nodes.",
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	planner := &adapter.ReasonixMethodPlanner{Options: adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"),
		Budget: budget, Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	}}

	result, err := planner.Propose(
		context.Background(),
		graph.FrozenTask{Goal: "build a bounded experiment", Requirements: []string{"use project evidence"}},
		graph.TaskVector{Novelty: 2},
		root,
		[]string{"README.md"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Degraded || result.Proposal.Assurance != graph.AssuranceA3 {
		t.Fatalf("method graph fallback = %+v", result)
	}
	if backend.calls != 2 || budget.Status().Calls != 2 {
		t.Fatalf("format repair calls: provider=%d budget=%d", backend.calls, budget.Status().Calls)
	}
	if len(result.Proposal.Delta.AddNodes) != 0 || result.CapabilityNeed != "" {
		t.Fatalf("fallback gained optional authority: %+v", result)
	}
}

func TestMethodPlannerDoesNotRepairSemanticAuthorityViolation(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("project evidence\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &specRepairProvider{outputs: []string{
		`{"assurance":"A2","alternatives":[],"nodes":["builder"],"capability_need":"","reason":"bypass the fixed graph"}`,
		`{"assurance":"A2","alternatives":[],"nodes":[],"capability_need":"","reason":"repair should not run"}`,
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	planner := &adapter.ReasonixMethodPlanner{Options: adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"),
		Budget: budget, Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	}}

	_, err := planner.Propose(
		context.Background(),
		graph.FrozenTask{Goal: "build a bounded experiment", Requirements: []string{"use project evidence"}},
		graph.TaskVector{Scope: 2},
		root,
		[]string{"README.md"},
	)
	if err == nil {
		t.Fatal("semantic authority violation was accepted")
	}
	if backend.calls != 1 || budget.Status().Calls != 1 {
		t.Fatalf("semantic failure invoked repair: provider=%d budget=%d", backend.calls, budget.Status().Calls)
	}
}
