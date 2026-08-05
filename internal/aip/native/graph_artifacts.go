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
	task.WritePaths = proposal.WritePaths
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
	items := make([]graph.AcceptanceItem, 0, len(acceptance.Criteria))
	for _, criterion := range acceptance.Criteria {
		req := criterion.Description
		if req == "" && len(criterion.RequirementIDs) > 0 {
			for _, candidate := range intent.Requirements {
				for _, id := range criterion.RequirementIDs {
					if candidate.ID == id {
						req = candidate.Description
					}
				}
			}
		}
		items = append(items, graph.AcceptanceItem{ID: criterion.ID, Requirement: req, Kind: criterion.Kind, Command: criterion.CommandID, Expected: criterion.Expected, EvidenceIDs: criterion.EvidenceRefs})
	}
	return items
}

func buildGraphTemplate(complex bool) graph.GraphTemplate {
	read := graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "structured-evidence", ForbiddenPowers: []string{"modify-task", "declare-success"}}
	verifier := graph.PromptContract{Role: graph.RoleVerifier, OutputSchema: "behavior-cases-and-failure-test", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance"}}
	critic := graph.PromptContract{Role: graph.RoleCritic, OutputSchema: "hidden-counterexamples", ForbiddenPowers: []string{"modify-acceptance", "declare-success"}}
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
		{ID: "precheck", Kind: graph.NodePrecheck, Role: graph.RoleHarness, Contract: harness},
		{ID: "builder", Kind: graph.NodeBuilder, Role: graph.RoleBuilder, Contract: builder, Loop: &graph.LoopPolicy{MaxIterations: 3}},
		{ID: "harness", Kind: graph.NodeHarness, Role: graph.RoleHarness, Contract: harness},
		{ID: "checker", Kind: graph.NodeChecker, Role: graph.RoleChecker, Contract: checker},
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
	nodes = append(nodes[:criticIndex], append([]graph.NodeTemplate{{ID: "critic", Kind: graph.NodeCritic, Role: graph.RoleCritic, Contract: critic}}, nodes[criticIndex:]...)...)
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
		graph.Edge{From: "builder", To: "harness"},
		graph.Edge{From: "harness", To: "builder", Condition: "repair", Loop: true},
		graph.Edge{From: "harness", To: "checker", Condition: "verified"},
		graph.Edge{From: "checker", To: "builder", Condition: "repair", Loop: true},
		graph.Edge{From: "checker", To: "deliver", Condition: "checker_passed"},
	)
	return graph.GraphTemplate{Version: "aip-graph-v1", Nodes: nodes, Edges: edges}
}
