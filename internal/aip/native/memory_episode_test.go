package native

import (
	"path/filepath"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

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
	memoryStore, _, err := store.ExperienceStore()
	if err != nil {
		t.Fatal(err)
	}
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
