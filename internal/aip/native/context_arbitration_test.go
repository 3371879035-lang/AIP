package native

import (
	"strings"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/experience"
	"reasonix/internal/aip/feedback"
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

func TestArbitrateResponsibilitiesProjectsActivePreferenceWithoutChangingFrozenTask(t *testing.T) {
	task := graph.FrozenTask{TaskID: "task", Goal: "fix parser", Requirements: []string{"fix parser"}, RevisionHash: "revision", WritePaths: []string{"parser.go"}, Commands: []string{"go-test"}, Acceptance: []graph.AcceptanceItem{{ID: "a", Requirement: "fix parser", Kind: "command", Expected: "pass"}}}
	preference := feedback.PreferenceCandidate{ID: "concise", EpisodeIDs: []string{"feedback-1"}, Statement: "keep delivery explanations concise", Scope: feedback.ScopeProject, State: feedback.CandidateTentative}
	views, err := arbitrateResponsibilities(task, graph.TaskVector{}, graph.AssuranceA1, nil, experience.MemoryReview{}, preference)
	if err != nil {
		t.Fatal(err)
	}
	if views.L3.Hash == "" {
		t.Fatal("missing L3 context hash")
	}
	found := false
	for _, item := range append(views.L3.Focal, views.L3.Ambient...) {
		if item.Bank == graph.ContextPreference && item.ID == "context-preference-concise" {
			found = true
		}
	}
	if !found {
		t.Fatalf("preference missing from scoped context: %#v", views.L3)
	}
}

func TestArbitrateResponsibilitiesSharesCapabilityNeedOnlyWithL1AndL2(t *testing.T) {
	task := graph.FrozenTask{TaskID: "task", Goal: "fix parser", Requirements: []string{"fix parser"}, RevisionHash: "revision", WritePaths: []string{"parser.go"}, Commands: []string{"go-test"}, Acceptance: []graph.AcceptanceItem{{ID: "a", Requirement: "fix parser", Kind: "command", Expected: "pass"}}}
	method := &adapter.MethodGraphResult{CapabilityNeed: "compare official documentation for a read-only parser helper"}
	views, err := arbitrateResponsibilities(task, graph.TaskVector{}, graph.AssuranceA3, method, experience.MemoryReview{})
	if err != nil {
		t.Fatal(err)
	}
	contains := func(view graph.ContextArbitrationView) bool {
		for _, item := range append(view.Focal, view.Ambient...) {
			if item.ID == "context-capability-need" {
				return true
			}
		}
		return false
	}
	if !contains(views.L1) || !contains(views.L2) {
		t.Fatalf("capability need was not shared with L1/L2: %#v", views)
	}
	if contains(views.L3) {
		t.Fatalf("capability need leaked into L3 context: %#v", views.L3)
	}
}

func TestArbitrateResponsibilitiesExpandsOnlyForProtectedLongTaskContext(t *testing.T) {
	goal := strings.Repeat("preserve the bounded experiment contract ", 100)
	task := graph.FrozenTask{TaskID: "task", Goal: goal, Requirements: []string{"implement the experiment"}, RevisionHash: "revision", WritePaths: []string{"experiment.py"}, Commands: []string{"python-test"}, Acceptance: []graph.AcceptanceItem{{ID: "a", Requirement: "implement the experiment", Kind: "command", Expected: "pass"}}}
	views, err := arbitrateResponsibilities(task, graph.TaskVector{}, graph.AssuranceA3, nil, experience.MemoryReview{})
	if err != nil {
		t.Fatal(err)
	}
	if views.L3Receipt.Request.TokenBudget <= 380 {
		t.Fatalf("long protected goal did not reserve required context budget: %#v", views.L3Receipt.Request)
	}
	for _, item := range append(views.L3.Focal, views.L3.Ambient...) {
		if item.ID == "context-goal" {
			return
		}
	}
	t.Fatalf("protected goal missing from L3 view: %#v", views.L3)
}

func TestArbitrateResponsibilitiesKeepsFrozenRequirementsFocalForL1AndL2(t *testing.T) {
	task := graph.FrozenTask{
		TaskID: "task", Goal: "run the real platform experiment",
		Requirements: []string{
			"Use the existing pinned Docker image and the running Windows gamecore instead of installing host dependencies.",
			"Real training must complete; a synthetic fallback is not acceptable.",
		},
		NonGoals:     []string{"Do not install dependencies globally."},
		RevisionHash: "revision", WritePaths: []string{"experiments/real/train.py"}, Commands: []string{"real-smoke"},
		Acceptance: []graph.AcceptanceItem{{ID: "a", Requirement: "real training", Kind: "command", Expected: "pass"}},
	}
	views, err := arbitrateResponsibilities(task, graph.TaskVector{}, graph.AssuranceA3, nil, experience.MemoryReview{})
	if err != nil {
		t.Fatal(err)
	}
	for role, view := range map[string]graph.ContextArbitrationView{"L1": views.L1, "L2": views.L2} {
		joined := ""
		for _, item := range view.Focal {
			joined += "\n" + item.Summary
		}
		for _, want := range []string{"pinned Docker image", "synthetic fallback", "experiments/real/train.py", "Do not install dependencies globally"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("%s context lost frozen decision fact %q: %s", role, want, joined)
			}
		}
	}
}
