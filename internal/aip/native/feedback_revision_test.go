package native

import (
	"strings"
	"testing"

	"reasonix/internal/aip/feedback"
)

func TestFeedbackRevisionRequiresExplicitContinuation(t *testing.T) {
	if feedbackRevisionContinuation("这次结果不满意，需要调整") {
		t.Fatal("a complaint alone must not start a new revision")
	}
	if !feedbackRevisionContinuation("请按刚才反馈继续修改") {
		t.Fatal("explicit feedback continuation was not recognized")
	}
}

func TestFeedbackRevisionInputPreservesOldTaskAsContextOnly(t *testing.T) {
	input := feedbackRevisionInput(feedback.RevisionCandidate{
		SourceGoal: "add account lockout", SourceRequirements: []string{"lock after five failures"},
		SourceNonGoals: []string{"do not change schema"}, FeedbackText: "锁定时间太长",
	}, "按刚才反馈继续修改")
	for _, want := range []string{
		"previously delivered", "Previous goal: add account lockout", "Recorded user feedback: 锁定时间太长",
		"previous FrozenTask remains historical evidence", "Freeze new scope and acceptance",
	} {
		if !strings.Contains(input, want) {
			t.Fatalf("revision input missing %q: %s", want, input)
		}
	}
}
