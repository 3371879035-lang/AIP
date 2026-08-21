package graph

import "testing"

func TestActivateHistoryQueryAddsOnlyAnEventNode(t *testing.T) {
	template := GraphTemplate{
		Version: "history-test",
		Nodes: []NodeTemplate{
			{ID: "freeze-acceptance", Kind: NodeFreezeAcceptance, Role: RoleHarness, Contract: PromptContract{Role: RoleHarness, OutputSchema: "frozen", ForbiddenPowers: []string{"modify-task"}}},
			{ID: "plan", Kind: NodePlan, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "plan", ForbiddenPowers: []string{"modify-task"}}},
		},
		Edges: []Edge{{From: "freeze-acceptance", To: "plan"}}, BurstPolicy: DefaultBurstPolicy(),
	}
	instance, err := Start(template, GraphSeed{Request: "task", WorkspaceRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	instance.AcceptanceFrozen, instance.Sealed = true, true
	activated, err := ActivateHistoryQuery(instance)
	if err != nil {
		t.Fatal(err)
	}
	node, ok := templateNode(activated.Template, "history-query")
	if !ok || node.EventOnly || node.Kind != NodeMemoryRecall || node.Role != RoleAligner {
		t.Fatalf("unexpected history query node: %#v", node)
	}
	for _, edge := range activated.Template.Edges {
		if edge.From == "freeze-acceptance" && edge.To == "plan" {
			t.Fatal("history query left the bypass edge in place")
		}
	}
}

func TestActivateHistoryQueryRejectsUnfrozenRun(t *testing.T) {
	_, err := ActivateHistoryQuery(GraphInstance{})
	if err == nil {
		t.Fatal("unfrozen run activated history query")
	}
}
