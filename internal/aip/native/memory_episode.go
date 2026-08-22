package native

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/experience"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/projectmemory"
	aipruntime "reasonix/internal/aip/runtime"
)

// recordExperience projects one completed AIP run into the cross-session
// experience store. It intentionally stores only evidence graph projections
// and harness outcomes: private role transcripts remain outside long-term
// memory and cannot later leak into another role's context.
func recordExperience(store *aipruntime.SessionStore, task graph.FrozenTask, repositoryHash string, evidence []graph.Evidence, result aipruntime.ExecutionResult) (experience.MemoryEpisode, error) {
	home, projectRoot := store.ProjectMemoryScope()
	memoryStore, projectKey, err := projectmemory.ExperienceStore(home, projectRoot)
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

// persistRunExperience archives every terminal run for audit. AIP v1 does not
// query these cross-task episodes during execution, so no archived record can
// alter a later task's context, method, authority, or success state.
func persistRunExperience(store *aipruntime.SessionStore, task graph.FrozenTask, repositoryHash string, evidence []graph.Evidence, result aipruntime.ExecutionResult) error {
	episode, err := recordExperience(store, task, repositoryHash, evidence, result)
	if err != nil {
		return err
	}
	if _, err := store.WriteJSON("memory-episode.json", episode); err != nil {
		return err
	}
	return store.Record("memory.episode.appended", "memory-episode.json", episode.ID)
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
