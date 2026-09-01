package native

import (
	"context"
	"testing"

	"reasonix/internal/aip/scope"
	"reasonix/internal/event"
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
		interactionPreference{Statement: "以后按模块详细说明，方便检查。", Delivery: DeliveryDetailed},
	)
	if policy.Delivery != DeliveryDetailed || policy.Source != "confirmed-interaction-feedback" {
		t.Fatalf("feedback policy = %#v", policy)
	}
	explicit := interactionPolicyFor(
		"修复 src/retry.go 中的退避计算，最后简短说明",
		scope.RouteDecision{Kind: scope.RouteExecute},
		interactionPreference{Statement: "以后按模块详细说明，方便检查。", Delivery: DeliveryDetailed},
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

func TestInteractionPolicyRecognizesTemporaryCompactAndTechnicalSummaryOverrides(t *testing.T) {
	compact := interactionPolicyFor(
		"修复 retry.go。这次赶时间，只告诉我结果和风险。",
		scope.RouteDecision{Kind: scope.RouteExecute},
		interactionPreference{Statement: "以后按模块详细说明，方便检查。", Delivery: DeliveryDetailed},
	)
	if compact.Delivery != DeliveryCompact || compact.Source != "explicit-compact-request" {
		t.Fatalf("temporary compact policy = %#v", compact)
	}
	technical := interactionPolicyFor(
		"修复 retry.go。这次直接给我技术摘要。",
		scope.RouteDecision{Kind: scope.RouteExecute},
		interactionPreference{Statement: "以后按模块详细说明，方便检查。", Delivery: DeliveryDetailed},
	)
	if technical.Explanation != ExplanationExpert || technical.Source != "explicit-explanation-request" {
		t.Fatalf("technical-summary override = %#v", technical)
	}
	if technical.Delivery != DeliveryDetailed {
		t.Fatalf("technical summary should not erase the stored delivery preference: %#v", technical)
	}
}

func TestInteractionPolicyRecognizesLongTermOneQuestionPreference(t *testing.T) {
	for _, statement := range []string{
		"以后结果先告诉我完成了什么，再讲技术细节；不要一次问太多问题。",
		"之后请先说做成了什么，再补技术说明；一次只问我一个问题。",
		"这是项目习惯：交付先给完成内容，技术细节放后面，别连续问很多问题。",
	} {
		policy := interactionPolicyFor(
			"修复 retry.go",
			scope.RouteDecision{Kind: scope.RouteExecute},
			interactionPreference{Statement: statement, QuestionPacing: QuestionPacingOneAtATime},
		)
		if policy.QuestionPacing != QuestionPacingOneAtATime || policy.Clarification != ClarificationMinimal || policy.Explanation != ExplanationStandard || policy.Source != "confirmed-interaction-feedback" {
			t.Fatalf("one-question preference for %q = %#v", statement, policy)
		}
	}
}

func TestInteractionPolicyPacesQuestionsWithoutAssigningAUserProfile(t *testing.T) {
	policy := interactionPolicyFor(
		"修复 retry.go",
		scope.RouteDecision{Kind: scope.RouteExecute},
		interactionPreference{Statement: "以后不要一次问太多问题。", QuestionPacing: QuestionPacingOneAtATime},
	)
	if policy.QuestionPacing != QuestionPacingOneAtATime || policy.Clarification != ClarificationMinimal || policy.Explanation != ExplanationStandard {
		t.Fatalf("one-question preference must not infer expertise: %#v", policy)
	}
	var batches [][]event.AskQuestion
	ask := policy.paceAsk(func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		batches = append(batches, append([]event.AskQuestion(nil), questions...))
		answers := make([]event.AskAnswer, 0, len(questions))
		for _, question := range questions {
			answers = append(answers, event.AskAnswer{QuestionID: question.ID, Selected: []string{"answer-" + question.ID}})
		}
		return answers, nil
	})
	answers, err := ask(context.Background(), []event.AskQuestion{{ID: "first"}, {ID: "second"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 || len(batches[0]) != 1 || len(batches[1]) != 1 || len(answers) != 2 {
		t.Fatalf("paced Ask batches=%#v answers=%#v", batches, answers)
	}
}

func TestSemanticTaskInputExcludesTaskLocalPresentationWithoutChangingTheTask(t *testing.T) {
	base := "修复 src/retry.go 中的退避计算"
	for _, request := range []string{
		base + "。这次赶时间，只告诉我结果和风险。",
		base + "，这次直接给我技术摘要。",
	} {
		if got := semanticTaskInput(request); got != base {
			t.Fatalf("semantic task input = %q, want %q", got, base)
		}
	}
	if got := semanticTaskInput("这次只告诉我结果和风险"); got == "" {
		t.Fatal("presentation-only input must not be erased into an invalid request")
	}
}

func TestHCI10PresentationVariantsStayOutsideTaskSemantics(t *testing.T) {
	base := "把 README 里的 teh 改成 the"
	for _, request := range []string{
		base + "。这次只要最终结果和风险。",
		base + "；我赶时间，交付简短一点，只讲结果和风险。",
		base + "。这次不用通俗解释，给技术摘要即可。",
		base + "。本次请直接输出技术总结。",
	} {
		if got := semanticTaskInput(request); got != base {
			t.Errorf("semantic task input = %q, want %q for %q", got, base, request)
		}
	}
	compact := interactionPolicyFor(base+"。这次只要最终结果和风险。", scope.RouteDecision{Kind: scope.RouteExecute})
	if compact.Delivery != DeliveryCompact {
		t.Fatalf("compact HCI10 variant policy = %#v", compact)
	}
	for _, request := range []string{
		base + "。这次不用通俗解释，给技术摘要即可。",
		base + "。本次请直接输出技术总结。",
	} {
		policy := interactionPolicyFor(request, scope.RouteDecision{Kind: scope.RouteExecute})
		if policy.Explanation != ExplanationExpert {
			t.Errorf("technical HCI10 variant policy = %#v for %q", policy, request)
		}
	}
}
