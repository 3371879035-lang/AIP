package feedback

import (
	"testing"
)

func TestFeedbackStorePreservesRawFeedbackSeparatelyFromRouting(t *testing.T) {
	store := NewStore(t.TempDir())
	episode, err := store.AppendEpisode(FeedbackEpisode{
		ID: "feedback-1", TaskHash: "task", RevisionHash: "revision", Source: "l1-session",
		RawText: "功能要改，但以后说明请更简洁", UserOutcome: OutcomePartial, EvidenceIDs: []string{"delivery"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if episode.ContentHash == "" || episode.RawText != "功能要改，但以后说明请更简洁" {
		t.Fatalf("raw feedback was not preserved: %#v", episode)
	}
	if _, err := store.AppendRouting(FeedbackRoutingDecision{ID: "route-1", EpisodeID: episode.ID, Kinds: []RoutingKind{RouteCurrentTask, RoutePreference}, Reason: "mixed response"}); err != nil {
		t.Fatal(err)
	}
	stored, err := store.Episodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].RawText != episode.RawText {
		t.Fatalf("routing mutated raw feedback: %#v", stored)
	}
}

func TestPreferenceScopeAndOptimizationGates(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, err := store.AppendPreference(PreferenceCandidate{ID: "global", EpisodeIDs: []string{"e1"}, Statement: "always be concise", Scope: ScopeGlobal}); err == nil {
		t.Fatal("global preference without explicit authorization was accepted")
	}
	pref, err := store.AppendPreference(PreferenceCandidate{ID: "project", EpisodeIDs: []string{"e1"}, Statement: "show concise delivery summaries", Scope: ScopeProject})
	if err != nil || pref.State != CandidateTentative {
		t.Fatalf("project preference rejected: %#v %v", pref, err)
	}
	if _, err := store.EnqueueOptimization(OptimizationRequest{ID: "small", Classification: "prompt", EpisodeIDs: []string{"e1", "e2"}, TaskHashes: []string{"t1"}, Summary: "too little evidence"}); err == nil {
		t.Fatal("optimization bypassed recurrence gate")
	}
	request, err := store.EnqueueOptimization(OptimizationRequest{ID: "enough", Classification: "prompt", EpisodeIDs: []string{"e1", "e2", "e3"}, TaskHashes: []string{"t1", "t2"}, Summary: "candidate only"})
	if err != nil || request.CostApproved || request.ActionApproved {
		t.Fatalf("candidate optimization should not execute: %#v %v", request, err)
	}
}

func TestPreferenceUseReceiptsKeepRejectedOldPreferenceAuditable(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, err := store.RecordPreferenceUse(PreferenceUseReceipt{ID: "use-1", CandidateID: "old", TaskHash: "task", RevisionHash: "rev", Decision: "reject as stale", ContextHash: "ctx", Outcome: UseRejected, EvidenceIDs: []string{"frozen-task"}}); err != nil {
		t.Fatal(err)
	}
}

func TestPendingOfferIsConsumedOnlyByActualFeedback(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, err := store.AppendOffer(PendingFeedbackOffer{ID: "offer-1", TaskHash: "task", RevisionHash: "rev"}); err != nil {
		t.Fatal(err)
	}
	if offer, ok, err := store.PendingOffer(); err != nil || !ok || offer.ID != "offer-1" {
		t.Fatalf("pending offer=%#v ok=%v err=%v", offer, ok, err)
	}
	if _, err := store.AppendEpisode(FeedbackEpisode{ID: "episode-1", OfferID: "offer-1", TaskHash: "task", RevisionHash: "rev", Source: "l1", UserOutcome: OutcomeUnknown}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.PendingOffer(); err != nil || ok {
		t.Fatalf("feedback did not consume offer: ok=%v err=%v", ok, err)
	}
}

func TestPendingRevisionCandidateNeedsExplicitResolution(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, err := store.AppendRevisionCandidate(RevisionCandidate{ID: "revision-1", EpisodeID: "episode-1", TaskHash: "task", RevisionHash: "rev", State: "needs_l1_confirmation", FeedbackText: "please adjust"}); err != nil {
		t.Fatal(err)
	}
	if candidate, ok, err := store.PendingRevisionCandidate(); err != nil || !ok || candidate.ID != "revision-1" {
		t.Fatalf("pending candidate=%#v ok=%v err=%v", candidate, ok, err)
	}
	if _, err := store.AppendRevisionResolution(RevisionResolution{ID: "resolution-1", CandidateID: "revision-1", Decision: "confirmed", RunID: "run-2"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.PendingRevisionCandidate(); err != nil || ok {
		t.Fatalf("resolved candidate remained pending: ok=%v err=%v", ok, err)
	}
}

func TestEffectivePreferencesExcludeRejectedButKeepConfirmed(t *testing.T) {
	store := NewStore(t.TempDir())
	for _, candidate := range []PreferenceCandidate{
		{ID: "keep", EpisodeIDs: []string{"e"}, Statement: "keep concise", Scope: ScopeProject},
		{ID: "reject", EpisodeIDs: []string{"e"}, Statement: "avoid colors", Scope: ScopeProject},
	} {
		if _, err := store.AppendPreference(candidate); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.AppendPromotion(PreferencePromotionDecision{ID: "confirm", CandidateID: "keep", Status: PromotionConfirmed, Reason: "user confirmed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendPromotion(PreferencePromotionDecision{ID: "reject", CandidateID: "reject", Status: PromotionRejected, Reason: "not a stable preference"}); err != nil {
		t.Fatal(err)
	}
	values, err := store.EffectivePreferences()
	if err != nil || len(values) != 1 || values[0].ID != "keep" || values[0].State != CandidateConfirmed {
		t.Fatalf("effective preferences=%#v err=%v", values, err)
	}
}
