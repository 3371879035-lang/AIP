package native

import (
	"path/filepath"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/experience"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/projectmemory"
	aipruntime "reasonix/internal/aip/runtime"
)

func experienceStoreForNativeTest(t *testing.T, store *aipruntime.SessionStore) (experience.Store, string) {
	t.Helper()
	home, projectRoot := store.ProjectMemoryScope()
	memoryStore, key, err := projectmemory.ExperienceStore(home, projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	return memoryStore, key
}

func TestRecordExperienceSeparatesFactsFromAttributionsAndPersistsFailures(t *testing.T) {
	store, err := aipruntime.NewSessionStore(t.TempDir(), "fix retry", filepath.Join(t.TempDir(), "project"))
	if err != nil {
		t.Fatal(err)
	}
	episode, err := recordExperience(store, graph.FrozenTask{
		Goal: "preserve retry behavior", Requirements: []string{"retry only retryable errors"}, WritePaths: []string{"retry.go"}, RevisionHash: "frozen-revision",
	}, "repository-before", []graph.Evidence{
		{ID: "fact-baseline", Kind: graph.EvidenceFact, Summary: "baseline test fails", Accepted: true},
		{ID: "hypothesis-timeout", Kind: graph.EvidenceHypothesis, Summary: "timeout branch is missing", Related: []string{"fact-baseline"}},
		{ID: "action-patch", Kind: graph.EvidenceAction, Summary: "worker changed retry.go", Related: []string{"fact-baseline"}},
	}, aipruntime.ExecutionResult{State: contract.StateNeedsHumanReview, StopReason: "checker-requested-repair", Receipt: aipruntime.VerificationReceipt{RequirementRevisionSHA256: "receipt-revision", HarnessVerified: false}})
	if err != nil {
		t.Fatal(err)
	}
	if episode.TaskRevision != "frozen-revision" || episode.Outcome.HarnessVerified || len(episode.Facts) != 1 || len(episode.Attributions) != 1 || len(episode.Actions) != 1 {
		t.Fatalf("unexpected episode: %+v", episode)
	}
	memoryStore, _ := experienceStoreForNativeTest(t, store)
	episodes, err := memoryStore.Episodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(episodes) != 1 || episodes[0].Outcome.Summary != "run stopped: checker-requested-repair" {
		t.Fatalf("stored episode = %+v", episodes)
	}
}

func TestRecordExperienceUsesOnlyHostEvidenceWhenNoFactsWereAdded(t *testing.T) {
	store, err := aipruntime.NewSessionStore(t.TempDir(), "fix parser", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	episode, err := recordExperience(store, graph.FrozenTask{Goal: "fix parser", RevisionHash: "revision"}, "repo", nil, aipruntime.ExecutionResult{Receipt: aipruntime.VerificationReceipt{HarnessVerified: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(episode.Facts) != 1 || episode.Facts[0].ID != "frozen-task" || !episode.Outcome.HarnessVerified {
		t.Fatalf("fallback evidence = %+v", episode)
	}
}

func TestReconstructExperienceUsesCurrentStateAndRecordsOnlyAdvisoryUse(t *testing.T) {
	store, err := aipruntime.NewSessionStore(t.TempDir(), "fix parser", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	memoryStore, projectKey := experienceStoreForNativeTest(t, store)
	if _, err := memoryStore.AppendEpisode(experience.MemoryEpisode{
		ID: "prior", ProjectKey: projectKey, TaskRevision: "old-revision", RepositoryHash: "old-repo", Goal: "fix parser",
		Facts:   []experience.MemoryFact{{ID: "fact", Statement: "old baseline failed", EvidenceIDs: []string{"baseline"}}},
		Outcome: experience.Outcome{Summary: "verified", HarnessVerified: true, EvidenceIDs: []string{"receipt"}},
	}); err != nil {
		t.Fatal(err)
	}
	review, projection, err := reconstructExperience(store, graph.FrozenTask{Goal: "fix parser", RevisionHash: "new-revision"}, "new-repo")
	if err != nil {
		t.Fatal(err)
	}
	if len(review.Candidates) != 1 || review.Candidates[0].SuggestedUse != experience.UseAdapt || len(projection.Records) != 1 {
		t.Fatalf("reconstruction did not compare source state: review=%+v projection=%+v", review, projection)
	}
	if err := recordExperienceUse(store, projection, aipruntime.ExecutionResult{Receipt: aipruntime.VerificationReceipt{HarnessVerified: true}}); err != nil {
		t.Fatal(err)
	}
	uses, err := memoryStore.UseReceipts()
	if err != nil {
		t.Fatal(err)
	}
	if len(uses) != 1 || uses[0].Helpfulness != experience.Unknown || uses[0].Decision != experience.UseAdapt || len(uses[0].CurrentDifferences) != 2 || len(uses[0].OutcomeEvidenceIDs) != 1 {
		t.Fatalf("memory use receipt overclaimed or missing: %+v", uses)
	}
}

func TestHistoricalExperienceRequiresAnExplicitCurrentUserRequest(t *testing.T) {
	task := graph.FrozenTask{TaskID: "task", Goal: "fix parser", RevisionHash: "revision"}
	if _, ok := historicalExperienceRequestFromUser("add a history panel for the parser", task); ok {
		t.Fatal("ordinary task wording silently enabled historical experience")
	}
	request, ok := historicalExperienceRequestFromUser("请参考以前的修复经验，再给出建议。", task)
	if !ok || request.Mode != graph.HistoricalSuggest || request.UserQuote != "参考以前" {
		t.Fatalf("explicit suggestion request = %+v, ok=%t", request, ok)
	}
	reuse, ok := historicalExperienceRequestFromUser("请沿用上次的方案，但重新验证。", task)
	if !ok || reuse.Mode != graph.HistoricalReuse || reuse.UserQuote != "沿用上次" {
		t.Fatalf("explicit reuse request = %+v, ok=%t", reuse, ok)
	}
}

func TestStripHistoricalExperienceDirectiveKeepsTaskSemanticsSeparate(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{
		{input: "修复 parser 的空输入。\n参考以前的经验", want: "修复 parser 的空输入。"},
		{input: "Fix parser empty input; refer to previous experience.", want: "Fix parser empty input"},
		{input: "沿用上次方案：修复 parser", want: "修复 parser"},
		{input: "修复 parser", want: "修复 parser"},
	} {
		if got := stripHistoricalExperienceDirective(test.input); got != test.want {
			t.Fatalf("stripHistoricalExperienceDirective(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestReusableHistoricalSuggestionsAreL1AdviceWithoutConfirmation(t *testing.T) {
	suggestions := []graph.HistoricalExperienceSuggestion{
		{RequestID: "suggest", EpisodeID: "unconfirmed", SuggestedUse: string(experience.UseAdapt), EvidenceIDs: []string{"memory-review"}, Mode: graph.HistoricalSuggest},
		{RequestID: "reuse-rejected", EpisodeID: "rejected", SuggestedUse: string(experience.UseReject), EvidenceIDs: []string{"memory-review"}, Mode: graph.HistoricalReuse, ReuseConfirmedByUser: true},
		{RequestID: "reuse", EpisodeID: "usable", SuggestedUse: string(experience.UseAdapt), EvidenceIDs: []string{"memory-review"}, Mode: graph.HistoricalReuse, ReuseConfirmedByUser: true},
	}
	usable := reusableHistoricalSuggestions(suggestions)
	if len(usable) != 2 || usable[0].EpisodeID != "unconfirmed" || usable[1].EpisodeID != "usable" {
		t.Fatalf("reusable historical suggestions = %#v", usable)
	}
}

func TestReconstructRequestedExperienceSuggestsBeforeItProjects(t *testing.T) {
	store, err := aipruntime.NewSessionStore(t.TempDir(), "fix parser", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	memoryStore, projectKey := experienceStoreForNativeTest(t, store)
	if _, err := memoryStore.AppendEpisode(experience.MemoryEpisode{
		ID: "prior", ProjectKey: projectKey, TaskRevision: "old-revision", RepositoryHash: "old-repo", Goal: "fix parser",
		Facts:   []experience.MemoryFact{{ID: "fact", Statement: "old baseline failed", EvidenceIDs: []string{"baseline"}}},
		Outcome: experience.Outcome{Summary: "verified", HarnessVerified: true, EvidenceIDs: []string{"receipt"}},
	}); err != nil {
		t.Fatal(err)
	}
	task := graph.FrozenTask{TaskID: "task", Goal: "fix parser", RevisionHash: "new-revision"}
	hash, err := task.Hash()
	if err != nil {
		t.Fatal(err)
	}
	suggest := graph.HistoricalExperienceRequest{ID: "request", TaskHash: hash, RevisionHash: task.RevisionHash, UserQuote: "参考以前", Query: task.Goal, Mode: graph.HistoricalSuggest}
	review, projection, suggestions, err := reconstructRequestedExperience(store, task, "new-repo", suggest)
	if err != nil {
		t.Fatal(err)
	}
	if len(review.Candidates) != 1 || len(suggestions) != 1 || len(projection.Records) != 0 || suggestions[0].ReuseConfirmedByUser {
		t.Fatalf("suggestion mode leaked history into execution: review=%+v projection=%+v suggestions=%+v", review, projection, suggestions)
	}
	reuse := suggest
	reuse.ID = "reuse"
	reuse.Mode = graph.HistoricalReuse
	_, projection, suggestions, err = reconstructRequestedExperience(store, task, "new-repo", reuse)
	if err != nil {
		t.Fatal(err)
	}
	if len(projection.Records) != 1 || len(suggestions) != 1 || !suggestions[0].ReuseConfirmedByUser {
		t.Fatalf("explicit reuse did not create an advisory projection: projection=%+v suggestions=%+v", projection, suggestions)
	}
}

func TestPersistRunExperienceRecordsFailedRunAndAdvisoryMemoryUse(t *testing.T) {
	store, err := aipruntime.NewSessionStore(t.TempDir(), "fix parser", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	memoryStore, projectKey := experienceStoreForNativeTest(t, store)
	if _, err := memoryStore.AppendEpisode(experience.MemoryEpisode{
		ID: "prior", ProjectKey: projectKey, TaskRevision: "old", RepositoryHash: "old-repo", Goal: "fix parser",
		Facts:   []experience.MemoryFact{{ID: "fact", Statement: "prior fact", EvidenceIDs: []string{"evidence"}}},
		Outcome: experience.Outcome{Summary: "verified", HarnessVerified: true, EvidenceIDs: []string{"receipt"}},
	}); err != nil {
		t.Fatal(err)
	}
	result := aipruntime.ExecutionResult{
		State: contract.StateNeedsHumanReview, StopReason: "l1-stop",
		Receipt: aipruntime.VerificationReceipt{State: contract.StateNeedsHumanReview, StopReason: "l1-stop"},
	}

	if err := persistRunExperience(store, graph.FrozenTask{Goal: "fix parser", RevisionHash: "new"}, "new-repo", nil, result); err != nil {
		t.Fatal(err)
	}

	episodes, err := memoryStore.Episodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(episodes) != 2 || episodes[1].Outcome.Summary != "run stopped: l1-stop" {
		t.Fatalf("failed run was not retained as experience: %+v", episodes)
	}
	uses, err := memoryStore.UseReceipts()
	if err != nil {
		t.Fatal(err)
	}
	if len(uses) != 0 {
		t.Fatalf("archiving a run inferred an automatic historical use: %+v", uses)
	}
}
