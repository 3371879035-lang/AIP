package contract

import "testing"

func TestNormalizeInteractionCasePreservesActionOrder(t *testing.T) {
	input := InteractionCase{Actions: []InteractionAction{
		{ID: "z-open", Kind: InteractionNavigate, Path: "/"},
		{ID: "a-submit", Kind: InteractionClick, Selector: InteractionSelector{Role: "button", Name: "Sign in"}},
	}}
	normalized := NormalizeInteractionCase(input)
	if len(normalized.Actions) != 2 || normalized.Actions[0].ID != "z-open" || normalized.Actions[1].ID != "a-submit" {
		t.Fatalf("executable action order changed during normalization: %+v", normalized.Actions)
	}
}
