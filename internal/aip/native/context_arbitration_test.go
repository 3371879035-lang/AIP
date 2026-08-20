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

func TestArbitrateResponsibilitiesKeepsDeliveryPreferenceInsideL1(t *testing.T) {
	task := graph.FrozenTask{TaskID: "task", Goal: "fix parser", Requirements: []string{"fix parser"}, RevisionHash: "revision", WritePaths: []string{"parser.go"}, Commands: []string{"go-test"}, Acceptance: []graph.AcceptanceItem{{ID: "a", Requirement: "fix parser", Kind: "command", Expected: "pass"}}}
	preference := feedback.PreferenceCandidate{ID: "concise", EpisodeIDs: []string{"feedback-1"}, Statement: "keep delivery explanations concise", Scope: feedback.ScopeProject, State: feedback.CandidateTentative}
	views, err := arbitrateResponsibilities(task, graph.TaskVector{}, graph.AssuranceA1, nil, experience.MemoryReview{}, preference)
	if err != nil {
		t.Fatal(err)
	}
	contains := func(view graph.ContextArbitrationView) bool {
		for _, item := range append(view.Focal, view.Ambient...) {
			if item.Bank == graph.ContextPreference && item.ID == "context-preference-concise" {
				return true
			}
		}
		return false
	}
	if !contains(views.L1) {
		t.Fatalf("delivery preference missing from L1 context: %#v", views.L1)
	}
	if contains(views.L2) || contains(views.L3) {
		t.Fatalf("delivery preference leaked beyond L1: L2=%#v L3=%#v", views.L2, views.L3)
	}
}

func TestArbitrateResponsibilitiesLimitsWorkflowPreferenceToL1AndL2(t *testing.T) {
	task := graph.FrozenTask{TaskID: "task", Goal: "fix parser", Requirements: []string{"fix parser"}, RevisionHash: "revision", WritePaths: []string{"parser.go"}, Commands: []string{"go-test"}, Acceptance: []graph.AcceptanceItem{{ID: "a", Requirement: "fix parser", Kind: "command", Expected: "pass"}}}
	preference := feedback.PreferenceCandidate{ID: "questions", EpisodeIDs: []string{"feedback-1"}, Statement: "ask one value question at a time", Kind: feedback.PreferenceWorkflow, Scope: feedback.ScopeProject, State: feedback.CandidateTentative}
	views, err := arbitrateResponsibilities(task, graph.TaskVector{}, graph.AssuranceA2, nil, experience.MemoryReview{}, preference)
	if err != nil {
		t.Fatal(err)
	}
	contains := func(view graph.ContextArbitrationView) bool {
		for _, item := range append(view.Focal, view.Ambient...) {
			if item.ID == "context-preference-questions" {
				return true
			}
		}
		return false
	}
	if !contains(views.L1) || !contains(views.L2) || contains(views.L3) {
		t.Fatalf("workflow preference visibility = L1:%t L2:%t L3:%t", contains(views.L1), contains(views.L2), contains(views.L3))
	}
}

func TestArbitrateResponsibilitiesRequiresExplicitHistoryForRoleProjection(t *testing.T) {
	task := graph.FrozenTask{TaskID: "task", Goal: "fix parser", Requirements: []string{"fix parser"}, RevisionHash: "revision", WritePaths: []string{"parser.go"}, Commands: []string{"go-test"}, Acceptance: []graph.AcceptanceItem{{ID: "a", Requirement: "fix parser", Kind: "command", Expected: "pass"}}}
	review := experience.MemoryReview{Candidates: []experience.MemoryCandidate{{
		Episode: experience.MemoryEpisode{ID: "prior", Facts: []experience.MemoryFact{{ID: "fact", Statement: "prior approach", EvidenceIDs: []string{"evidence"}}}}, SuggestedUse: experience.UseAdapt,
	}}}
	views, err := arbitrateResponsibilities(task, graph.TaskVector{}, graph.AssuranceA2, nil, review)
	if err != nil {
		t.Fatal(err)
	}
	containsHistory := func(view graph.ContextArbitrationView) bool {
		for _, item := range append(view.Focal, view.Ambient...) {
			if strings.Contains(item.ID, "explicit-history") {
				return true
			}
		}
		return false
	}
	if containsHistory(views.L1) || containsHistory(views.L2) || containsHistory(views.L3) {
		t.Fatalf("automatic memory review leaked into role context: %#v", views)
	}

	suggestion := graph.HistoricalExperienceSuggestion{
		RequestID: "history-request", EpisodeID: "prior", SuggestedUse: string(experience.UseAdapt), Facts: []string{"prior approach"},
		EvidenceIDs: []string{"memory-review"}, Mode: graph.HistoricalSuggest,
	}
	views, err = arbitrateResponsibilitiesWithHistory(task, graph.TaskVector{}, graph.AssuranceA2, nil, review, []graph.HistoricalExperienceSuggestion{suggestion}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if containsHistory(views.L1) || containsHistory(views.L2) || containsHistory(views.L3) {
		t.Fatalf("unconfirmed history escaped the L1 Ask boundary: L1:%t L2:%t L3:%t", containsHistory(views.L1), containsHistory(views.L2), containsHistory(views.L3))
	}

	suggestion.Mode = graph.HistoricalReuse
	suggestion.ReuseConfirmedByUser = true
	views, err = arbitrateResponsibilitiesWithHistory(task, graph.TaskVector{}, graph.AssuranceA2, nil, review, []graph.HistoricalExperienceSuggestion{suggestion}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !containsHistory(views.L1) || !containsHistory(views.L2) || !containsHistory(views.L3) {
		t.Fatalf("confirmed reuse did not become an advisory shared-memory projection: %#v", views)
	}

	suggestion.SuggestedUse = string(experience.UseReject)
	views, err = arbitrateResponsibilitiesWithHistory(task, graph.TaskVector{}, graph.AssuranceA2, nil, review, []graph.HistoricalExperienceSuggestion{suggestion}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if containsHistory(views.L1) || containsHistory(views.L2) || containsHistory(views.L3) {
		t.Fatalf("rejected history escaped the role projection guard: %#v", views)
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

func TestArbitrateResponsibilitiesSharesLeaseStatusOnlyWithL1AndL2(t *testing.T) {
	task := graph.FrozenTask{TaskID: "task", Goal: "fix parser", Requirements: []string{"fix parser"}, RevisionHash: "revision", WritePaths: []string{"parser.go"}, Commands: []string{"go-test"}, Acceptance: []graph.AcceptanceItem{{ID: "a", Requirement: "fix parser", Kind: "command", Expected: "pass"}}}
	taskHash, err := task.Hash()
	if err != nil {
		t.Fatal(err)
	}
	lease := graph.CapabilityLease{
		Version: graph.CapabilityLeaseVersion, ID: "lease-inspector", TaskHash: taskHash, RevisionHash: "revision",
		Candidate:     graph.CapabilityCandidate{ID: "official-inspector", Source: graph.SourceSkill, Repository: "https://github.com/example/inspector", Commit: "abc123", SHA256: strings.Repeat("a", 64), License: "MIT", Policy: graph.AutoReadOnly},
		ToolchainPath: "D:/toolchains/aip-capability-leases/task/inspector", ExpiresAfterNode: "deliver", Status: graph.CapabilityLeaseActive,
		Receipt: &graph.CapabilityReceipt{CandidateID: "official-inspector", Version: "abc123", ToolchainPath: "D:/toolchains/aip-capability-leases/task/inspector", ArtifactSHA256: strings.Repeat("a", 64), ContentSHA256: strings.Repeat("b", 64), Files: []string{"SKILL.md"}, Enabled: true, Observed: []string{"metadata-validated"}},
	}
	views, err := arbitrateResponsibilitiesWithHistory(task, graph.TaskVector{}, graph.AssuranceA2, nil, experience.MemoryReview{}, nil, &capabilityLeaseResolution{Request: graph.CapabilityLeaseRequest{TaskHash: taskHash, RevisionHash: "revision"}, Status: "active-read-only", Lease: &lease})
	if err != nil {
		t.Fatal(err)
	}
	contains := func(view graph.ContextArbitrationView) bool {
		for _, item := range append(view.Focal, view.Ambient...) {
			if item.ID == "context-capability-lease" {
				return true
			}
		}
		return false
	}
	if !contains(views.L1) || !contains(views.L2) || contains(views.L3) {
		t.Fatalf("capability lease leaked or was hidden from its governing roles: %#v", views)
	}
	for _, item := range append(views.L1.Focal, views.L1.Ambient...) {
		if item.ID == "context-capability-lease" && strings.Contains(item.Summary, lease.ToolchainPath) {
			t.Fatalf("internal capability path leaked into L1 context: %#v", item)
		}
	}
}

func TestArbitrateResponsibilitiesRejectsLeaseFromOtherTaskOrRevision(t *testing.T) {
	task := graph.FrozenTask{TaskID: "task", Goal: "fix parser", Requirements: []string{"fix parser"}, RevisionHash: "revision", WritePaths: []string{"parser.go"}, Commands: []string{"go-test"}, Acceptance: []graph.AcceptanceItem{{ID: "a", Requirement: "fix parser", Kind: "command", Expected: "pass"}}}
	lease := graph.CapabilityLease{
		Version: graph.CapabilityLeaseVersion, ID: "old-lease", TaskHash: "other-task", RevisionHash: "old-revision",
		Candidate:     graph.CapabilityCandidate{ID: "official-inspector", Source: graph.SourceSkill, Repository: "https://github.com/example/inspector", Commit: "abc123", SHA256: strings.Repeat("a", 64), License: "MIT", Policy: graph.AutoReadOnly},
		ToolchainPath: "D:/toolchains/aip-capability-leases/other/inspector", ExpiresAfterNode: "deliver", Status: graph.CapabilityLeasePreflight,
		Receipt: &graph.CapabilityReceipt{CandidateID: "official-inspector", ToolchainPath: "D:/toolchains/aip-capability-leases/other/inspector"},
	}
	views, err := arbitrateResponsibilitiesWithHistory(task, graph.TaskVector{}, graph.AssuranceA2, nil, experience.MemoryReview{}, nil, &capabilityLeaseResolution{Request: graph.CapabilityLeaseRequest{TaskHash: "other-task", RevisionHash: "old-revision"}, Status: "preflight-complete", Lease: &lease})
	if err != nil {
		t.Fatal(err)
	}
	for role, view := range map[string]graph.ContextArbitrationView{"L1": views.L1, "L2": views.L2, "L3": views.L3} {
		for _, item := range append(view.Focal, view.Ambient...) {
			if item.ID == "context-capability-lease" {
				t.Fatalf("%s received a capability lease from another task or revision: %#v", role, item)
			}
		}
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
