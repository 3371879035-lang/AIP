package native

import (
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/runtime"
)

func TestCheckerModeForUsesMechanicalSkipOnlyForFullyMechanicalWork(t *testing.T) {
	tests := []struct {
		name      string
		assurance graph.AssuranceLevel
		plan      contract.AcceptancePlan
		want      runtime.CheckerMode
	}{
		{name: "a0", assurance: graph.AssuranceA0, want: runtime.CheckerModeMechanicalSkip},
		{name: "a1 command", assurance: graph.AssuranceA1, plan: contract.AcceptancePlan{Mode: contract.VerificationGeneratedFailure}, want: runtime.CheckerModeMechanicalSkip},
		{
			name:      "a1 broad command acceptance",
			assurance: graph.AssuranceA1,
			plan: contract.AcceptancePlan{
				Mode: contract.VerificationGeneratedFailure,
				Cases: []contract.BehaviorCase{
					{ID: "positive"},
					{ID: "boundary-1"},
					{ID: "boundary-2"},
					{ID: "negative"},
				},
			},
			want: runtime.CheckerModeFreshContext,
		},
		{
			name:      "a1 merged cases still cover broad requirements",
			assurance: graph.AssuranceA1,
			plan: contract.AcceptancePlan{
				Mode: contract.VerificationGeneratedFailure,
				Cases: []contract.BehaviorCase{
					{ID: "positive", RequirementIDs: []string{"req-001", "req-003"}},
					{ID: "regression", RequirementIDs: []string{"req-002", "req-003"}},
					{ID: "boundary", RequirementIDs: []string{"req-004"}},
				},
			},
			want: runtime.CheckerModeFreshContext,
		},
		{name: "a1 interaction", assurance: graph.AssuranceA1, plan: contract.AcceptancePlan{Mode: contract.VerificationGeneratedFailure, InteractionCases: []contract.InteractionCase{{ID: "ui"}}}, want: runtime.CheckerModeFreshContext},
		{name: "a2", assurance: graph.AssuranceA2, plan: contract.AcceptancePlan{Mode: contract.VerificationGeneratedFailure}, want: runtime.CheckerModeFreshContext},
		{name: "a1 manual", assurance: graph.AssuranceA1, plan: contract.AcceptancePlan{Mode: contract.VerificationManual}, want: runtime.CheckerModeFreshContext},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := checkerModeFor(test.assurance, test.plan); got != test.want {
				t.Fatalf("checkerModeFor()=%q want %q", got, test.want)
			}
		})
	}
}
