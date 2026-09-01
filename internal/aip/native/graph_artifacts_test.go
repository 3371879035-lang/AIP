package native

import (
	"slices"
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
	_, _, simple, err := buildGraphArtifacts(graphFixtureIntent(), graphFixtureAcceptance(), contract.ScopeProposal{}, false)
	if err != nil {
		t.Fatal(err)
	}
	_, _, complex, err := buildGraphArtifacts(graphFixtureIntent(), graphFixtureAcceptance(), contract.ScopeProposal{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if graph.HashJSONOrEmpty(simple) != graph.HashJSONOrEmpty(complex) {
		t.Fatal("complexity changed fixed graph template")
	}
	foundCritic := false
	foundReflector := false
	for _, node := range simple.Nodes {
		if node.Kind == graph.NodeCritic {
			foundCritic = true
		}
		if node.Kind == graph.NodeMemoryRecall {
			t.Fatal("ordinary fixed graph contains a dormant memory-recall node")
		}
		if node.ID == "reflection" && node.Kind == graph.NodeMetaCheck && node.Role == graph.RoleCritic {
			foundReflector = true
		}
	}
	if !foundCritic || !foundReflector {
		t.Fatalf("fixed graph omitted governed nodes: critic=%t reflection=%t", foundCritic, foundReflector)
	}
	if err := graph.ValidateTemplate(complex); err != nil {
		t.Fatal(err)
	}
}

func TestFrozenTaskHashIncludesConfirmedGuidanceDecisions(t *testing.T) {
	intent := graphFixtureIntent()
	intent.Decisions = []contract.GuidanceDecision{{
		QuestionID: "unknown-boundary", Selected: "archive after 365 unused days",
		Rationale: "the user confirmed the retention policy", EvidenceRefs: []string{"source:user-request"},
	}}
	first := frozenTaskSemantics(intent)
	intent.Decisions[0].Selected = "keep every record"
	second := frozenTaskSemantics(intent)

	if len(first.Decisions) != 1 || first.Decisions[0].Choice != "archive after 365 unused days" {
		t.Fatalf("frozen decisions = %#v", first.Decisions)
	}
	if graph.HashTaskSemantics(first) == graph.HashTaskSemantics(second) {
		t.Fatal("changing a confirmed guidance decision did not invalidate frozen task semantics")
	}
}

func TestBuildGraphArtifactsKeepsImplementationChoicesOutOfFrozenTask(t *testing.T) {
	task, execution, _, err := buildGraphArtifacts(
		graphFixtureIntent(),
		graphFixtureAcceptance(),
		contract.ScopeProposal{ReadPaths: []string{"README.md"}, CreatePaths: []string{"experiments/real/train.py"}, CommandIDs: []string{"real-smoke"}},
		false,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(task.Requirements) != 1 || task.Requirements[0] != "the result changes" {
		t.Fatalf("frozen task lost user semantics: %#v", task)
	}
	if !slices.Equal(execution.ReadPaths, []string{"README.md"}) || !slices.Equal(execution.CreatePaths, []string{"experiments/real/train.py"}) || !slices.Equal(execution.Commands, []string{"real-smoke"}) || len(execution.Acceptance) != 1 {
		t.Fatalf("execution contract lost model/host choices: %#v", execution)
	}
}

func TestGraphAcceptanceItemsBindRequirementIDsInsteadOfCriterionDisplayText(t *testing.T) {
	intent := contract.IntentDraft{Goal: "implement the bounded experiment", Requirements: []contract.IntentRequirement{
		{ID: "r1", Description: "implement the deterministic core"},
		{ID: "r2", Description: "report unsupported platform execution honestly"},
	}}
	acceptance := contract.AcceptanceBundle{Criteria: []contract.AcceptanceCriterion{{
		ID: "a1", RequirementIDs: []string{"r1", "r2"},
		Description: "the public unittest command passes", Kind: "command", CommandID: "test",
	}}}
	items := graphAcceptanceItems(intent, acceptance)
	if len(items) != 2 || items[0].Requirement != "implement the deterministic core" || items[1].Requirement != "report unsupported platform execution honestly" {
		t.Fatalf("acceptance items = %#v", items)
	}
	if _, _, _, err := buildGraphArtifacts(intent, acceptance, contract.ScopeProposal{}, false); err != nil {
		t.Fatalf("graph artifacts = %v", err)
	}
}
