package native

import (
	"context"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/feedback"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/control"
	"reasonix/internal/memory"
)

func TestFeedbackCaptureRecordsRawReplyWithoutStartingOrChangingTask(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "project")
	store, _, err := feedbackStoreForTest(home, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendOffer(feedback.PendingFeedbackOffer{ID: "offer-1", TaskHash: "task", RevisionHash: "revision"}); err != nil {
		t.Fatal(err)
	}
	coordinator := &Coordinator{StoreHome: home}
	captured, err := coordinator.ObserveUserFeedback(context.Background(), control.AIPRunRequest{RawInput: "这次结果不满意，需要调整", WorkspaceRoot: root, SessionPath: "session"})
	if err != nil || !captured {
		t.Fatalf("captured=%v err=%v", captured, err)
	}
	episodes, err := store.Episodes()
	if err != nil || len(episodes) != 1 {
		t.Fatalf("episodes=%#v err=%v", episodes, err)
	}
	if episodes[0].RawText != "这次结果不满意，需要调整" || episodes[0].UserOutcome != feedback.OutcomeUnsatisfied {
		t.Fatalf("episode=%#v", episodes[0])
	}
	candidates, err := store.RevisionCandidates()
	if err != nil || len(candidates) != 1 {
		t.Fatalf("revision candidates=%#v err=%v", candidates, err)
	}
	if candidates[0].State != "needs_l1_confirmation" || candidates[0].RevisionHash != "revision" || candidates[0].FeedbackText != "这次结果不满意，需要调整" {
		t.Fatalf("revision candidate=%#v", candidates[0])
	}
	if _, pending, err := store.PendingOffer(); err != nil || pending {
		t.Fatalf("feedback did not consume offer: pending=%v err=%v", pending, err)
	}
}

func TestFeedbackCaptureIgnoresOrdinaryChat(t *testing.T) {
	coordinator := &Coordinator{StoreHome: t.TempDir()}
	captured, err := coordinator.ObserveUserFeedback(context.Background(), control.AIPRunRequest{RawInput: "解释一下这里为什么用 mutex", WorkspaceRoot: t.TempDir()})
	if err != nil || captured {
		t.Fatalf("captured=%v err=%v", captured, err)
	}
}

func TestFeedbackCaptureProjectsOnlyExplicitGlobalPreferenceToLockedReasonixMemory(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "project")
	store, _, err := feedbackStoreForTest(home, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendOffer(feedback.PendingFeedbackOffer{ID: "offer-global", TaskHash: "task", RevisionHash: "revision"}); err != nil {
		t.Fatal(err)
	}
	memoryStore := memory.Store{Dir: filepath.Join(t.TempDir(), "project-memory"), GlobalDir: filepath.Join(t.TempDir(), "global-memory")}
	coordinator := &Coordinator{StoreHome: home, MemoryStore: memoryStore}
	captured, err := coordinator.ObserveUserFeedback(context.Background(), control.AIPRunRequest{RawInput: "以后都使用简洁的交付说明", WorkspaceRoot: root, SessionPath: "session"})
	if err != nil || !captured {
		t.Fatalf("captured=%v err=%v", captured, err)
	}
	preferences, err := store.EffectivePreferences()
	if err != nil || len(preferences) != 1 || preferences[0].State != feedback.CandidateConfirmed || preferences[0].Scope != feedback.ScopeGlobal {
		t.Fatalf("preferences=%#v err=%v", preferences, err)
	}
	memories := memoryStore.ListAll()
	if len(memories) != 1 || !memories[0].Locked || memories[0].ManagedBy != "aip" || memories[0].SourceID != preferences[0].ID {
		t.Fatalf("AIP projection=%#v", memories)
	}
}

func TestFeedbackCaptureAppendsExplicitPreferenceOutcomeWithoutOverwritingUse(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "project")
	store, _, err := feedbackStoreForTest(home, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendOffer(feedback.PendingFeedbackOffer{ID: "offer-1", TaskHash: "task", RevisionHash: "revision"}); err != nil {
		t.Fatal(err)
	}
	preference, err := store.AppendPreference(feedback.PreferenceCandidate{ID: "concise", EpisodeIDs: []string{"feedback-older"}, Statement: "交付说明保持简洁", Scope: feedback.ScopeProject})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordPreferenceUse(feedback.PreferenceUseReceipt{ID: "use-l1", CandidateID: preference.ID, TaskHash: "task", RevisionHash: "revision", Decision: "presented to l1", ContextHash: "ctx", Outcome: feedback.UseUnknown, EvidenceIDs: []string{"feedback-older"}}); err != nil {
		t.Fatal(err)
	}
	coordinator := &Coordinator{StoreHome: home}
	captured, err := coordinator.ObserveUserFeedback(context.Background(), control.AIPRunRequest{RawInput: "交付说明很简洁，请保留这种做法，我很满意", WorkspaceRoot: root, SessionPath: "session"})
	if err != nil || !captured {
		t.Fatalf("captured=%v err=%v", captured, err)
	}
	uses, err := store.PreferenceUses()
	if err != nil || len(uses) != 2 {
		t.Fatalf("uses=%#v err=%v", uses, err)
	}
	if uses[0].Outcome != feedback.UseUnknown || uses[1].Outcome != feedback.UseHelped || uses[1].ContextHash != "ctx" {
		t.Fatalf("unexpected preference audit trail: %#v", uses)
	}
	if len(uses[1].EvidenceIDs) != 2 {
		t.Fatalf("outcome lost provenance: %#v", uses[1])
	}
}

func TestFeedbackCaptureDoesNotAttributeGenericSatisfactionToPreference(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "project")
	store, _, err := feedbackStoreForTest(home, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendOffer(feedback.PendingFeedbackOffer{ID: "offer-1", TaskHash: "task", RevisionHash: "revision"}); err != nil {
		t.Fatal(err)
	}
	preference, err := store.AppendPreference(feedback.PreferenceCandidate{ID: "concise", EpisodeIDs: []string{"feedback-older"}, Statement: "交付说明保持简洁", Scope: feedback.ScopeProject})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordPreferenceUse(feedback.PreferenceUseReceipt{ID: "use-l1", CandidateID: preference.ID, TaskHash: "task", RevisionHash: "revision", Decision: "presented to l1", ContextHash: "ctx", Outcome: feedback.UseUnknown, EvidenceIDs: []string{"feedback-older"}}); err != nil {
		t.Fatal(err)
	}
	coordinator := &Coordinator{StoreHome: home}
	captured, err := coordinator.ObserveUserFeedback(context.Background(), control.AIPRunRequest{RawInput: "代码功能符合要求，我很满意", WorkspaceRoot: root, SessionPath: "session"})
	if err != nil || !captured {
		t.Fatalf("captured=%v err=%v", captured, err)
	}
	uses, err := store.PreferenceUses()
	if err != nil || len(uses) != 1 || uses[0].Outcome != feedback.UseUnknown {
		t.Fatalf("generic satisfaction should remain unknown: %#v err=%v", uses, err)
	}
}

func feedbackStoreForTest(home, root string) (feedback.Store, string, error) {
	return aipruntime.FeedbackStoreFor(home, root)
}
