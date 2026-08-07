package native

import (
	"testing"

	"reasonix/internal/aip/experience"
	"reasonix/internal/aip/graph"
)

func TestArbitrateResponsibilitiesUsesSharedItemsWithRoleSpecificViews(t *testing.T) {
	task := graph.FrozenTask{TaskID: "task", Goal: "fix parser", Requirements: []string{"fix parser"}, RevisionHash: "revision", WritePaths: []string{"parser.go"}, Commands: []string{"go-test"}, Acceptance: []graph.AcceptanceItem{{ID: "a", Requirement: "fix parser", Kind: "command", Expected: "pass"}}}
	views, err := arbitrateResponsibilities(task, graph.TaskVector{}, graph.AssuranceA1, nil, experience.MemoryReview{})
	if err != nil {
		t.Fatal(err)
	}
	if views.L1.Hash == views.L2.Hash || views.L2.Hash == views.L3.Hash {
		t.Fatalf("role views unexpectedly share a context hash: %#v", views)
	}
	if views.L1Receipt.ContextHash != views.L1.Hash || views.L3Receipt.ContextHash != views.L3.Hash {
		t.Fatalf("arbitration receipts do not bind views: %#v", views)
	}
}
