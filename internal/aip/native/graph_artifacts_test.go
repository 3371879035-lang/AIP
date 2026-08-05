package native

import (
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

func graphFixtureIntent() contract.IntentDraft {
	return contract.IntentDraft{ID: "intent-1", Goal: "change one thing", Requirements: []contract.IntentRequirement{{ID: "r1", Description: "the result changes"}}}
}

func graphFixtureAcceptance() contract.AcceptanceBundle {
	return contract.AcceptanceBundle{Criteria: []contract.AcceptanceCriterion{{ID: "a1", RequirementIDs: []string{"r1"}, Kind: "test", Expected: "changed"}}}
}

func TestGraphArtifactsUseOneTemplateWithConditionalCritic(t *testing.T) {
	_, simple, err := buildGraphArtifacts(graphFixtureIntent(), graphFixtureAcceptance(), contract.ScopeProposal{}, false)
	if err != nil {
		t.Fatal(err)
	}
	_, complex, err := buildGraphArtifacts(graphFixtureIntent(), graphFixtureAcceptance(), contract.ScopeProposal{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if graph.HashJSONOrEmpty(simple) != graph.HashJSONOrEmpty(complex) {
		t.Fatal("complexity changed fixed graph template")
	}
	foundCritic := false
	foundMemoryRecall := false
	foundReflector := false
	for _, node := range simple.Nodes {
		if node.Kind == graph.NodeCritic {
			foundCritic = true
		}
		if node.Kind == graph.NodeMemoryRecall {
			foundMemoryRecall = true
		}
		if node.ID == "reflection" && node.Kind == graph.NodeMetaCheck && node.Role == graph.RoleCritic {
			foundReflector = true
		}
	}
	if !foundCritic || !foundMemoryRecall || !foundReflector {
		t.Fatalf("fixed graph omitted governed nodes: critic=%t reflection=%t memory=%t", foundCritic, foundReflector, foundMemoryRecall)
	}
	if err := graph.ValidateTemplate(complex); err != nil {
		t.Fatal(err)
	}
}
