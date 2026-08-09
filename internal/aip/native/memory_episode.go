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
