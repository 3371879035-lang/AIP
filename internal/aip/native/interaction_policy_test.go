package native

import (
	"testing"

	"reasonix/internal/aip/scope"
)

func TestInteractionPolicyDoesNotTurnUserIntoAProfile(t *testing.T) {
	policy := interactionPolicyFor("我不懂编程，请一步一步解释，最后按模块详细说明", scope.RouteDecision{Kind: scope.RouteExecute})
	if policy.TaskMode != TaskModeExecute || policy.Clarification != ClarificationGuided || policy.Explanation != ExplanationFoundational || policy.Delivery != DeliveryDetailed {
		t.Fatalf("unexpected policy: %#v", policy)
	}
	if !policy.shouldPublishUnderstanding() {
		t.Fatal("guided interaction should expose the L1 understanding checkpoint")
	}
}

func TestInteractionPolicyKeepsClearExecutionThin(t *testing.T) {
	policy := interactionPolicyFor("修复 src/retry.go 中的退避计算", scope.RouteDecision{Kind: scope.RouteExecute})
	if policy.TaskMode != TaskModeExecute || policy.Clarification != ClarificationMinimal || policy.Delivery != DeliveryNormal {
		t.Fatalf("unexpected policy: %#v", policy)
	}
	if policy.shouldPublishUnderstanding() {
		t.Fatal("clear execution should not add a ritual L1 message")
	}
}

func TestInteractionPolicyUsesExploreWithoutChangingExplanationDefault(t *testing.T) {
	policy := interactionPolicyFor("我想做一个能帮助司机安排行程的应用", scope.RouteDecision{Kind: scope.RouteExplore})
	if policy.TaskMode != TaskModeExplore || policy.Clarification != ClarificationGuided || policy.Explanation != ExplanationStandard {
		t.Fatalf("unexpected policy: %#v", policy)
	}
}

func TestInteractionPolicyUsesConfirmedFeedbackOnlyAsL1RenderingHint(t *testing.T) {
	policy := interactionPolicyFor(
		"修复 src/retry.go 中的退避计算",
		scope.RouteDecision{Kind: scope.RouteExecute},
		interactionPreference{Statement: "以后按模块详细说明，方便检查。"},
	)
	if policy.Delivery != DeliveryDetailed || policy.Source != "confirmed-interaction-feedback" {
		t.Fatalf("feedback policy = %#v", policy)
	}
	explicit := interactionPolicyFor(
		"修复 src/retry.go 中的退避计算，最后简短说明",
		scope.RouteDecision{Kind: scope.RouteExecute},
		interactionPreference{Statement: "以后按模块详细说明，方便检查。"},
	)
	if explicit.Delivery != DeliveryCompact || explicit.Source != "explicit-compact-request" {
		t.Fatalf("explicit request must override feedback, got %#v", explicit)
	}
}

func TestInteractionPolicyDoesNotTreatBriefUnderstandingAsCompactDelivery(t *testing.T) {
	policy := interactionPolicyFor(
		"请先用简洁中文复述你理解的目标和边界，然后直接执行。",
		scope.RouteDecision{Kind: scope.RouteExecute},
	)
	if policy.Delivery != DeliveryNormal || policy.Source != "task-default" {
		t.Fatalf("brief understanding should not alter delivery policy: %#v", policy)
	}
}
