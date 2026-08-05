package native

import (
	"fmt"

	"reasonix/internal/aip/graph"
)

// buildResponsibilityContexts records the three responsibility views used by
// one Reasonix model. They are evidence boundaries, not three independent
// agents: the graph still enforces the actual role, tool and delivery rights.
func buildResponsibilityContexts(task graph.FrozenTask, profile graph.UserProfile, reflected bool) ([]graph.ResponsibilityContext, error) {
	taskHash, err := task.Hash()
	if err != nil {
		return nil, fmt.Errorf("hash frozen task: %w", err)
	}
	if profile == "" {
		profile = graph.Guided
	}
	l2Evidence := []string{"frozen-task", "scope-approval", "acceptance-plan", "task-vector", "assurance-level", "method-graph-proposal", "memory-review"}
	if reflected {
		l2Evidence = append(l2Evidence, "pre-reflection")
	}
	contexts := []graph.ResponsibilityContext{
		{
			Responsibility: graph.ResponsibilityL1, Profile: profile, TaskHash: taskHash,
			EvidenceIDs: []string{"frozen-task", "scope-approval", "task-vector", "assurance-level"},
		},
		{
			Responsibility: graph.ResponsibilityL2, Profile: profile, TaskHash: taskHash,
			EvidenceIDs: l2Evidence,
		},
		{
			Responsibility: graph.ResponsibilityL3, Profile: profile, TaskHash: taskHash,
			EvidenceIDs: []string{"worker-task-view", "scope-approval", "acceptance-plan", "memory-context"},
		},
	}
	for _, context := range contexts {
		if err := context.Validate(); err != nil {
			return nil, err
		}
	}
	return contexts, nil
}
