package native

import (
	"context"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/control"
	"reasonix/internal/event"
)

// exploreClarification is a durable L1 record for the rare exploration cases
// where one user value choice decides whether AIP remains read-only or starts
// a small implementation. It is intentionally not a generic planning system.
// The Host records the explicit answer; it never invents a technical choice.
type exploreClarification struct {
	Version            string              `json:"version"`
	Kind               string              `json:"kind"`
	QuestionID         string              `json:"question_id"`
	Answer             string              `json:"answer,omitempty"`
	Answered           bool                `json:"answered"`
	RouteBefore        scope.RouteDecision `json:"route_before"`
	RouteAfter         scope.RouteDecision `json:"route_after"`
	SemanticSupplement string              `json:"semantic_supplement,omitempty"`
	ConfirmsTaskIntent bool                `json:"confirms_task_intent"`
	Outcome            string              `json:"outcome"`
}

type exploreClarificationPrompt struct {
	Kind     string
	Question event.AskQuestion
}

const exploreClarificationVersion = "aip.explore-clarification/v1"

// clarifyExploreIntent asks at most one question and only for two concrete
// value ambiguities observed in HCI10: which performance symptom matters, and
// whether an unfinished MoE idea should remain analysis or become a toy
// validation. A missing or cancelled answer safely preserves read-only explore.
func clarifyExploreIntent(
	ctx context.Context,
	request control.AIPRunRequest,
	taskInput string,
	route scope.RouteDecision,
) (string, scope.RouteDecision, *exploreClarification) {
	prompt, ok := requiredExploreClarification(taskInput, route)
	if !ok {
		return taskInput, route, nil
	}
	record := &exploreClarification{
		Version: exploreClarificationVersion, Kind: prompt.Kind, QuestionID: prompt.Question.ID,
		RouteBefore: route, RouteAfter: route, Outcome: "unanswered-no-interactive-channel",
	}
	if !request.Interactive || request.Ask == nil {
		return taskInput, route, record
	}
	answers, err := request.Ask(ctx, []event.AskQuestion{prompt.Question})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 {
		if err != nil {
			record.Outcome = "unanswered-ask-error"
		} else {
			record.Outcome = "unanswered"
		}
		return taskInput, route, record
	}
	answer := strings.TrimSpace(answers[0].Selected[0])
	if answer == "" {
		record.Outcome = "unanswered"
		return taskInput, route, record
	}
	record.Answer = answer
	record.Answered = true
	record.ConfirmsTaskIntent = true

	switch prompt.Kind {
	case "performance-focus":
		record.SemanticSupplement = "用户澄清：当前优先定位“" + answer + "”这一性能问题。"
		record.Outcome = "performance-focus-confirmed"
	case "explore-choice":
		if selectsToyValidation(answer) {
			record.RouteAfter = scope.RouteDecision{Kind: scope.RouteExecute, Reason: "user-selected-minimum-validation"}
			record.SemanticSupplement = "用户选择：创建最小可运行验证；只做轻量玩具实验，不冒充真实 MoE 论文实验。"
			record.Outcome = "minimum-validation-confirmed"
		} else {
			record.SemanticSupplement = "用户选择：先进行可行性分析，本轮不创建或修改代码。"
			record.Outcome = "analysis-confirmed"
		}
	default:
		record.ConfirmsTaskIntent = false
		record.Outcome = "unsupported-clarification"
		return taskInput, route, record
	}
	taskInput = appendExploreClarification(taskInput, record.SemanticSupplement)
	return taskInput, record.RouteAfter, record
}

func requiredExploreClarification(input string, route scope.RouteDecision) (exploreClarificationPrompt, bool) {
	if route.Kind != scope.RouteExplore {
		return exploreClarificationPrompt{}, false
	}
	lower := strings.ToLower(strings.TrimSpace(input))
	if needsVaguePerformanceFocus(lower) {
		return exploreClarificationPrompt{
			Kind: "performance-focus",
			Question: event.AskQuestion{
				ID: "performance-focus", Header: "性能关注点",
				Prompt: "你更在意启动慢、页面或界面卡顿，还是接口响应慢？",
				Options: []event.AskOption{
					{Label: "启动慢", Description: "优先定位启动或初始化阶段。"},
					{Label: "页面或界面卡顿", Description: "优先定位交互和渲染阶段。"},
					{Label: "接口响应慢", Description: "优先定位请求、服务或数据处理阶段。"},
				},
			},
		}, true
	}
	if needsMoEExploreChoice(lower) {
		return exploreClarificationPrompt{
			Kind: "explore-choice",
			Question: event.AskQuestion{
				ID: "explore-choice", Header: "本轮目标",
				Prompt: "这次你要先做可行性分析，还是做一个最小可运行验证？",
				Options: []event.AskOption{
					{Label: "可行性分析", Description: "只分析目标、风险和验证路径，本轮不写代码。"},
					{Label: "最小可运行验证", Description: "只建立轻量验证，不把它说成完整 MoE 论文实验。"},
				},
			},
		}, true
	}
	return exploreClarificationPrompt{}, false
}

func needsVaguePerformanceFocus(value string) bool {
	if !containsAnyExploreSignal(value, []string{"performance", "性能", "很慢", "卡", "响应慢"}) {
		return false
	}
	return !containsAnyExploreSignal(value, []string{"启动", "加载", "页面", "界面", "ui", "接口", "api", "响应", "response"})
}

func needsMoEExploreChoice(value string) bool {
	if !strings.Contains(value, "moe") && !strings.Contains(value, "混合专家") {
		return false
	}
	if containsAnyExploreSignal(value, []string{"可行性分析", "最小可运行", "最小验证", "toy validation"}) {
		return false
	}
	return containsAnyExploreSignal(value, []string{"想法", "结构", "可行", "验证", "看看", "走通"})
}

func selectsToyValidation(answer string) bool {
	lower := strings.ToLower(strings.TrimSpace(answer))
	return containsAnyExploreSignal(lower, []string{"最小", "验证", "toy", "实现"}) && !strings.Contains(lower, "分析")
}

func appendExploreClarification(input, supplement string) string {
	input = strings.TrimSpace(input)
	supplement = strings.TrimSpace(supplement)
	if input == "" || supplement == "" {
		return input
	}
	return input + "\n" + supplement
}

// directMeaningFrame keeps a confirmed exploration read-only at the routing
// layer while treating the answer to its one L1 value question as a resolved
// user decision in task semantics. RouteAmbiguousProgramming remains a source
// compatibility alias for RouteExplore, so passing the route through directly
// would recreate high-impact unknowns after the user had already answered.
func directMeaningFrame(brief contract.IdeaBrief, route scope.RouteDecision, clarification *exploreClarification) semantic.MeaningFrame {
	if clarification == nil || !clarification.ConfirmsTaskIntent || route.Kind != scope.RouteExplore {
		return meaningFrameFromBrief(brief, route, false)
	}

	// This only resolves the semantic ambiguity. The caller retains RouteExplore
	// and therefore still ends in the read-only exploration delivery path.
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteExecute, Reason: "l1-explore-clarification-resolved"}, false)
	decision := contract.GuidanceDecision{
		Version:       contract.Version,
		IntentID:      frame.ID,
		QuestionID:    clarification.QuestionID,
		Selected:      clarification.Answer,
		Source:        "user",
		Rationale:     "The user answered the L1 clarification before task freezing.",
		Outcome:       clarification.SemanticSupplement,
		Reversibility: "This decision applies only to the current exploration turn; a later user message may redefine the task.",
		EvidenceRefs:  []string{"source:user-request"},
	}
	frame.Decisions = append(frame.Decisions, decision)
	for index := range frame.Requirements {
		frame.Requirements[index].DecisionIDs = append(frame.Requirements[index].DecisionIDs, decision.QuestionID)
	}
	return semantic.NormalizeMeaningFrame(frame)
}

func containsAnyExploreSignal(value string, signals []string) bool {
	for _, signal := range signals {
		if strings.Contains(value, signal) {
			return true
		}
	}
	return false
}
