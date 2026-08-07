package native

import (
	"strings"

	"reasonix/internal/aip/feedback"
)

// feedbackRevisionContinuation requires an explicit second turn. A complaint
// alone remains evidence and a candidate; it never becomes a new task merely
// because it contains words such as "change" or "fix".
func feedbackRevisionContinuation(raw string) bool {
	text := strings.ToLower(strings.TrimSpace(raw))
	for _, marker := range []string{
		"按刚才反馈", "根据刚才反馈", "按反馈继续", "根据反馈继续",
		"确认修订", "继续修订", "继续调整", "继续修复",
		"continue revision", "continue the revision", "apply the feedback",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// feedbackRevisionInput keeps the old task as contextual source material only.
// The normal semantic and acceptance phases must still freeze a new revision.
func feedbackRevisionInput(candidate feedback.RevisionCandidate, confirmation string) string {
	var parts []string
	parts = append(parts,
		"Start a new revision for a previously delivered programming task.",
		"The previous FrozenTask remains historical evidence and must not be modified.",
		"Previous goal: "+strings.TrimSpace(candidate.SourceGoal),
	)
	if len(candidate.SourceRequirements) > 0 {
		parts = append(parts, "Previous requirements: "+strings.Join(candidate.SourceRequirements, "; "))
	}
	if len(candidate.SourceNonGoals) > 0 {
		parts = append(parts, "Previous non-goals: "+strings.Join(candidate.SourceNonGoals, "; "))
	}
	parts = append(parts,
		"Recorded user feedback: "+strings.TrimSpace(candidate.FeedbackText),
		"User explicitly confirmed this revision request: "+strings.TrimSpace(confirmation),
		"Use the recorded feedback episode as an input to clarify the changed behavior. Freeze new scope and acceptance before modifying code.",
	)
	return strings.Join(parts, "\n")
}
