package native

import (
	"os"
	"path/filepath"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
)

var runSnapshotArtifactCandidates = []string{
	"pre-reflection.json", "research-trigger.json", "research-context.json", "meaning-frame.json", "spec-check-result.json",
	"method-graph-proposal.json", "method-alternatives.json", "method-graph-meta-check.json",
	"acceptance-plan.json", "program-compile-manifest.json", "execution-projection.json",
	"execution-projection-manifest.json", "worker-task-view.json", "worker-run-manifest.json",
	"post-reflection.json", "forecast-outcome.json", "capability-record.json", "empirical-capability.json",
	"repository-index.json", "verification-commands.json", "source-snapshot.json", "delivery-receipt.json",
}

func (c *Coordinator) writeRunSnapshot(store *aipruntime.SessionStore, budget *adapter.BudgetMeter, delivery contract.DeliveryDecision) error {
	status := c.Status()
	status.Budget = budget.Status()
	if status.Budget.Limit.Currency == "USD" {
		status.BudgetUSD = status.Budget.Limit.Amount
		status.SpentUSD = status.Budget.Spent.Amount
	} else {
		status.BudgetUSD = 0
		status.SpentUSD = 0
	}
	refs := make([]string, 0, len(runSnapshotArtifactCandidates))
	for _, name := range runSnapshotArtifactCandidates {
		if info, err := os.Stat(filepath.Join(store.Dir, name)); err == nil && info.Mode().IsRegular() {
			refs = append(refs, name)
		}
	}
	_, err := store.WriteJSON("run-snapshot.json", contract.AIPRunSnapshot{
		Version: contract.Version, Status: status, IdeaBriefRef: "idea-brief.json",
		IntentRef: "intent-draft.json", ScopeRef: "scope-proposal.json",
		AcceptanceRef: "acceptance-bundle.json", ProgramRef: "canonical-program.json",
		ExecutionRef: "execution-result.json", ArtifactRefs: refs,
		Budget: status.Budget, Delivery: delivery,
	})
	return err
}
