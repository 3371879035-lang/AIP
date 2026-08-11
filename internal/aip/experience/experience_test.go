package experience

import (
	"path/filepath"
	"testing"
	"time"
)

func fixedEpisode(id, revision, repository string, verified bool) MemoryEpisode {
	return MemoryEpisode{
		ID:             id,
		ProjectKey:     "example-project",
		TaskRevision:   revision,
		RepositoryHash: repository,
		Goal:           "keep retry behavior stable",
		Facts: []MemoryFact{{
			ID: "fact-" + id, Statement: "the retry limit is configured in policy.go", EvidenceIDs: []string{"evidence-" + id},
		}},
		Attributions: []Attribution{{
			ID: "attribution-" + id, Statement: "the failure came from retry boundary handling", EvidenceIDs: []string{"evidence-" + id},
		}},
		Actions:       []Action{{ID: "action-" + id, Summary: "run the focused retry regression", EvidenceIDs: []string{"evidence-" + id}}},
		Outcome:       Outcome{Summary: "focused regression passed", HarnessVerified: verified, EvidenceIDs: []string{"evidence-" + id}},
		Applicability: []string{"retry policy", "Go project"},
		CreatedAt:     time.Date(2026, 8, 4, 12, 0, 0, 0, time.UTC),
	}
}

func TestStoreAppendsImmutableEpisodeWithSeparatedFactsAndAttributions(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "experience"))
	want := fixedEpisode("episode-1", "revision-1", "repo-1", true)
	got, err := store.AppendEpisode(want)
	if err != nil {
		t.Fatal(err)
	}
	if got.ProvenanceHash == "" {
		t.Fatal("episode has no provenance hash")
	}
	if len(got.Facts) != 1 || len(got.Attributions) != 1 {
		t.Fatalf("facts and attributions were not preserved separately: %#v", got)
	}
	if _, err := store.AppendEpisode(want); err == nil {
		t.Fatal("duplicate episode id was accepted")
	}
	episodes, err := store.Episodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(episodes) != 1 || episodes[0].ID != want.ID {
		t.Fatalf("episodes = %#v", episodes)
	}
}

func TestReconstructComparesSourceStateAndRejectsInvalidatedExperience(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "experience"))
	episode := fixedEpisode("episode-1", "revision-1", "repo-1", true)
	if _, err := store.AppendEpisode(episode); err != nil {
		t.Fatal(err)
	}

	same, err := store.Reconstruct(MemoryQuery{ProjectKey: "example-project", Goal: episode.Goal, Current: SourceState{TaskRevision: "revision-1", RepositoryHash: "repo-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(same.Candidates) != 1 || same.Candidates[0].SuggestedUse != UseAdopt {
		t.Fatalf("same-state reconstruction = %#v", same)
	}

	changed, err := store.Reconstruct(MemoryQuery{ProjectKey: "example-project", Goal: episode.Goal, Current: SourceState{TaskRevision: "revision-2", RepositoryHash: "repo-2"}})
	if err != nil {
		t.Fatal(err)
	}
	if changed.Candidates[0].SuggestedUse != UseAdapt || len(changed.Candidates[0].Differences) == 0 {
		t.Fatalf("changed-state reconstruction = %#v", changed.Candidates[0])
	}

	if _, err := store.AppendInvalidation(Invalidation{ID: "invalid-1", EpisodeID: episode.ID, Reason: "retry policy replaced", EvidenceIDs: []string{"evidence-invalid"}}); err != nil {
		t.Fatal(err)
	}
	invalidated, err := store.Reconstruct(MemoryQuery{ProjectKey: "example-project", Goal: episode.Goal, Current: SourceState{TaskRevision: "revision-1", RepositoryHash: "repo-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if invalidated.Candidates[0].SuggestedUse != UseReject {
		t.Fatalf("invalidated reconstruction = %#v", invalidated.Candidates[0])
	}
}

func TestPromotionRequiresEvidenceForProceduresAndNeverAutoPromotesGlobal(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "experience"))
	first := fixedEpisode("episode-1", "revision-1", "repo-1", true)
	second := fixedEpisode("episode-2", "revision-2", "repo-2", true)
	if _, err := store.AppendEpisode(first); err != nil {
		t.Fatal(err)
	}

	fact, err := store.Promote(PromotionRequest{ID: "promote-fact", Kind: PromotionProjectFact, EpisodeIDs: []string{first.ID}, Summary: "retry limit location"})
	if err != nil {
		t.Fatal(err)
	}
	if fact.Status != PromotionPromoted {
		t.Fatalf("project fact promotion = %#v", fact)
	}

	procedure, err := store.Promote(PromotionRequest{ID: "promote-procedure-1", Kind: PromotionProcedure, EpisodeIDs: []string{first.ID}, Summary: "run retry regression before editing"})
	if err != nil {
		t.Fatal(err)
	}
	if procedure.Status != PromotionCandidate {
		t.Fatalf("single procedure promotion = %#v", procedure)
	}
	if _, err := store.AppendEpisode(second); err != nil {
		t.Fatal(err)
	}
	procedure, err = store.Promote(PromotionRequest{ID: "promote-procedure-2", Kind: PromotionProcedure, EpisodeIDs: []string{first.ID, second.ID}, Summary: "run retry regression before editing"})
	if err != nil {
		t.Fatal(err)
	}
	if procedure.Status != PromotionPromoted {
		t.Fatalf("independent procedure promotion = %#v", procedure)
	}

	global, err := store.Promote(PromotionRequest{ID: "promote-global", Kind: PromotionProcedure, Scope: ScopeGlobal, EpisodeIDs: []string{first.ID, second.ID}, Summary: "global procedure"})
	if err != nil {
		t.Fatal(err)
	}
	if global.Status != PromotionCandidate {
		t.Fatalf("global automatic promotion = %#v", global)
	}
}

func TestMemoryUseReceiptsAreAppendOnlyAndRecordHelpfulness(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "experience"))
	episode := fixedEpisode("episode-1", "revision-1", "repo-1", true)
	if _, err := store.AppendEpisode(episode); err != nil {
		t.Fatal(err)
	}
	receipt := MemoryUseReceipt{
		ID: "use-1", EpisodeID: episode.ID, Decision: UsePartial,
		Reason: "the controlled treatment recovered while the no-memory baseline failed", Helpfulness: Helped,
		Comparison: pairedMemoryComparison(episode.ID, false, true),
	}
	if _, err := store.RecordUse(receipt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordUse(receipt); err == nil {
		t.Fatal("duplicate memory use receipt was accepted")
	}
	receipts, err := store.UseReceipts()
	if err != nil {
		t.Fatal(err)
	}
	if len(receipts) != 1 || receipts[0].Helpfulness != Helped {
		t.Fatalf("use receipts = %#v", receipts)
	}
}

func TestMemoryUseCannotClaimHelpfulnessWithoutComparablePair(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "experience"))
	episode := fixedEpisode("episode-1", "revision-1", "repo-1", true)
	if _, err := store.AppendEpisode(episode); err != nil {
		t.Fatal(err)
	}
	unsupported := MemoryUseReceipt{ID: "unsupported", EpisodeID: episode.ID, Decision: UseAdopt, Reason: "one run passed", Helpfulness: Helped}
	if _, err := store.RecordUse(unsupported); err == nil {
		t.Fatal("unpaired run was allowed to claim that memory helped")
	}
	mismatched := MemoryUseReceipt{
		ID: "mismatched", EpisodeID: episode.ID, Decision: UseAdopt, Reason: "different task pair", Helpfulness: Helped,
		Comparison: pairedMemoryComparison(episode.ID, false, true),
	}
	mismatched.Comparison.Treatment.TaskHash = "different-task"
	if _, err := store.RecordUse(mismatched); err == nil {
		t.Fatal("non-comparable pair was allowed to claim that memory helped")
	}
}

func TestAssessPairedMemoryUseDistinguishesHelpedMisledAndNeutral(t *testing.T) {
	for _, item := range []struct {
		name                string
		baseline, treatment bool
		want                Helpfulness
	}{
		{name: "helped", baseline: false, treatment: true, want: Helped},
		{name: "misled", baseline: true, treatment: false, want: Misled},
		{name: "neutral-pass", baseline: true, treatment: true, want: Neutral},
		{name: "neutral-fail", baseline: false, treatment: false, want: Neutral},
	} {
		t.Run(item.name, func(t *testing.T) {
			comparison := pairedMemoryComparison("episode-1", item.baseline, item.treatment)
			got, err := AssessMemoryComparison(comparison, "episode-1")
			if err != nil || got != item.want {
				t.Fatalf("assessment=%q want=%q err=%v", got, item.want, err)
			}
		})
	}
}

func pairedMemoryComparison(episodeID string, baselineVerified, treatmentVerified bool) *MemoryComparisonEvidence {
	base := PairedRunEvidence{
		TaskHash: "task", RevisionHash: "revision", RepositoryHash: "repository",
		ExecutionHash: "execution", ModelIdentityHash: "model", Attempts: 1,
		EvidenceIDs: []string{"baseline-receipt"}, HarnessVerified: baselineVerified,
	}
	treatment := base
	treatment.EvidenceIDs = []string{"treatment-receipt"}
	treatment.MemoryEpisodeIDs = []string{episodeID}
	treatment.HarnessVerified = treatmentVerified
	return &MemoryComparisonEvidence{Baseline: base, Treatment: treatment}
}

func TestProjectContextExcludesRejectedMemoryAndKeepsFactsSeparate(t *testing.T) {
	accepted := fixedEpisode("accepted", "rev-a", "repo-a", true)
	rejected := fixedEpisode("rejected", "rev-b", "repo-b", true)
	context := ProjectContext(MemoryReview{Candidates: []MemoryCandidate{
		{Episode: accepted, SuggestedUse: UseAdapt, Differences: []string{"repository_hash_changed"}},
		{Episode: rejected, SuggestedUse: UseReject},
	}}, 3)
	if len(context.Records) != 1 || context.Records[0].EpisodeID != "accepted" || len(context.Records[0].Facts) == 0 || len(context.Records[0].Attributions) != 1 {
		t.Fatalf("projection did not preserve the bounded fact/attribution split: %+v", context)
	}
}

func TestReconstructFindsRelatedChineseExperience(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "experience"))
	episode := fixedEpisode("episode-zh", "revision-1", "repo-1", true)
	episode.Goal = "修复登录重试策略"
	episode.Applicability = []string{"登录重试", "Go 项目"}
	if _, err := store.AppendEpisode(episode); err != nil {
		t.Fatal(err)
	}
	review, err := store.Reconstruct(MemoryQuery{
		ProjectKey: "example-project", Goal: "调整登录重试次数",
		Current: SourceState{TaskRevision: "revision-1", RepositoryHash: "repo-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(review.Candidates) != 1 || review.Candidates[0].SuggestedUse != UseAdopt {
		t.Fatalf("Chinese reconstruction = %#v", review)
	}
}

func TestMemoryUseReceiptRecordsComparisonAndObservedOutcome(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "experience"))
	episode := fixedEpisode("episode-use", "revision-1", "repo-1", true)
	if _, err := store.AppendEpisode(episode); err != nil {
		t.Fatal(err)
	}
	receipt, err := store.RecordUse(MemoryUseReceipt{
		ID: "use-detail", EpisodeID: episode.ID, Decision: UseAdapt, Reason: "scope changed",
		CurrentDifferences: []string{"repository_hash_changed"}, ProjectedActionIDs: []string{"action-episode-use"},
		OutcomeEvidenceIDs: []string{"verification-receipt"}, Helpfulness: Unknown,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(receipt.CurrentDifferences) != 1 || len(receipt.ProjectedActionIDs) != 1 || len(receipt.OutcomeEvidenceIDs) != 1 {
		t.Fatalf("detailed use receipt = %#v", receipt)
	}
}
