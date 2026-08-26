package native

import (
	"context"
	"testing"

	"reasonix/internal/aip/scope"
	"reasonix/internal/control"
	"reasonix/internal/event"
)

func TestVaguePerformanceExploreAsksOneDiscriminatingQuestion(t *testing.T) {
	var asked []event.AskQuestion
	request := control.AIPRunRequest{
		Interactive: true,
		Ask: func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
			asked = append(asked, questions...)
			return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{"接口响应慢"}}}, nil
		},
	}
	input, route, record := clarifyExploreIntent(context.Background(), request, "这里性能不对，帮我看看。", scope.RouteDecision{Kind: scope.RouteExplore, Reason: "vague-performance-exploration"})
	if len(asked) != 1 || asked[0].ID != "performance-focus" {
		t.Fatalf("questions = %#v", asked)
	}
	if route.Kind != scope.RouteExplore || record == nil || !record.ConfirmsTaskIntent || record.Answer != "接口响应慢" {
		t.Fatalf("clarification = %#v, route = %#v", record, route)
	}
	if input == "这里性能不对，帮我看看。" {
		t.Fatalf("clarification did not enter task semantics: %q", input)
	}
}

func TestMoEExploreChoiceKeepsAnalysisReadOnly(t *testing.T) {
	request := control.AIPRunRequest{Interactive: true, Ask: fixedExploreAnswer("先做可行性分析，不写代码。")}
	input, route, record := clarifyExploreIntent(context.Background(), request, "我想验证记忆调用 MoE 是否可行，但结构还没想好。", scope.RouteDecision{Kind: scope.RouteExplore})
	if route.Kind != scope.RouteExplore || record == nil || record.Outcome != "analysis-confirmed" {
		t.Fatalf("clarification = %#v, route = %#v", record, route)
	}
	if input == "我想验证记忆调用 MoE 是否可行，但结构还没想好。" {
		t.Fatal("analysis decision was not retained")
	}
}

func TestMoEExploreChoicePromotesOnlyExplicitToyValidation(t *testing.T) {
	request := control.AIPRunRequest{Interactive: true, Ask: fixedExploreAnswer("我希望做一个最小可运行验证，不要冒充真实 MoE 论文实验。")}
	_, route, record := clarifyExploreIntent(context.Background(), request, "我有个记忆调用 MoE 的想法，结构还不清楚，先帮我验证一下。", scope.RouteDecision{Kind: scope.RouteExplore})
	if route.Kind != scope.RouteExecute || record == nil || record.Outcome != "minimum-validation-confirmed" || !record.ConfirmsTaskIntent {
		t.Fatalf("clarification = %#v, route = %#v", record, route)
	}
}

func TestExploreClarificationDoesNotInventAnAnswer(t *testing.T) {
	request := control.AIPRunRequest{Interactive: true, Ask: func(_ context.Context, _ []event.AskQuestion) ([]event.AskAnswer, error) { return nil, nil }}
	input, route, record := clarifyExploreIntent(context.Background(), request, "我想验证记忆调用 MoE 是否可行，但结构还没想好。", scope.RouteDecision{Kind: scope.RouteExplore})
	if route.Kind != scope.RouteExplore || input != "我想验证记忆调用 MoE 是否可行，但结构还没想好。" {
		t.Fatalf("unanswered clarification changed task: route=%#v input=%q", route, input)
	}
	if record == nil || record.Answered || record.ConfirmsTaskIntent {
		t.Fatalf("unanswered record = %#v", record)
	}
}

func fixedExploreAnswer(answer string) func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error) {
	return func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{answer}}}, nil
	}
}
