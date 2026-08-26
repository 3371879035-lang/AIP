package native

import (
	"context"
	"strings"

	"reasonix/internal/aip/scope"
	"reasonix/internal/event"
)

// InteractionPolicy is an L1-facing interaction policy. Its values can come
// from one task or a confirmed project preference, but are intentionally not
// part of FrozenTask or any technical role: changing how AIP explains itself
// must never change what it may do, how it verifies work, or whether a task is
// ready.
type InteractionPolicy struct {
	TaskMode       TaskMode          `json:"task_mode"`
	Clarification  ClarificationMode `json:"clarification"`
	Explanation    ExplanationStyle  `json:"explanation"`
	Delivery       DeliveryStyle     `json:"delivery"`
	QuestionPacing QuestionPacing    `json:"question_pacing"`
	Source         string            `json:"source"`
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

// QuestionPacing controls only how L1 presents value questions. It is not an
// estimate of user expertise, and it never participates in task semantics,
// planning, execution, or verification.
type QuestionPacing string

const (
	QuestionPacingDefault    QuestionPacing = "default"
	QuestionPacingOneAtATime QuestionPacing = "one-at-a-time"
)

// semanticTaskInput removes only explicit, task-local presentation clauses
// before task freezing. The original user message remains available to L1 for
// rendering, but a request such as "this time, only tell me the result and
// risks" must not change the task hash, scope, method choice, or verification
// contract of the underlying engineering work.
func semanticTaskInput(request string) string {
	value := strings.TrimSpace(request)
	for _, directive := range []string{
		"这次赶时间，只告诉我结果和风险", "这次赶时间，只告诉结果和风险",
		"这次只告诉我结果和风险", "这次只要最终结果和风险", "这次只要结果和风险",
		"我赶时间，交付简短一点，只讲结果和风险", "我赶时间，交付简洁一点，只讲结果和风险",
		"这次直接给我技术摘要", "这次不用通俗解释，给技术摘要即可",
		"本次请直接输出技术总结", "本次请直接输出技术摘要",
		"只告诉我结果和风险", "只告诉结果和风险",
		"this time, only tell me the result and risks", "this time, give me a technical summary",
	} {
		value = strings.ReplaceAll(value, directive, "")
	}
	value = strings.Trim(value, " \t\r\n,，;；.。!！?？")
	if value == "" {
		return strings.TrimSpace(request)
	}
	return value
}

func interactionPolicyFor(request string, route scope.RouteDecision, preferences ...interactionPreference) InteractionPolicy {
	lower := strings.ToLower(strings.TrimSpace(request))
	policy := InteractionPolicy{
		TaskMode: TaskModeExecute, Clarification: ClarificationMinimal,
		Explanation: ExplanationStandard, Delivery: DeliveryNormal, QuestionPacing: QuestionPacingDefault,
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
		"专家", "技术摘要", "技术总结", "technical summary", "technical detail", "technical overview", "expert",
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
		"只告诉我结果和风险", "只告诉结果和风险", "只要最终结果和风险", "只要结果和风险", "只讲结果和风险", "赶时间，只告诉我结果和风险",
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
		"通俗", "一步一步", "小白", "plain language", "step by step", "explain simply",
	}) {
		policy.Clarification = ClarificationGuided
		policy.Explanation = ExplanationFoundational
		changed = true
	}
	if containsAnyInteractionSignal(lower, []string{
		"一次问一个", "一次只问", "不要一次问太多问题", "别连续问", "one question",
	}) {
		policy.QuestionPacing = QuestionPacingOneAtATime
		changed = true
	}
	if containsAnyInteractionSignal(lower, []string{
		"解释清楚", "explain clearly",
	}) {
		policy.Delivery = DeliveryDetailed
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

// paceAsk preserves the platform's Ask protocol while enforcing an explicit
// L1-only preference for one value question at a time. Current AIP asks are
// already single-question in the normal path; keeping the adapter here makes
// that guarantee durable if a future L1 workflow constructs a batch.
func (p InteractionPolicy) paceAsk(ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error)) func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error) {
	if ask == nil || p.QuestionPacing != QuestionPacingOneAtATime {
		return ask
	}
	return func(ctx context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		if len(questions) <= 1 {
			return ask(ctx, questions)
		}
		answers := make([]event.AskAnswer, 0, len(questions))
		for _, question := range questions {
			result, err := ask(ctx, []event.AskQuestion{question})
			if err != nil {
				return nil, err
			}
			answers = append(answers, result...)
		}
		return answers, nil
	}
}
