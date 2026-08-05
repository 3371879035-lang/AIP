package native

import (
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

func TestResponsibilityContextsShareOneFrozenTaskAndHideValidationInternals(t *testing.T) {
	task := graph.FrozenTask{
		TaskID: "task-1", Goal: "change one thing", Requirements: []string{"the result changes"},
		Acceptance: []graph.AcceptanceItem{{ID: "accept", Requirement: "the result changes", Expected: "changed"}},
	}
	contexts, err := buildResponsibilityContexts(task, graph.Foundational, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(contexts) != 3 {
		t.Fatalf("contexts=%d, want 3", len(contexts))
	}
	wantHash, err := task.Hash()
	if err != nil {
		t.Fatal(err)
	}
	for _, context := range contexts {
		if context.TaskHash != wantHash || context.Profile != graph.Foundational {
			t.Fatalf("unexpected responsibility context: %#v", context)
		}
	}
	if containsEvidence(contexts[2].EvidenceIDs, "hidden-overlay") || containsEvidence(contexts[2].EvidenceIDs, "checker-transcript") {
		t.Fatalf("L3 received hidden validation evidence: %#v", contexts[2])
	}
	if !containsEvidence(contexts[1].EvidenceIDs, "pre-reflection") {
		t.Fatalf("L2 reflection evidence missing: %#v", contexts[1])
	}
	if !containsEvidence(contexts[1].EvidenceIDs, "method-graph-proposal") {
		t.Fatalf("L2 method graph evidence missing: %#v", contexts[1])
	}
}

func TestCoordinatorDefaultsToGuidedProfile(t *testing.T) {
	if got := (&Coordinator{}).userProfile(); got != graph.Guided {
		t.Fatalf("profile=%q, want guided", got)
	}
}

func TestCoordinatorDerivesRoleProfileFromFrozenExplanationLevel(t *testing.T) {
	coordinator := &Coordinator{}
	for _, test := range []struct {
		level contract.ExplanationLevel
		want  graph.UserProfile
	}{
		{contract.ExplanationConcise, graph.Concise},
		{contract.ExplanationGuided, graph.Guided},
		{contract.ExplanationFoundational, graph.Foundational},
	} {
		if got := coordinator.profileForIntent(contract.IntentDraft{ExplanationLevel: test.level}); got != test.want {
			t.Fatalf("explanation level %q profile = %q, want %q", test.level, got, test.want)
		}
	}
	coordinator.Profile = graph.Guided
	if got := coordinator.profileForIntent(contract.IntentDraft{ExplanationLevel: contract.ExplanationFoundational}); got != graph.Guided {
		t.Fatalf("explicit profile override = %q, want guided", got)
	}
}

func containsEvidence(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
