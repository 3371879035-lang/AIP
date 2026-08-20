package native

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

// buildGraphArtifacts is the native bridge between the existing AIP semantic
// records and the graph runtime. The graph is compiled by the host after
// acceptance is frozen; workers never provide nodes, edges, permissions or
// success states.
func buildGraphArtifacts(intent contract.IntentDraft, acceptance contract.AcceptanceBundle, proposal contract.ScopeProposal, complex bool) (graph.FrozenTask, graph.GraphTemplate, error) {
	task := frozenTaskSemantics(intent)
	task.ReadPaths = proposal.ReadPaths
	// FrozenTask has one write-authority projection. New files are still
	// distinct in ScopeProposal/LegacyExecutionProjection, but L1/L2 must not
	// lose them merely because the task starts from an empty target directory.
	task.WritePaths = contract.NormalizeStrings(append(append([]string{}, proposal.WritePaths...), proposal.CreatePaths...))
	task.Commands = proposal.CommandIDs
	task.Acceptance = graphAcceptanceItems(intent, acceptance)
	if err := task.Validate(); err != nil {
		return graph.FrozenTask{}, graph.GraphTemplate{}, fmt.Errorf("frozen task: %w", err)
	}
	template := buildGraphTemplate(complex)
	return task, template, nil
}

func frozenTaskSemantics(intent contract.IntentDraft) graph.FrozenTask {
	intent = contract.NormalizeIntentDraft(intent)
	requirements := make([]string, 0, len(intent.Requirements))
	for _, requirement := range intent.Requirements {
		requirements = append(requirements, requirement.Description)
	}
	task := graph.FrozenTask{
		TaskID: intent.ID, Goal: intent.Goal, ObservableOutcomes: intent.ObservableOutcomes,
		Requirements: requirements, NonGoals: intent.NonGoals, Decisions: graphTaskDecisions(intent),
	}
	// Revision identity is derived from the frozen user-visible semantics before
	// scope and acceptance work. It is intentionally not supplied by a model.
	task.RevisionHash = graph.HashTaskSemantics(task)
	return task
}

// graphTaskDecisions preserves user-confirmed value choices in the frozen
// task identity. Model roles may explain these choices but cannot replace them.
func graphTaskDecisions(intent contract.IntentDraft) []graph.Decision {
	decisions := make([]graph.Decision, 0, len(intent.Decisions))
	for _, decision := range intent.Decisions {
		alternatives := make([]string, 0, len(decision.Alternatives))
		for _, alternative := range decision.Alternatives {
			alternatives = append(alternatives, alternative.Label)
		}
		consequences := contract.NormalizeStrings([]string{decision.Outcome, decision.Tradeoff})
		reversibility := strings.ToLower(strings.TrimSpace(decision.Reversibility))
		decisions = append(decisions, graph.Decision{
			Question: decision.QuestionID, Choice: decision.Selected,
			Alternatives: contract.NormalizeStrings(alternatives), Reason: decision.Rationale,
			Consequences: consequences, Risks: contract.NormalizeStrings([]string{decision.Risk}),
			Reversible:  strings.Contains(reversibility, "reversible") && !strings.Contains(reversibility, "irreversible"),
			EvidenceIDs: decision.EvidenceRefs,
		})
	}
	return decisions
}

func graphAcceptanceItems(intent contract.IntentDraft, acceptance contract.AcceptanceBundle) []graph.AcceptanceItem {
	requirements := make(map[string]string, len(intent.Requirements))
	for _, requirement := range intent.Requirements {
		requirements[requirement.ID] = requirement.Description
	}
	items := make([]graph.AcceptanceItem, 0, len(acceptance.Criteria))
	for _, criterion := range acceptance.Criteria {
		ids := criterion.RequirementIDs
		if len(ids) == 0 {
			items = append(items, graph.AcceptanceItem{ID: criterion.ID, Requirement: criterion.Description, Kind: criterion.Kind, Command: criterion.CommandID, Expected: criterion.Expected, EvidenceIDs: criterion.EvidenceRefs})
			continue
		}
		for index, id := range ids {
			requirement, ok := requirements[id]
			if !ok {
				requirement = criterion.Description
			}
			itemID := criterion.ID
			if len(ids) > 1 {
				itemID = fmt.Sprintf("%s-%02d", criterion.ID, index+1)
			}
			items = append(items, graph.AcceptanceItem{ID: itemID, Requirement: requirement, Kind: criterion.Kind, Command: criterion.CommandID, Expected: criterion.Expected, EvidenceIDs: criterion.EvidenceRefs})
		}
	}
	return items
}

func buildGraphTemplate(complex bool) graph.GraphTemplate {
	read := graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "structured-evidence", ForbiddenPowers: []string{"modify-task", "declare-success"}}
	verifier := graph.PromptContract{Role: graph.RoleVerifier, OutputSchema: "behavior-cases-and-failure-test", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance"}}
	acceptanceCritic := graph.PromptContract{Role: graph.RoleCritic, OutputSchema: "hidden-counterexamples", ForbiddenPowers: []string{"modify-acceptance", "declare-success"}}
	outcomeCritic := graph.PromptContract{Role: graph.RoleCritic, OutputSchema: "l2-outcome-critique", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance", "declare-success", "read-hidden-overlay", "read-builder-transcript"}}
	outcomeInspect := graph.PromptContract{Role: graph.RoleHarness, OutputSchema: "outcome-inspection-receipt", ForbiddenPowers: []string{"write-file", "modify-task", "modify-scope", "modify-acceptance", "declare-success", "read-hidden-overlay", "read-builder-transcript"}}
	l1Arbiter := graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "l1-arbitration", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance", "declare-success", "read-hidden-overlay", "read-private-transcript"}}
	l1Delivery := graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "l1-delivery-report", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance", "declare-success", "read-hidden-overlay", "read-private-transcript"}}
	reflector := graph.PromptContract{Role: graph.RoleCritic, OutputSchema: "reflection-report", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance", "declare-success"}}
	builder := graph.PromptContract{Role: graph.RoleBuilder, OutputSchema: "patch", AllowedTools: []string{"read_file", "edit_file", "multi_edit", "write_file"}, ForbiddenPowers: []string{"modify-acceptance", "declare-success", "read-hidden-overlay"}}
	harness := graph.PromptContract{Role: graph.RoleHarness, OutputSchema: "verification-receipt", ForbiddenPowers: []string{"modify-task", "modify-acceptance"}}
	checker := graph.PromptContract{Role: graph.RoleChecker, OutputSchema: "review", ForbiddenPowers: []string{"write-file", "modify-task", "modify-acceptance", "declare-success"}}
	nodes := []graph.NodeTemplate{
		{ID: "inspect", Kind: graph.NodeInspect, Role: graph.RoleAligner, Contract: read},
		{ID: "understand", Kind: graph.NodeUnderstand, Role: graph.RoleAligner, Contract: read},
		{ID: "guidance", Kind: graph.NodeGuidance, Role: graph.RoleAligner, Contract: read, Loop: &graph.LoopPolicy{MaxIterations: 5}},
		{ID: "freeze-task", Kind: graph.NodeFreezeTask, Role: graph.RoleAligner, Contract: read},
		{ID: "scope", Kind: graph.NodeScope, Role: graph.RoleAligner, Contract: read},
		{ID: "method-graph", Kind: graph.NodeMethodGraph, Role: graph.RoleAligner, Contract: read},
		{ID: "reflection", Kind: graph.NodeMetaCheck, Role: graph.RoleCritic, Contract: reflector},
		{ID: "baseline", Kind: graph.NodeBaseline, Role: graph.RoleHarness, Contract: harness},
		{ID: "verifier", Kind: graph.NodeVerifier, Role: graph.RoleVerifier, Contract: verifier},
		{ID: "freeze-acceptance", Kind: graph.NodeFreezeAcceptance, Role: graph.RoleHarness, Contract: harness},
		{ID: "memory-recall", Kind: graph.NodeMemoryRecall, Role: graph.RoleAligner, Contract: read},
		{ID: "plan", Kind: graph.NodePlan, Role: graph.RoleAligner, Contract: read},
		{ID: "precheck", Kind: graph.NodePrecheck, Role: graph.RoleHarness, Contract: harness, Loop: &graph.LoopPolicy{MaxIterations: 3}},
		{ID: "builder", Kind: graph.NodeBuilder, Role: graph.RoleBuilder, Contract: builder, Loop: &graph.LoopPolicy{MaxIterations: 3}},
		{ID: "harness", Kind: graph.NodeHarness, Role: graph.RoleHarness, Contract: harness},
		{ID: "outcome-critic", Kind: graph.NodeOutcomeCritic, Role: graph.RoleCritic, Contract: outcomeCritic, Loop: &graph.LoopPolicy{MaxIterations: 9}},
		{ID: "l1-arbitrate", Kind: graph.NodeL1Arbitration, Role: graph.RoleAligner, Contract: l1Arbiter, Loop: &graph.LoopPolicy{MaxIterations: 9}},
		{ID: "l2-replan", Kind: graph.NodeDiagnose, Role: graph.RoleAligner, Contract: read, Loop: &graph.LoopPolicy{MaxIterations: 2}},
		{ID: "outcome-inspect", Kind: graph.NodeOutcomeInspect, Role: graph.RoleHarness, Contract: outcomeInspect, Loop: &graph.LoopPolicy{MaxIterations: 6}, EventOnly: true},
		{ID: "outcome-research", Kind: graph.NodeResearch, Role: graph.RoleAligner, Contract: read, Loop: &graph.LoopPolicy{MaxIterations: 1}},
		{ID: "ask-user-recovery", Kind: graph.NodeAskValue, Role: graph.RoleAligner, Contract: read, Loop: &graph.LoopPolicy{MaxIterations: 1}},
		{ID: "checker", Kind: graph.NodeChecker, Role: graph.RoleChecker, Contract: checker},
		{ID: "l1-delivery-report", Kind: graph.NodeL1Delivery, Role: graph.RoleAligner, Contract: l1Delivery},
		{ID: "deliver", Kind: graph.NodeDeliver, Role: graph.RoleHarness, Contract: harness},
	}
	// The Critic is always part of the fixed graph template. Complexity only
	// controls whether the host marks this node skipped or executes it; model
	// output cannot change the graph shape or its authority edges.
	_ = complex
	criticIndex := 0
	for i, node := range nodes {
		if node.ID == "verifier" {
			criticIndex = i + 1
			break
		}
	}
	nodes = append(nodes[:criticIndex], append([]graph.NodeTemplate{{ID: "acceptance-critic", Kind: graph.NodeCritic, Role: graph.RoleCritic, Contract: acceptanceCritic}}, nodes[criticIndex:]...)...)
	edges := make([]graph.Edge, 0, len(nodes)+2)
	builderIndex := 0
	for i, node := range nodes {
		if node.ID == "builder" {
			builderIndex = i
			break
		}
	}
	for i := 0; i < builderIndex; i++ {
		edges = append(edges, graph.Edge{From: nodes[i].ID, To: nodes[i+1].ID})
	}
	edges = append(edges,
		graph.Edge{From: "builder", To: "harness", Condition: "builder_succeeded"},
		graph.Edge{From: "builder", To: "outcome-critic", Condition: "needs_l2_critic"},
		graph.Edge{From: "harness", To: "outcome-critic", Condition: "needs_l2_critic"},
		graph.Edge{From: "harness", To: "checker", Condition: "checker_ready"},
		graph.Edge{From: "outcome-critic", To: "l1-arbitrate", Condition: "critic_completed"},
		graph.Edge{From: "l1-arbitrate", To: "precheck", Condition: "retry_l3", Loop: true},
		graph.Edge{From: "l1-arbitrate", To: "outcome-critic", Condition: "meta_critic", Loop: true},
		graph.Edge{From: "l1-arbitrate", To: "l2-replan", Condition: "replan_l2"},
		graph.Edge{From: "l2-replan", To: "precheck", Condition: "retry_l3", Loop: true},
		graph.Edge{From: "l2-replan", To: "outcome-inspect", Condition: "inspect_runtime", Loop: true},
		graph.Edge{From: "l2-replan", To: "outcome-research", Condition: "research"},
		graph.Edge{From: "l2-replan", To: "ask-user-recovery", Condition: "ask_user"},
		graph.Edge{From: "l1-arbitrate", To: "outcome-research", Condition: "research"},
		graph.Edge{From: "l1-arbitrate", To: "outcome-inspect", Condition: "inspect_runtime", Loop: true},
		graph.Edge{From: "outcome-inspect", To: "outcome-critic", Condition: "inspection_completed"},
		graph.Edge{From: "outcome-research", To: "outcome-critic", Condition: "research_completed", Loop: true},
		graph.Edge{From: "l1-arbitrate", To: "ask-user-recovery", Condition: "ask_user"},
		graph.Edge{From: "ask-user-recovery", To: "precheck", Condition: "retry_l3", Loop: true},
		graph.Edge{From: "l1-arbitrate", To: "checker", Condition: "continue_checker"},
		graph.Edge{From: "checker", To: "outcome-critic", Condition: "repair", Loop: true},
		graph.Edge{From: "checker", To: "l1-delivery-report", Condition: "checker_passed"},
		graph.Edge{From: "l1-delivery-report", To: "deliver", Condition: "claims_valid"},
	)
	return graph.GraphTemplate{Version: "aip-graph-v1.3", Nodes: nodes, Edges: edges, BurstPolicy: graph.DefaultBurstPolicy()}
}
