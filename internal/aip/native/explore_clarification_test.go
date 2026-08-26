package native

import (
	"context"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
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

func TestConfirmedExploreClarificationResolvesOnlyTheAnsweredSemanticQuestion(t *testing.T) {
	brief := directIdeaBrief("这里性能不对，帮我看看。\n用户澄清：当前优先定位接口响应慢。", []string{"source:user-request"})
	clarification := &exploreClarification{
		Kind: "performance-focus", QuestionID: "performance-focus", Answer: "接口响应慢",
		SemanticSupplement: "用户澄清：当前优先定位接口响应慢。", ConfirmsTaskIntent: true,
	}
	frame := directMeaningFrame(brief, scope.RouteDecision{Kind: scope.RouteExplore}, clarification)
	if len(frame.Unknowns) != 0 {
		t.Fatalf("answered explore clarification recreated unknowns: %#v", frame.Unknowns)
	}
	if len(frame.Decisions) != 1 || frame.Decisions[0].QuestionID != "performance-focus" || frame.Decisions[0].Selected != "接口响应慢" {
		t.Fatalf("clarification decision = %#v", frame.Decisions)
	}
	if len(frame.Requirements) != 1 || !strings.Contains(strings.Join(frame.Requirements[0].DecisionIDs, ","), "performance-focus") {
		t.Fatalf("requirement did not retain clarification provenance: %#v", frame.Requirements)
	}
	if err := semantic.ValidateMeaningFrame(frame); err != nil {
		t.Fatalf("resolved explore frame invalid: %v", err)
	}
	check, err := directSpecCheck(frame)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := semantic.CompileIntent(frame, check); err != nil {
		t.Fatalf("answered explore clarification still blocks freezing: %v", err)
	}
	if frame.Decisions[0].Version != contract.Version {
		t.Fatalf("decision version = %q", frame.Decisions[0].Version)
	}
}

func fixedExploreAnswer(answer string) func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error) {
	return func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{answer}}}, nil
	}
}
