package native

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/experience"
	"reasonix/internal/aip/feedback"
	"reasonix/internal/aip/graph"
)

type responsibilityArbitration struct {
	L1        graph.ContextArbitrationView    `json:"l1"`
	L2        graph.ContextArbitrationView    `json:"l2"`
	L3        graph.ContextArbitrationView    `json:"l3"`
	L1Receipt graph.ContextArbitrationReceipt `json:"l1_receipt"`
	L2Receipt graph.ContextArbitrationReceipt `json:"l2_receipt"`
	L3Receipt graph.ContextArbitrationReceipt `json:"l3_receipt"`
}

func arbitrateResponsibilities(task graph.FrozenTask, vector graph.TaskVector, assurance graph.AssuranceLevel, method *adapter.MethodGraphResult, review experience.MemoryReview, preferences ...feedback.PreferenceCandidate) (responsibilityArbitration, error) {
	return arbitrateResponsibilitiesWithHistory(task, vector, assurance, method, review, nil, nil, preferences...)
}

// arbitrateResponsibilitiesWithHistory is deliberately separate from the
// compatibility wrapper above. Historical episodes are never inferred from a
// generic MemoryReview; only an explicit Host-validated request may provide
// suggestions here.
func arbitrateResponsibilitiesWithHistory(task graph.FrozenTask, vector graph.TaskVector, assurance graph.AssuranceLevel, method *adapter.MethodGraphResult, review experience.MemoryReview, history []graph.HistoricalExperienceSuggestion, capability *capabilityLeaseResolution, preferences ...feedback.PreferenceCandidate) (responsibilityArbitration, error) {
	taskHash, err := task.Hash()
	if err != nil {
		return responsibilityArbitration{}, err
	}
	revision := task.RevisionHash
	items := responsibilityContextItems(task, vector, assurance, method, review, history, capability, preferences...)
	l1, l1Receipt, err := graph.Arbitrate(graph.ContextRequest{
		Responsibility: graph.ResponsibilityL1, TaskHash: taskHash, RevisionHash: revision, TokenBudget: responsibilityTokenBudget(items, graph.ResponsibilityL1, 420),
		BankDemand: map[graph.ContextBank]int{graph.ContextGoal: 3, graph.ContextConstraint: 3, graph.ContextTaskState: 2, graph.ContextMethod: 2},
	}, items)
	if err != nil {
		return responsibilityArbitration{}, err
	}
	l2, l2Receipt, err := graph.Arbitrate(graph.ContextRequest{
		Responsibility: graph.ResponsibilityL2, TaskHash: taskHash, RevisionHash: revision, TokenBudget: responsibilityTokenBudget(items, graph.ResponsibilityL2, 520),
		BankDemand: map[graph.ContextBank]int{graph.ContextMethod: 3, graph.ContextConstraint: 3, graph.ContextEpisodic: 2, graph.ContextReference: 2},
	}, items)
	if err != nil {
		return responsibilityArbitration{}, err
	}
	l3, l3Receipt, err := graph.Arbitrate(graph.ContextRequest{
		Responsibility: graph.ResponsibilityL3, TaskHash: taskHash, RevisionHash: revision, TokenBudget: responsibilityTokenBudget(items, graph.ResponsibilityL3, 380),
		BankDemand: map[graph.ContextBank]int{graph.ContextTaskState: 3, graph.ContextConstraint: 3, graph.ContextMethod: 3, graph.ContextEpisodic: 2},
	}, items)
	if err != nil {
		return responsibilityArbitration{}, err
	}
	return responsibilityArbitration{L1: l1, L2: l2, L3: l3, L1Receipt: l1Receipt, L2Receipt: l2Receipt, L3Receipt: l3Receipt}, nil
}

// responsibilityTokenBudget is Host policy: protected Goal and Constraint
// records cannot be hidden just because a user supplied a long, valid task.
// The Graph arbiter still controls which optional memories fit after this
// minimum reservation and records the effective budget in its receipt.
func responsibilityTokenBudget(items []graph.ContextItem, role graph.Responsibility, baseline int) int {
	minimum := 0
	for _, item := range items {
		if item.Invalidated || (item.Bank != graph.ContextGoal && item.Bank != graph.ContextConstraint) || !contextVisibleTo(item, role) {
			continue
		}
		projection := strings.TrimSpace(item.Ambient)
		// L1 owns end-to-end direction and L2 owns method selection. They need
		// the complete frozen contract when making recovery decisions; a compact
		// cue is insufficient and caused available platform capabilities to be
		// misclassified as user decisions. L3 receives the full WorkerTaskView at
		// execution time, so its shared-memory projection may remain compact.
		if role == graph.ResponsibilityL1 || role == graph.ResponsibilityL2 {
			projection = strings.TrimSpace(item.Summary)
		}
		if projection == "" {
			projection = strings.TrimSpace(item.Summary)
		}
		minimum += max(1, (len([]rune(projection))+3)/4)
	}
	return max(baseline, minimum)
}

func contextVisibleTo(item graph.ContextItem, role graph.Responsibility) bool {
	for _, visible := range item.VisibleTo {
		if visible == role {
			return true
		}
	}
	return false
}

func responsibilityContextItems(task graph.FrozenTask, vector graph.TaskVector, assurance graph.AssuranceLevel, method *adapter.MethodGraphResult, review experience.MemoryReview, history []graph.HistoricalExperienceSuggestion, capability *capabilityLeaseResolution, preferences ...feedback.PreferenceCandidate) []graph.ContextItem {
	// A reconstructed review alone is archival data. It must not become prompt
	// context unless it travelled through an explicit user request.
	_ = review
	all := []graph.Responsibility{graph.ResponsibilityL1, graph.ResponsibilityL2, graph.ResponsibilityL3}
	items := []graph.ContextItem{
		{ID: "context-goal", Bank: graph.ContextGoal, Summary: frozenGoalContext(task), Ambient: "goal: " + task.Goal, RevisionHash: task.RevisionHash, EvidenceIDs: []string{"frozen-task"}, VisibleTo: all, Relevance: 3},
		{ID: "context-constraints", Bank: graph.ContextConstraint, Summary: frozenConstraintContext(task), Ambient: "frozen scope and acceptance", RevisionHash: task.RevisionHash, EvidenceIDs: []string{"scope-approval", "acceptance-plan"}, VisibleTo: all, Relevance: 3},
		{ID: "context-state", Bank: graph.ContextTaskState, Summary: fmt.Sprintf("Assurance %s; ambiguity=%d scope=%d novelty=%d verification_gap=%d.", assurance, vector.Ambiguity, vector.Scope, vector.Novelty, vector.VerificationGap), Ambient: "current assurance: " + string(assurance), RevisionHash: task.RevisionHash, EvidenceIDs: []string{"task-vector", "assurance-level"}, VisibleTo: all, Relevance: 2},
	}
	if method != nil {
		methodSummary := strings.Join(method.Rationale, "; ")
		if methodSummary == "" {
			methodSummary = method.Proposal.Delta.Reason
		}
		items = append(items, graph.ContextItem{ID: "context-method", Bank: graph.ContextMethod, Summary: "L2 bounded method proposal: " + methodSummary, Ambient: "L2 method proposal", RevisionHash: task.RevisionHash, EvidenceIDs: []string{"method-graph-proposal"}, VisibleTo: all, Relevance: 3})
		if need := strings.TrimSpace(method.CapabilityNeed); need != "" {
			// A capability request is advisory method memory, not an L3 tool grant.
			// L1 can govern the request and L2 can use the research result, while
			// the Builder receives neither the request nor any new authority.
			items = append(items, graph.ContextItem{ID: "context-capability-need", Bank: graph.ContextReference, Summary: "L2 requested read-only capability research: " + need, Ambient: "pending capability research", RevisionHash: task.RevisionHash, EvidenceIDs: []string{"capability-need"}, VisibleTo: []graph.Responsibility{graph.ResponsibilityL1, graph.ResponsibilityL2}, Relevance: 2})
		}
	}
	if capability != nil && strings.TrimSpace(capability.Status) != "" && capabilityResolutionAppliesToTask(task, capability) {
		summary := "Host capability status: " + capability.Status + ". " + strings.TrimSpace(capability.Reason)
		evidenceIDs := []string{"capability-lease-request", "capability-lease-resolution"}
		if capability.Lease != nil {
			if capability.Lease.CanUse(capability.Request.TaskHash, capability.Request.RevisionHash) {
				summary = fmt.Sprintf("Host capability status: %s. Candidate %s is a pinned, task-local documentation reference for a controlled L2/Research node only; it grants no L3 tool authority and expires with this task revision.", capability.Status, capability.Lease.Candidate.ID)
			} else {
				summary = fmt.Sprintf("Host capability status: %s. Candidate %s is pinned for this task revision only, remains disabled, and cannot be exposed to L3 without a separate authorized acquisition path.", capability.Status, capability.Lease.Candidate.ID)
			}
			evidenceIDs = append(evidenceIDs, "capability-lease")
		}
		items = append(items, graph.ContextItem{
			ID: "context-capability-lease", Bank: graph.ContextReference, Summary: summary,
			Ambient: "task capability lease status", RevisionHash: task.RevisionHash, EvidenceIDs: evidenceIDs,
			VisibleTo: []graph.Responsibility{graph.ResponsibilityL1, graph.ResponsibilityL2}, Relevance: 2,
		})
	}
	for index, suggestion := range history {
		if err := suggestion.Validate(); err != nil || suggestion.SuggestedUse == string(experience.UseReject) {
			continue
		}
		summary := "Explicit historical experience " + suggestion.EpisodeID + ": " + strings.Join(suggestion.Facts, "; ")
		if len(suggestion.Facts) == 0 {
			summary = "Explicit historical experience " + suggestion.EpisodeID + " has no reusable facts."
		}
		if len(suggestion.CurrentDifferences) > 0 {
			summary += " Current differences: " + strings.Join(suggestion.CurrentDifferences, "; ")
		}
		items = append(items, graph.ContextItem{
			ID: fmt.Sprintf("context-explicit-history-%02d", index+1), Bank: graph.ContextEpisodic,
			Summary: summary, Ambient: "explicit historical suggestion: " + suggestion.EpisodeID,
			EvidenceIDs: append([]string(nil), suggestion.EvidenceIDs...), VisibleTo: []graph.Responsibility{graph.ResponsibilityL1}, Relevance: 1,
		})
	}
	items = append(items, graph.ContextItem{ID: "context-reference", Bank: graph.ContextReference, Summary: "Repository inspection, source snapshot, and approved commands are available as evidence-backed references.", Ambient: "repository references", EvidenceIDs: []string{"project-inspection", "repository-index"}, VisibleTo: []graph.Responsibility{graph.ResponsibilityL1, graph.ResponsibilityL2}, Relevance: 1})
	for _, preference := range preferences {
		if preference.State != feedback.CandidateTentative && preference.State != feedback.CandidateConfirmed {
			continue
		}
		visible := []graph.Responsibility{graph.ResponsibilityL1}
		if preference.EffectiveKind() == feedback.PreferenceWorkflow {
			visible = []graph.Responsibility{graph.ResponsibilityL1, graph.ResponsibilityL2}
		}
		items = append(items, graph.ContextItem{
			ID: "context-preference-" + preference.ID, Bank: graph.ContextPreference,
			Summary: preference.Statement, Ambient: "user preference: " + preference.Statement,
			EvidenceIDs: append([]string(nil), preference.EpisodeIDs...), VisibleTo: visible, Relevance: 1,
		})
	}
	return items
}

// capabilityResolutionAppliesToTask prevents a receipt from a previous task
// or revision from becoming prompt context merely because it has a valid
// shape. A preflight record is still task-bound evidence, not a global cache.
func capabilityResolutionAppliesToTask(task graph.FrozenTask, capability *capabilityLeaseResolution) bool {
	if capability == nil {
		return false
	}
	taskHash, err := task.Hash()
	if err != nil {
		return false
	}
	if capability.Request.TaskHash != taskHash || capability.Request.RevisionHash != task.RevisionHash {
		return false
	}
	if capability.Lease == nil {
		return true
	}
	return capability.Lease.TaskHash == taskHash && capability.Lease.RevisionHash == task.RevisionHash
}

func frozenGoalContext(task graph.FrozenTask) string {
	parts := []string{"Goal: " + strings.TrimSpace(task.Goal)}
	if len(task.ObservableOutcomes) > 0 {
		parts = append(parts, "Observable outcomes:\n- "+strings.Join(task.ObservableOutcomes, "\n- "))
	}
	if len(task.Requirements) > 0 {
		parts = append(parts, "Frozen requirements:\n- "+strings.Join(task.Requirements, "\n- "))
	}
	if len(task.Decisions) > 0 {
		decisions := make([]string, 0, len(task.Decisions))
		for _, decision := range task.Decisions {
			decisions = append(decisions, strings.TrimSpace(decision.Question)+": "+strings.TrimSpace(decision.Choice)+" ("+strings.TrimSpace(decision.Reason)+")")
		}
		parts = append(parts, "User decisions:\n- "+strings.Join(decisions, "\n- "))
	}
	return strings.Join(parts, "\n")
}

func frozenConstraintContext(task graph.FrozenTask) string {
	parts := []string{
		fmt.Sprintf("Approved read paths: %s.", strings.Join(task.ReadPaths, ", ")),
		fmt.Sprintf("Approved write/create paths: %s.", strings.Join(task.WritePaths, ", ")),
		fmt.Sprintf("Approved commands: %s. Frozen acceptance items: %d.", strings.Join(task.Commands, ", "), len(task.Acceptance)),
	}
	if len(task.NonGoals) > 0 {
		parts = append(parts, "Frozen non-goals:\n- "+strings.Join(task.NonGoals, "\n- "))
	}
	return strings.Join(parts, "\n")
}
