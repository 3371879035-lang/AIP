package adapter

import (
	"testing"

	"reasonix/internal/aip/graph"
)

func TestParseMethodGraphCandidateBuildsOnlyHostBoundedNodes(t *testing.T) {
	result, err := parseMethodGraphCandidate(`{"assurance":"A3","alternatives":["compare existing pattern","minimize dependency risk"],"nodes":["generate-alternative","meta-check"],"reason":"novel external behavior"}`, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.Proposal.Assurance != graph.AssuranceA3 || result.Proposal.Alternatives != 2 {
		t.Fatalf("proposal = %+v", result.Proposal)
	}
	if len(result.Proposal.Delta.AddNodes) != 2 || len(result.Proposal.Delta.AddEdges) != 0 {
		t.Fatalf("method graph must contain host-bound nodes only: %+v", result.Proposal.Delta)
	}
	if result.Proposal.Delta.AddNodes[0].ID != "method-alternatives" || result.Proposal.Delta.AddNodes[1].Role != graph.RoleCritic {
		t.Fatalf("host did not assign stable node identity and role: %+v", result.Proposal.Delta.AddNodes)
	}
}

func TestParseMethodGraphCandidateRejectsDowngradeAndUnsupportedNodes(t *testing.T) {
	if _, err := parseMethodGraphCandidate(`{"assurance":"A1","alternatives":[],"nodes":[],"reason":"too little"}`, graph.TaskVector{Novelty: 2}); err == nil {
		t.Fatal("planner downgraded the deterministic assurance floor")
	}
	if _, err := parseMethodGraphCandidate(`{"assurance":"A0","alternatives":[],"nodes":["builder"],"reason":"bypass"}`, graph.TaskVector{}); err == nil {
		t.Fatal("planner requested a work node")
	}
}
