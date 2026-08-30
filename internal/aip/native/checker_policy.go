package native

import (
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/runtime"
)

// checkerModeFor keeps a fresh-context review for semantic, interactive,
// broad-acceptance, or higher-assurance work. A compact command-only A0/A1
// acceptance has already been mechanically exercised by Harness, so the Host
// records a skip instead of paying for a ceremonial second model judgment.
func checkerModeFor(assurance graph.AssuranceLevel, plan contract.AcceptancePlan) runtime.CheckerMode {
	if assurance == graph.AssuranceA0 {
		return runtime.CheckerModeMechanicalSkip
	}
	if assurance == graph.AssuranceA1 && plan.Mode != contract.VerificationManual && len(plan.InteractionCases) == 0 && len(plan.ObservationPlans) == 0 {
		if required, _ := requiresAcceptanceCritic(assurance, plan); !required {
			return runtime.CheckerModeMechanicalSkip
		}
	}
	return runtime.CheckerModeFreshContext
}
