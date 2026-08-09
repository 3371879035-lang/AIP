package graph

import "testing"

func TestArbitrateSharesMemoryWithoutSharingRoleContext(t *testing.T) {
	items := []ContextItem{
		{ID: "goal", Bank: ContextGoal, Summary: "preserve login behavior", Ambient: "goal: preserve login", EvidenceIDs: []string{"frozen-task"}, VisibleTo: []Responsibility{ResponsibilityL1, ResponsibilityL2, ResponsibilityL3}, Relevance: 1},
		{ID: "constraint", Bank: ContextConstraint, Summary: "do not modify acceptance", Ambient: "constraint: frozen acceptance", EvidenceIDs: []string{"acceptance"}, VisibleTo: []Responsibility{ResponsibilityL1, ResponsibilityL2, ResponsibilityL3}, Relevance: 1},
		{ID: "method", Bank: ContextMethod, Summary: "change only parser and adjacent test", Ambient: "method: parser", RevisionHash: "r1", EvidenceIDs: []string{"method-graph"}, VisibleTo: []Responsibility{ResponsibilityL1, ResponsibilityL2, ResponsibilityL3}, Relevance: 3},
		{ID: "private-l3", Bank: ContextEpisodic, Summary: "builder private chain", Ambient: "private", EvidenceIDs: []string{"worker-transcript"}, VisibleTo: []Responsibility{ResponsibilityL3}, Relevance: 3},
	}
	l1, _, err := Arbitrate(ContextRequest{Responsibility: ResponsibilityL1, TaskHash: "task", RevisionHash: "r1", TokenBudget: 100, BankDemand: map[ContextBank]int{ContextGoal: 3}}, items)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range append(l1.Focal, l1.Ambient...) {
		if item.ID == "private-l3" {
			t.Fatal("L1 received L3-private context")
		}
	}
	l3, receipt, err := Arbitrate(ContextRequest{Responsibility: ResponsibilityL3, TaskHash: "task", RevisionHash: "r1", TokenBudget: 100}, items)
	if err != nil {
		t.Fatal(err)
	}
	if l1.Hash == l3.Hash || receipt.ContextHash != l3.Hash {
		t.Fatalf("role-specific contexts were not independently hashed: l1=%s l3=%s receipt=%s", l1.Hash, l3.Hash, receipt.ContextHash)
	}
}

func TestArbitrateProtectsGoalAndConstraint(t *testing.T) {
	items := []ContextItem{
		{ID: "goal", Bank: ContextGoal, Summary: "a very long frozen goal", Ambient: "g", EvidenceIDs: []string{"frozen-task"}, VisibleTo: []Responsibility{ResponsibilityL3}, Relevance: 0},
		{ID: "constraint", Bank: ContextConstraint, Summary: "a very long frozen constraint", Ambient: "c", EvidenceIDs: []string{"scope"}, VisibleTo: []Responsibility{ResponsibilityL3}, Relevance: 0},
	}
	view, receipt, err := Arbitrate(ContextRequest{Responsibility: ResponsibilityL3, TaskHash: "task", RevisionHash: "r1", TokenBudget: 3}, items)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Focal)+len(view.Ambient) != 2 {
		t.Fatalf("protected items were hidden: %#v %#v", view.Focal, view.Ambient)
	}
	for _, decision := range receipt.Decisions {
		if decision.Presentation == ContextHidden {
			t.Fatalf("protected item %q was hidden", decision.ItemID)
		}
	}
}

func TestArbitrateRejectsProtectedBudgetLoss(t *testing.T) {
	_, _, err := Arbitrate(ContextRequest{Responsibility: ResponsibilityL3, TaskHash: "task", RevisionHash: "r1", TokenBudget: 1}, []ContextItem{
		{ID: "goal", Bank: ContextGoal, Summary: "goal too large", Ambient: "also too large", EvidenceIDs: []string{"frozen-task"}, VisibleTo: []Responsibility{ResponsibilityL3}, Relevance: 0},
		{ID: "constraint", Bank: ContextConstraint, Summary: "constraint too large", Ambient: "also too large", EvidenceIDs: []string{"scope"}, VisibleTo: []Responsibility{ResponsibilityL3}, Relevance: 0},
	})
	if err == nil {
		t.Fatal("protected context loss was accepted")
	}
}

func TestArbitrateReservesBudgetForEveryProtectedItemBeforeOptionalMemory(t *testing.T) {
	items := []ContextItem{
		{ID: "goal", Bank: ContextGoal, Summary: "a deliberately long frozen goal that cannot fit focal form", Ambient: "goal", EvidenceIDs: []string{"frozen-task"}, VisibleTo: []Responsibility{ResponsibilityL3}, Relevance: 3},
		{ID: "constraint", Bank: ContextConstraint, Summary: "a deliberately long frozen constraint that cannot fit focal form", Ambient: "constraint", EvidenceIDs: []string{"scope"}, VisibleTo: []Responsibility{ResponsibilityL3}, Relevance: 3},
		{ID: "optional", Bank: ContextMethod, Summary: "optional method detail", Ambient: "optional", EvidenceIDs: []string{"method"}, VisibleTo: []Responsibility{ResponsibilityL3}, Relevance: 3},
	}
	view, receipt, err := Arbitrate(ContextRequest{Responsibility: ResponsibilityL3, TaskHash: "task", RevisionHash: "r1", TokenBudget: 4}, items)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]ContextPresentation{}
	for _, decision := range receipt.Decisions {
		seen[decision.ItemID] = decision.Presentation
	}
	if seen["goal"] == ContextHidden || seen["constraint"] == ContextHidden {
		t.Fatalf("protected items were displaced: %#v", receipt.Decisions)
	}
	if seen["optional"] != ContextHidden {
		t.Fatalf("optional item displaced a protected reservation: %#v", receipt.Decisions)
	}
	if len(view.Focal)+len(view.Ambient) != 2 {
		t.Fatalf("unexpected protected projection: %#v", view)
	}
}

func TestArbitrateKeepsPreferencesScopedAndRoleProjected(t *testing.T) {
	items := []ContextItem{
		{ID: "project-preference", Bank: ContextPreference, Summary: "use concise delivery summaries", Ambient: "preference: concise", EvidenceIDs: []string{"feedback-1"}, VisibleTo: []Responsibility{ResponsibilityL1, ResponsibilityL2, ResponsibilityL3}, Relevance: 1},
		{ID: "checker-private", Bank: ContextPreference, Summary: "do not influence independent review", Ambient: "private", EvidenceIDs: []string{"feedback-2"}, VisibleTo: []Responsibility{ResponsibilityL1}, Relevance: 1},
	}
	l3, _, err := Arbitrate(ContextRequest{Responsibility: ResponsibilityL3, TaskHash: "task", RevisionHash: "r1", TokenBudget: 80}, items)
	if err != nil {
		t.Fatal(err)
	}
	projected := append(append([]ContextItem(nil), l3.Focal...), l3.Ambient...)
	if len(projected) != 1 || projected[0].ID != "project-preference" {
		t.Fatalf("L3 preference projection leaked or omitted items: %#v", l3)
	}
}
