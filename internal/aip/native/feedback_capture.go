package native

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/feedback"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/memory"
)

var _ control.AIPFeedbackObserver = (*Coordinator)(nil)

// ObserveUserFeedback records only a conservative, explicit reply to the
// latest delivery offer. It neither invokes a model nor changes a FrozenTask:
// the caller continues into the ordinary Reasonix L1 session afterwards.
func (c *Coordinator) ObserveUserFeedback(_ context.Context, req control.AIPRunRequest) (bool, error) {
	outcome, routes, matches := feedback.ClassifyReply(req.RawInput)
	if !matches {
		return false, nil
	}
	root := strings.TrimSpace(req.WorkspaceRoot)
	if root == "" {
		root = strings.TrimSpace(c.ProjectRoot)
	}
	if root == "" {
		return false, nil
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return false, err
	}
	home := c.experienceHome(c.linkedRunHome(req.SessionPath))
	store, _, err := aipruntime.FeedbackStoreFor(home, root)
	if err != nil {
		return false, err
	}
	offer, pending, err := store.PendingOffer()
	if err != nil || !pending {
		return false, err
	}
	episode, err := store.AppendEpisode(feedback.FeedbackEpisode{
		ID:           "feedback-episode-" + shortID(offer.ID+"\n"+req.RawInput),
		OfferID:      offer.ID,
		TaskHash:     offer.TaskHash,
		RevisionHash: offer.RevisionHash,
		DeliveryID:   offer.DeliveryID,
		RawText:      req.RawInput,
		Source:       "user",
		UserOutcome:  outcome,
	})
	if err != nil {
		return false, err
	}
	if err := reconcilePreferenceUseWithFeedback(store, offer, episode); err != nil {
		return false, err
	}
	if len(routes) > 0 {
		_, err = store.AppendRouting(feedback.FeedbackRoutingDecision{
			ID:        "feedback-routing-" + episode.ID,
			EpisodeID: episode.ID,
			Kinds:     routes,
			Reason:    "host captured an explicit feedback reply; normal L1 interpretation remains separate",
		})
		if err != nil {
			return false, err
		}
	}
	if includesFeedbackRoute(routes, feedback.RouteCurrentTask) {
		if _, err = store.AppendRevisionCandidate(feedback.RevisionCandidate{
			ID: "feedback-revision-" + episode.ID, EpisodeID: episode.ID,
			TaskHash: episode.TaskHash, RevisionHash: episode.RevisionHash, DeliveryID: episode.DeliveryID,
			SourceGoal: offer.SourceGoal, SourceRequirements: offer.SourceRequirements, SourceNonGoals: offer.SourceNonGoals,
			FeedbackText: episode.RawText,
			State:        "needs_l1_confirmation",
		}); err != nil {
			return false, err
		}
	}
	if statement, preferenceScope, explicitGlobal, ok := feedback.ExplicitPreference(req.RawInput); ok {
		candidate, candidateErr := store.AppendPreference(feedback.PreferenceCandidate{
			ID: "preference-" + shortID(episode.ID+"\n"+statement), EpisodeIDs: []string{episode.ID},
			Statement: statement, Scope: preferenceScope, ExplicitGlobal: explicitGlobal,
		})
		if candidateErr != nil {
			return false, candidateErr
		}
		if explicitGlobal {
			promotion, promotionErr := store.AppendPromotion(feedback.PreferencePromotionDecision{
				ID: "promotion-" + candidate.ID, CandidateID: candidate.ID, Status: feedback.PromotionConfirmed,
				Reason: "user explicitly authorized a cross-project preference", EvidenceIDs: []string{episode.ID},
			})
			if promotionErr != nil {
				return false, promotionErr
			}
			if projectionErr := c.projectConfirmedPreference(candidate, promotion); projectionErr != nil {
				return false, projectionErr
			}
		}
	}
	if c.Sink != nil {
		c.Sink.Emit(event.Event{Kind: event.Notice, Text: "已记录这次反馈；当前对话会继续由 L1 处理，冻结任务不会被自动修改。", Source: "aip-feedback"})
	}
	return true, nil
}

// reconcilePreferenceUseWithFeedback adds a new audit record for an explicit
// user judgement of a preference that L1 actually received. It never edits
// the original context receipt and deliberately leaves vague satisfaction as
// unknown rather than claiming that a preference caused the result.
func reconcilePreferenceUseWithFeedback(store feedback.Store, offer feedback.PendingFeedbackOffer, episode feedback.FeedbackEpisode) error {
	preferences, err := store.EffectivePreferences()
	if err != nil {
		return err
	}
	uses, err := store.PreferenceUses()
	if err != nil {
		return err
	}
	for _, preference := range preferences {
		outcome, decision, matched := feedback.ExplicitPreferenceUseOutcome(preference, episode.RawText, episode.UserOutcome)
		if !matched {
			continue
		}
		var prior *feedback.PreferenceUseReceipt
		for index := len(uses) - 1; index >= 0; index-- {
			use := uses[index]
			if use.CandidateID == preference.ID && use.TaskHash == offer.TaskHash && use.RevisionHash == offer.RevisionHash && use.Outcome == feedback.UseUnknown && use.Decision == "presented to l1" {
				copy := use
				prior = &copy
				break
			}
		}
		if prior == nil {
			continue
		}
		evidenceIDs := append(append([]string(nil), prior.EvidenceIDs...), episode.ID)
		if _, err := store.RecordPreferenceUse(feedback.PreferenceUseReceipt{
			ID:          "assessment-" + shortID(prior.ID+"\n"+episode.ID),
			CandidateID: preference.ID, TaskHash: prior.TaskHash, RevisionHash: prior.RevisionHash,
			Decision: decision, ContextHash: prior.ContextHash, Outcome: outcome, EvidenceIDs: evidenceIDs,
		}); err != nil {
			return err
		}
	}
	return nil
}

func includesFeedbackRoute(routes []feedback.RoutingKind, want feedback.RoutingKind) bool {
	for _, route := range routes {
		if route == want {
			return true
		}
	}
	return false
}

func (c *Coordinator) projectConfirmedPreference(candidate feedback.PreferenceCandidate, promotion feedback.PreferencePromotionDecision) error {
	if c.MemoryStore.Dir == "" && c.MemoryStore.GlobalDir == "" {
		return nil
	}
	if promotion.Status != feedback.PromotionConfirmed {
		return nil
	}
	sourceHash, err := contract.SHA256(struct {
		Candidate feedback.PreferenceCandidate         `json:"candidate"`
		Promotion feedback.PreferencePromotionDecision `json:"promotion"`
	}{candidate, promotion})
	if err != nil {
		return err
	}
	scope := memory.FactScopeProject
	if candidate.Scope == feedback.ScopeGlobal {
		scope = memory.FactScopeGlobal
	}
	_, err = c.MemoryStore.SaveWithOptions(memory.Memory{
		Name: "aip-preference-" + shortID(candidate.ID), Title: "AIP confirmed preference",
		Description: candidate.Statement, Type: memory.TypeFeedback, Scope: scope,
		ManagedBy: "aip", SourceID: candidate.ID, SourceHash: sourceHash, Locked: true,
		Body: fmt.Sprintf("%s\n\nAIP source: %s\nPromotion: %s", candidate.Statement, candidate.ID, promotion.ID),
	}, memory.SaveOptions{RequireCreate: true})
	return err
}
