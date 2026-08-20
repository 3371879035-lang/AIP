package native

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/experience"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

// recordExperience projects one completed AIP run into the cross-session
// experience store. It intentionally stores only evidence graph projections
// and harness outcomes: private role transcripts remain outside long-term
// memory and cannot later leak into another role's context.
func recordExperience(store *aipruntime.SessionStore, task graph.FrozenTask, repositoryHash string, evidence []graph.Evidence, result aipruntime.ExecutionResult) (experience.MemoryEpisode, error) {
	memoryStore, projectKey, err := store.ExperienceStore()
	if err != nil {
		return experience.MemoryEpisode{}, err
	}
	taskRevision := firstNonEmpty(task.RevisionHash, result.Receipt.RequirementRevisionSHA256, result.Receipt.SemanticSHA256)
	if strings.TrimSpace(repositoryHash) == "" {
		return experience.MemoryEpisode{}, fmt.Errorf("experience episode requires repository hash")
	}

	episode := experience.MemoryEpisode{
		ID:             "run-" + store.Status.SessionID,
		ProjectKey:     projectKey,
		TaskRevision:   taskRevision,
		RepositoryHash: strings.TrimSpace(repositoryHash),
		Goal:           task.Goal,
		Outcome: experience.Outcome{
			Summary:         outcomeSummary(result),
			HarnessVerified: result.Receipt.HarnessVerified,
			EvidenceIDs:     []string{"verification-receipt"},
		},
		Applicability: append(append([]string(nil), task.Requirements...), task.WritePaths...),
	}
	for _, item := range evidence {
		evidenceIDs := item.Related
		if len(evidenceIDs) == 0 {
			evidenceIDs = []string{item.ID}
		}
		switch item.Kind {
		case graph.EvidenceFact, graph.EvidenceObservation:
			if item.Accepted {
				episode.Facts = append(episode.Facts, experience.MemoryFact{ID: item.ID, Statement: item.Summary, EvidenceIDs: evidenceIDs})
			}
		case graph.EvidenceHypothesis:
			episode.Attributions = append(episode.Attributions, experience.Attribution{ID: item.ID, Statement: item.Summary, EvidenceIDs: evidenceIDs})
		case graph.EvidenceAction:
			episode.Actions = append(episode.Actions, experience.Action{ID: item.ID, Summary: item.Summary, EvidenceIDs: evidenceIDs})
		}
	}
	if len(episode.Facts) == 0 {
		// The frozen task is host-owned evidence and is always safe to retain.
		episode.Facts = append(episode.Facts, experience.MemoryFact{ID: "frozen-task", Statement: task.Goal, EvidenceIDs: []string{"frozen-task"}})
	}
	return memoryStore.AppendEpisode(episode)
}

func reconstructExperience(store *aipruntime.SessionStore, task graph.FrozenTask, repositoryHash string) (experience.MemoryReview, experience.ContextProjection, error) {
	memoryStore, projectKey, err := store.ExperienceStore()
	if err != nil {
		return experience.MemoryReview{}, experience.ContextProjection{}, err
	}
	revision := strings.TrimSpace(task.RevisionHash)
	if revision == "" || strings.TrimSpace(repositoryHash) == "" {
		return experience.MemoryReview{}, experience.ContextProjection{}, fmt.Errorf("experience reconstruction requires frozen revision and repository hash")
	}
	review, err := memoryStore.Reconstruct(experience.MemoryQuery{
		ProjectKey: projectKey, Goal: task.Goal,
		Current: experience.SourceState{TaskRevision: revision, RepositoryHash: repositoryHash},
	})
	if err != nil {
		return experience.MemoryReview{}, experience.ContextProjection{}, err
	}
	return review, experience.ProjectContext(review, 3), nil
}

// historicalExperienceRequestFromUser recognizes only clear, user-authored
// requests to inspect an earlier AIP run. This is a Host parser rather than a
// model decision: it keeps archived experience from silently becoming a
// workflow instruction merely because a task happens to mention history.
func historicalExperienceRequestFromUser(raw string, task graph.FrozenTask) (graph.HistoricalExperienceRequest, bool) {
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	type marker struct {
		text string
		mode graph.HistoricalExperienceMode
	}
	markers := []marker{
		{"沿用上次", graph.HistoricalReuse}, {"复用上次", graph.HistoricalReuse}, {"沿用之前", graph.HistoricalReuse}, {"复用之前", graph.HistoricalReuse},
		{"reuse previous", graph.HistoricalReuse}, {"use previous", graph.HistoricalReuse},
		{"参考以前", graph.HistoricalSuggest}, {"参考之前", graph.HistoricalSuggest}, {"参考过去", graph.HistoricalSuggest}, {"参考上次", graph.HistoricalSuggest}, {"参考历史", graph.HistoricalSuggest},
		{"refer to previous", graph.HistoricalSuggest}, {"use past experience", graph.HistoricalSuggest}, {"reference previous", graph.HistoricalSuggest},
	}
	for _, candidate := range markers {
		index := strings.Index(lower, candidate.text)
		if index < 0 {
			continue
		}
		taskHash, err := task.Hash()
		if err != nil {
			return graph.HistoricalExperienceRequest{}, false
		}
		quote := raw[index : index+len(candidate.text)]
		return graph.HistoricalExperienceRequest{
			ID:       "history-request-" + shortID(taskHash+"\n"+quote+"\n"+string(candidate.mode)),
			TaskHash: taskHash, RevisionHash: task.RevisionHash, UserQuote: quote, Query: task.Goal, Mode: candidate.mode,
		}, true
	}
	return graph.HistoricalExperienceRequest{}, false
}

// stripHistoricalExperienceDirective removes only a clearly-recognized
// top-level history command from the semantic task input. The unmodified user
// message remains the audit source for HistoricalExperienceRequest, so this
// never turns a model interpretation into authority. Without this split,
// "reference previous experience" would incorrectly change FrozenTaskHash for
// an otherwise identical programming request.
func stripHistoricalExperienceDirective(raw string) string {
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	markers := []string{
		"沿用上次方案", "复用上次方案", "沿用之前方案", "复用之前方案",
		"沿用上次", "复用上次", "沿用之前", "复用之前",
		"参考以前的经验", "参考之前的经验", "参考过去的经验", "参考上次的经验", "参考历史经验",
		"参考以前", "参考之前", "参考过去", "参考上次", "参考历史",
		"reuse previous experience", "use previous experience", "refer to previous experience", "reference previous experience", "use past experience",
		"reuse previous", "use previous", "refer to previous", "reference previous",
	}
	for _, marker := range markers {
		index := strings.Index(lower, marker)
		if index < 0 {
			continue
		}
		const separators = " \t\r\n,，;；.:：。"
		prefix := raw[:index]
		suffix := raw[index+len(marker):]
		// A directive appended on a separate line must not mutate the task's
		// own terminal punctuation. Remove punctuation only when it separates
		// substantive task text on both sides of the directive.
		if strings.TrimSpace(suffix) == "" {
			return strings.TrimSpace(prefix)
		}
		if strings.TrimSpace(prefix) == "" {
			return strings.TrimSpace(strings.TrimLeft(suffix, separators))
		}
		prefix = strings.TrimRight(prefix, separators)
		suffix = strings.TrimLeft(suffix, separators)
		cleaned := strings.TrimSpace(prefix + " " + suffix)
		return cleaned
	}
	return raw
}

// reusableHistoricalSuggestions is the last Host-side guard before an
// archived episode can enter a role ContextView. A request or an Ask prompt is
// not enough: reuse must be confirmed and the evidence review must not have
// rejected the episode. The complete suggestions remain in audit artifacts for
// L1's user-facing explanation.
func reusableHistoricalSuggestions(suggestions []graph.HistoricalExperienceSuggestion) []graph.HistoricalExperienceSuggestion {
	result := make([]graph.HistoricalExperienceSuggestion, 0, len(suggestions))
	for _, suggestion := range suggestions {
		if !suggestion.ReuseConfirmedByUser || suggestion.SuggestedUse == string(experience.UseReject) {
			continue
		}
		result = append(result, suggestion)
	}
	return result
}

// reconstructRequestedExperience performs a history lookup only after the
// caller has obtained a valid HistoricalExperienceRequest. Suggest mode stays
// L1-only; reuse mode is an explicit user authorization to create an advisory
// L2/L3 projection, never to inherit an old success state.
func reconstructRequestedExperience(store *aipruntime.SessionStore, task graph.FrozenTask, repositoryHash string, request graph.HistoricalExperienceRequest) (experience.MemoryReview, experience.ContextProjection, []graph.HistoricalExperienceSuggestion, error) {
	if err := request.Validate(); err != nil {
		return experience.MemoryReview{}, experience.ContextProjection{}, nil, err
	}
	review, projection, err := reconstructExperience(store, task, repositoryHash)
	if err != nil {
		return experience.MemoryReview{}, experience.ContextProjection{}, nil, err
	}
	suggestions := make([]graph.HistoricalExperienceSuggestion, 0, len(review.Candidates))
	for _, candidate := range review.Candidates {
		facts := make([]string, 0, len(candidate.Episode.Facts))
		for _, fact := range candidate.Episode.Facts {
			facts = append(facts, fact.Statement)
		}
		attributions := make([]string, 0, len(candidate.Episode.Attributions))
		for _, attribution := range candidate.Episode.Attributions {
			attributions = append(attributions, attribution.Statement)
		}
		actions := make([]string, 0, len(candidate.Episode.Actions))
		for _, action := range candidate.Episode.Actions {
			actions = append(actions, action.Summary)
		}
		limitations := append([]string(nil), candidate.Differences...)
		if candidate.SuggestedUse == experience.UseReject {
			limitations = append(limitations, "this historical episode is rejected by its invalidation or source-state evidence")
		}
		suggestions = append(suggestions, graph.HistoricalExperienceSuggestion{
			RequestID: request.ID, EpisodeID: candidate.Episode.ID, SuggestedUse: string(candidate.SuggestedUse),
			CurrentDifferences: candidate.Differences, Facts: facts, Attributions: attributions, Actions: actions,
			EvidenceIDs: []string{"memory-review", "memory-episode-" + candidate.Episode.ID}, Limitations: limitations,
			Mode: request.Mode, ReuseConfirmedByUser: request.Mode == graph.HistoricalReuse,
		})
	}
	if request.Mode != graph.HistoricalReuse {
		projection = experience.ContextProjection{Version: experience.Version}
	}
	return review, projection, suggestions, nil
}

func recordExperienceUse(store *aipruntime.SessionStore, context experience.ContextProjection, result aipruntime.ExecutionResult) error {
	if len(context.Records) == 0 {
		return nil
	}
	memoryStore, _, err := store.ExperienceStore()
	if err != nil {
		return err
	}
	for index, record := range context.Records {
		actionIDs := make([]string, 0, len(record.Actions))
		for _, action := range record.Actions {
			actionIDs = append(actionIDs, action.ID)
		}
		_, err := memoryStore.RecordUse(experience.MemoryUseReceipt{
			ID:                 fmt.Sprintf("use-%s-%02d", store.Status.SessionID, index+1),
			EpisodeID:          record.EpisodeID,
			Decision:           record.SuggestedUse,
			Reason:             "projected as advisory Builder context; Harness outcome does not prove causal helpfulness",
			CurrentDifferences: record.Differences,
			ProjectedActionIDs: actionIDs,
			OutcomeEvidenceIDs: memoryOutcomeEvidence(result),
			Helpfulness:        experience.Unknown,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// persistRunExperience closes the memory loop for every terminal run. A failed
// run is still an experience, and recalled memory must still receive an
// auditable use receipt. Helpfulness remains unknown until independent
// evidence supports a causal judgment.
func persistRunExperience(store *aipruntime.SessionStore, task graph.FrozenTask, repositoryHash string, evidence []graph.Evidence, context experience.ContextProjection, result aipruntime.ExecutionResult) {
	if episode, err := recordExperience(store, task, repositoryHash, evidence, result); err != nil {
		_, _ = store.WriteJSON("memory-episode-error.json", struct {
			Error string `json:"error"`
		}{Error: err.Error()})
		_ = store.Record("memory.episode.failed", "memory-episode-error.json", err.Error())
	} else {
		_, _ = store.WriteJSON("memory-episode.json", episode)
		_ = store.Record("memory.episode.appended", "memory-episode.json", episode.ID)
	}
	if err := recordExperienceUse(store, context, result); err != nil {
		_, _ = store.WriteJSON("memory-use-error.json", struct {
			Error string `json:"error"`
		}{Error: err.Error()})
		_ = store.Record("memory.use.failed", "memory-use-error.json", err.Error())
	}
}

func memoryOutcomeEvidence(result aipruntime.ExecutionResult) []string {
	if result.Receipt.HarnessVerified {
		return []string{"verification-receipt"}
	}
	if strings.TrimSpace(result.StopReason) != "" {
		return []string{"run-stop-reason"}
	}
	return []string{"execution-result"}
}

func outcomeSummary(result aipruntime.ExecutionResult) string {
	if result.Receipt.HarnessVerified {
		return "harness verified the frozen acceptance contract"
	}
	if strings.TrimSpace(result.StopReason) != "" {
		return "run stopped: " + strings.TrimSpace(result.StopReason)
	}
	return "run did not reach harness verification"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
