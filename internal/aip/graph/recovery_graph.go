package graph

import "errors"

var recoveryNodeIDs = []string{
	"outcome-critic",
	"l1-arbitrate",
	"l2-replan",
	"outcome-inspect",
	"outcome-research",
	"ask-user-recovery",
}

// ActivateRecoverySubgraph compiles the Host-owned failure collaboration
// lane into a sealed run. The stable TemplateHash already binds BurstPolicy;
// this concrete activation is recorded in the RunSnapshot and cannot add new
// authority, tools, acceptance edges, or a path to ready.
func ActivateRecoverySubgraph(instance GraphInstance) (GraphInstance, error) {
	if !instance.AcceptanceFrozen || !instance.Sealed {
		return GraphInstance{}, errors.New("recovery subgraph requires frozen acceptance")
	}
	if _, exists := templateNode(instance.Template, "outcome-critic"); exists {
		return instance, nil
	}
	read := PromptContract{Role: RoleAligner, OutputSchema: "structured-evidence", ForbiddenPowers: []string{"modify-task", "declare-success"}}
	outcomeCritic := PromptContract{Role: RoleCritic, OutputSchema: "l2-outcome-critique", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance", "declare-success", "read-hidden-overlay", "read-builder-transcript"}}
	outcomeInspect := PromptContract{Role: RoleHarness, OutputSchema: "outcome-inspection-receipt", ForbiddenPowers: []string{"write-file", "modify-task", "modify-scope", "modify-acceptance", "declare-success", "read-hidden-overlay", "read-builder-transcript"}}
	l1Arbiter := PromptContract{Role: RoleAligner, OutputSchema: "l1-arbitration", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance", "declare-success", "read-hidden-overlay", "read-private-transcript"}}

	instance.Template.Nodes = append(instance.Template.Nodes,
		NodeTemplate{ID: "outcome-critic", Kind: NodeOutcomeCritic, Role: RoleCritic, Contract: outcomeCritic, Loop: &LoopPolicy{MaxIterations: 9}},
		NodeTemplate{ID: "l1-arbitrate", Kind: NodeL1Arbitration, Role: RoleAligner, Contract: l1Arbiter, Loop: &LoopPolicy{MaxIterations: 9}},
		NodeTemplate{ID: "l2-replan", Kind: NodeDiagnose, Role: RoleAligner, Contract: read, Loop: &LoopPolicy{MaxIterations: 2}},
		NodeTemplate{ID: "outcome-inspect", Kind: NodeOutcomeInspect, Role: RoleHarness, Contract: outcomeInspect, Loop: &LoopPolicy{MaxIterations: 6}, EventOnly: true},
		NodeTemplate{ID: "outcome-research", Kind: NodeResearch, Role: RoleAligner, Contract: read, Loop: &LoopPolicy{MaxIterations: 1}},
		NodeTemplate{ID: "ask-user-recovery", Kind: NodeAskValue, Role: RoleAligner, Contract: read, Loop: &LoopPolicy{MaxIterations: 1}},
	)
	instance.Template.Edges = append(instance.Template.Edges,
		Edge{From: "builder", To: "outcome-critic", Condition: "needs_l2_critic"},
		Edge{From: "harness", To: "outcome-critic", Condition: "needs_l2_critic"},
		Edge{From: "outcome-critic", To: "l1-arbitrate", Condition: "critic_completed"},
		Edge{From: "l1-arbitrate", To: "precheck", Condition: "retry_l3", Loop: true},
		Edge{From: "l1-arbitrate", To: "outcome-critic", Condition: "meta_critic", Loop: true},
		Edge{From: "l1-arbitrate", To: "l2-replan", Condition: "replan_l2"},
		Edge{From: "l2-replan", To: "precheck", Condition: "retry_l3", Loop: true},
		Edge{From: "l2-replan", To: "outcome-inspect", Condition: "inspect_runtime", Loop: true},
		Edge{From: "l2-replan", To: "outcome-research", Condition: "research"},
		Edge{From: "l2-replan", To: "ask-user-recovery", Condition: "ask_user"},
		Edge{From: "l1-arbitrate", To: "outcome-research", Condition: "research"},
		Edge{From: "l1-arbitrate", To: "outcome-inspect", Condition: "inspect_runtime", Loop: true},
		Edge{From: "outcome-inspect", To: "outcome-critic", Condition: "inspection_completed"},
		Edge{From: "outcome-research", To: "outcome-critic", Condition: "research_completed", Loop: true},
		Edge{From: "l1-arbitrate", To: "ask-user-recovery", Condition: "ask_user"},
		Edge{From: "ask-user-recovery", To: "precheck", Condition: "retry_l3", Loop: true},
		Edge{From: "l1-arbitrate", To: "checker", Condition: "continue_checker"},
		Edge{From: "checker", To: "outcome-critic", Condition: "repair", Loop: true},
	)
	for _, node := range instance.Template.Nodes {
		if node.Kind == NodeBuilder && node.WorkPackageID != "" && node.ID != "builder" {
			instance.Template.Edges = append(instance.Template.Edges, Edge{From: node.ID, To: "outcome-critic", Condition: "needs_l2_critic"})
		}
	}
	instance.Template = normalizeTemplate(instance.Template)
	if err := ValidateTemplate(instance.Template); err != nil {
		return GraphInstance{}, err
	}
	for _, id := range recoveryNodeIDs {
		instance.State[id] = GraphState{Status: Pending}
	}
	if err := refreshInstanceHash(&instance); err != nil {
		return GraphInstance{}, err
	}
	return instance, nil
}

func RecoveryRequired(node NodeTemplate, receipt NodeReceipt) bool {
	// The signal names are intentionally reusable in small graph tests and
	// custom templates. Only the native AIP governance shell has the authority
	// anchors required by ActivateRecoverySubgraph; callers verify those anchors
	// before applying this Host-owned expansion.
	switch {
	case node.Kind == NodeBuilder, node.ID == "harness":
		return receipt.Signals["needs_l2_critic"] == "true"
	case node.ID == "checker":
		return receipt.Signals["repair"] == "true"
	default:
		return false
	}
}

func HasRecoveryAnchors(instance GraphInstance) bool {
	for _, id := range []string{"precheck", "builder", "harness", "checker", "l1-delivery-report", "deliver"} {
		if _, ok := templateNode(instance.Template, id); !ok {
			return false
		}
	}
	return true
}
