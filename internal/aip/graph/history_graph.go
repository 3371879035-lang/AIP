package graph

import "errors"

// ActivateHistoryQuery inserts one L1-only, read-only history query after
// acceptance is frozen. Ordinary runs never carry a dormant memory node.
func ActivateHistoryQuery(instance GraphInstance) (GraphInstance, error) {
	if !instance.AcceptanceFrozen || !instance.Sealed {
		return GraphInstance{}, errors.New("history query requires frozen acceptance")
	}
	if _, exists := templateNode(instance.Template, "history-query"); exists {
		return instance, nil
	}
	if _, ok := templateNode(instance.Template, "freeze-acceptance"); !ok {
		return GraphInstance{}, errors.New("history query requires freeze-acceptance anchor")
	}
	if _, ok := templateNode(instance.Template, "plan"); !ok {
		return GraphInstance{}, errors.New("history query requires plan anchor")
	}

	filtered := make([]Edge, 0, len(instance.Template.Edges)+1)
	foundAnchor := false
	for _, edge := range instance.Template.Edges {
		if edge.From == "freeze-acceptance" && edge.To == "plan" {
			foundAnchor = true
			continue
		}
		filtered = append(filtered, edge)
	}
	if !foundAnchor {
		return GraphInstance{}, errors.New("history query cannot replace the frozen planning edge")
	}
	contract := PromptContract{
		Role: RoleAligner, OutputSchema: "historical-experience-suggestions",
		ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance", "write-file", "declare-success", "read-private-transcript"},
	}
	instance.Template.Nodes = append(instance.Template.Nodes, NodeTemplate{
		ID: "history-query", Kind: NodeMemoryRecall, Role: RoleAligner, Contract: contract,
	})
	instance.Template.Edges = append(filtered,
		Edge{From: "freeze-acceptance", To: "history-query"},
		Edge{From: "history-query", To: "plan"},
	)
	instance.Template = normalizeTemplate(instance.Template)
	if err := ValidateTemplate(instance.Template); err != nil {
		return GraphInstance{}, err
	}
	instance.State["history-query"] = GraphState{Status: Pending}
	if err := refreshInstanceHash(&instance); err != nil {
		return GraphInstance{}, err
	}
	return instance, nil
}
