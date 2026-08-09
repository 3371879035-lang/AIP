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
	taskHash, err := task.Hash()
	if err != nil {
		return responsibilityArbitration{}, err
	}
	revision := task.RevisionHash
	items := responsibilityContextItems(task, vector, assurance, method, review, preferences...)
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
		compact := strings.TrimSpace(item.Ambient)
		if compact == "" {
			compact = strings.TrimSpace(item.Summary)
		}
		minimum += max(1, (len([]rune(compact))+3)/4)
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

func responsibilityContextItems(task graph.FrozenTask, vector graph.TaskVector, assurance graph.AssuranceLevel, method *adapter.MethodGraphResult, review experience.MemoryReview, preferences ...feedback.PreferenceCandidate) []graph.ContextItem {
	all := []graph.Responsibility{graph.ResponsibilityL1, graph.ResponsibilityL2, graph.ResponsibilityL3}
	items := []graph.ContextItem{
		{ID: "context-goal", Bank: graph.ContextGoal, Summary: task.Goal, Ambient: "goal: " + task.Goal, RevisionHash: task.RevisionHash, EvidenceIDs: []string{"frozen-task"}, VisibleTo: all, Relevance: 3},
		{ID: "context-constraints", Bank: graph.ContextConstraint, Summary: fmt.Sprintf("Approved write paths: %s. Approved commands: %s. Frozen acceptance items: %d.", strings.Join(task.WritePaths, ", "), strings.Join(task.Commands, ", "), len(task.Acceptance)), Ambient: "frozen scope and acceptance", RevisionHash: task.RevisionHash, EvidenceIDs: []string{"scope-approval", "acceptance-plan"}, VisibleTo: all, Relevance: 3},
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
	for index, candidate := range review.Candidates {
		if candidate.SuggestedUse == experience.UseReject {
			continue
		}
		facts := make([]string, 0, len(candidate.Episode.Facts))
		for _, fact := range candidate.Episode.Facts {
			facts = append(facts, fact.Statement)
		}
		if len(facts) == 0 {
			facts = append(facts, candidate.Episode.Outcome.Summary)
		}
		items = append(items, graph.ContextItem{
			ID: fmt.Sprintf("context-episode-%02d", index+1), Bank: graph.ContextEpisodic,
			Summary: strings.Join(facts, "; "), Ambient: "prior verified episode: " + candidate.Episode.ID,
			EvidenceIDs: []string{"memory-review"}, VisibleTo: all, Relevance: 1,
		})
	}
	items = append(items, graph.ContextItem{ID: "context-reference", Bank: graph.ContextReference, Summary: "Repository inspection, source snapshot, and approved commands are available as evidence-backed references.", Ambient: "repository references", EvidenceIDs: []string{"project-inspection", "repository-index"}, VisibleTo: []graph.Responsibility{graph.ResponsibilityL1, graph.ResponsibilityL2}, Relevance: 1})
	for _, preference := range preferences {
		if preference.State != feedback.CandidateTentative && preference.State != feedback.CandidateConfirmed {
			continue
		}
		items = append(items, graph.ContextItem{
			ID: "context-preference-" + preference.ID, Bank: graph.ContextPreference,
			Summary: preference.Statement, Ambient: "user preference: " + preference.Statement,
			EvidenceIDs: append([]string(nil), preference.EpisodeIDs...), VisibleTo: all, Relevance: 1,
		})
	}
	return items
}
