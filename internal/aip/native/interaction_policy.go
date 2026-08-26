package native

import (
	"strings"

	"reasonix/internal/aip/scope"
)

// InteractionPolicy is a task-local rendering preference for the L1
// human-facing boundary. It is intentionally not part of FrozenTask or any
// role other than L1: changing how AIP explains itself must never change what
// it may do, how it verifies work, or whether a task is ready.
type InteractionPolicy struct {
	TaskMode      TaskMode          `json:"task_mode"`
	Clarification ClarificationMode `json:"clarification"`
	Explanation   ExplanationStyle  `json:"explanation"`
	Delivery      DeliveryStyle     `json:"delivery"`
	Source        string            `json:"source"`
}

type TaskMode string

const (
	TaskModeExplore TaskMode = "explore"
	TaskModeExecute TaskMode = "execute"
)

type ClarificationMode string

const (
	ClarificationMinimal ClarificationMode = "minimal"
	ClarificationGuided  ClarificationMode = "guided"
)

type ExplanationStyle string

const (
	ExplanationExpert       ExplanationStyle = "expert"
	ExplanationStandard     ExplanationStyle = "standard"
	ExplanationFoundational ExplanationStyle = "foundational"
)

type DeliveryStyle string

const (
	DeliveryCompact  DeliveryStyle = "compact"
	DeliveryNormal   DeliveryStyle = "normal"
	DeliveryDetailed DeliveryStyle = "detailed"
)

func interactionPolicyFor(request string, route scope.RouteDecision, preferences ...interactionPreference) InteractionPolicy {
	lower := strings.ToLower(strings.TrimSpace(request))
	policy := InteractionPolicy{
		TaskMode: TaskModeExecute, Clarification: ClarificationMinimal,
		Explanation: ExplanationStandard, Delivery: DeliveryNormal,
		Source: "task-default",
	}
	// Confirmed Reasonix feedback is deliberately treated as a rendering hint,
	// not as task semantics. Apply it before the current message so an explicit
	// request can always override an older project preference.
	for _, preference := range preferences {
		policy = applyInteractionPreference(policy, preference.Statement)
	}
	if route.Kind == scope.RouteExplore {
		policy.TaskMode = TaskModeExplore
		policy.Clarification = ClarificationGuided
	}
	if containsAnyInteractionSignal(lower, []string{
		"我不懂", "不太懂", "不懂编程", "一步一步", "详细解释", "通俗", "小白",
		"i don't know", "i do not know", "no programming experience", "step by step", "explain simply",
	}) {
		policy.Clarification = ClarificationGuided
		policy.Explanation = ExplanationFoundational
		policy.Source = "explicit-guidance-request"
	}
	if containsAnyInteractionSignal(lower, []string{
		"专家", "technical detail", "expert",
	}) {
		policy.Explanation = ExplanationExpert
		policy.Source = "explicit-explanation-request"
	}
	// "请先简洁复述" controls the understanding checkpoint, not the final
	// delivery. Treat compact delivery as an explicit result-facing request so
	// an execution prompt cannot accidentally suppress its own final report.
	if hasExplicitCompactDeliveryRequest(lower) {
		policy.Explanation = ExplanationExpert
		policy.Delivery = DeliveryCompact
		policy.Source = "explicit-compact-request"
	}
	if containsAnyInteractionSignal(lower, []string{
		"详细", "方便检查", "按文件", "按模块", "说清楚", "完整说明",
		"detailed", "easy to review", "by file", "by module", "explain what changed",
	}) {
		policy.Delivery = DeliveryDetailed
		policy.Source = "explicit-delivery-request"
	}
	return policy
}

func hasExplicitCompactDeliveryRequest(value string) bool {
	return containsAnyInteractionSignal(value, []string{
		"只给结论", "不用解释", "最后简短", "最后简洁", "最终简短", "最终简洁",
		"交付简短", "交付简洁", "结果简短", "结果简洁", "简短说明", "简洁说明",
		"简短回答", "简洁回答", "compact delivery", "brief delivery", "brief answer",
		"concise answer", "no explanation",
	})
}

func applyInteractionPreference(policy InteractionPolicy, statement string) InteractionPolicy {
	lower := strings.ToLower(strings.TrimSpace(statement))
	if lower == "" {
		return policy
	}
	changed := false
	if containsAnyInteractionSignal(lower, []string{
		"详细", "方便检查", "按文件", "按模块", "说清楚", "完整说明",
		"detailed", "easy to review", "by file", "by module", "explain what changed",
	}) {
		policy.Delivery = DeliveryDetailed
		changed = true
	}
	if containsAnyInteractionSignal(lower, []string{
		"简洁", "简短", "只给结论", "不用解释", "concise", "brief", "no explanation",
	}) {
		policy.Explanation = ExplanationExpert
		policy.Delivery = DeliveryCompact
		changed = true
	}
	if containsAnyInteractionSignal(lower, []string{
		"通俗", "一步一步", "一次问一个", "解释清楚", "小白",
		"plain language", "step by step", "one question", "explain simply",
	}) {
		policy.Clarification = ClarificationGuided
		policy.Explanation = ExplanationFoundational
		changed = true
	}
	if changed {
		policy.Source = "confirmed-interaction-feedback"
	}
	return policy
}

func containsAnyInteractionSignal(value string, signals []string) bool {
	for _, signal := range signals {
		if strings.Contains(value, signal) {
			return true
		}
	}
	return false
}

func (p InteractionPolicy) shouldPublishUnderstanding() bool {
	return p.Clarification == ClarificationGuided
}
