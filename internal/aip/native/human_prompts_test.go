package native

import (
	"context"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/event"
)

func TestAskGuidanceUsesUTF8ChineseLabelsAndTradeoffs(t *testing.T) {
	answer, err := askGuidance(context.Background(), func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		if len(questions) != 1 || questions[0].Header != "AIP 需求确认" || questions[0].Options[0].Description != "推荐：更安全；代价：需要更多时间" {
			t.Fatalf("guidance question was not readable UTF-8: %+v", questions)
		}
		return []event.AskAnswer{{Selected: []string{"保守方案"}}}, nil
	}, contract.IntentUnknown{
		ID: "risk", Question: "要优先什么？",
		Options: []contract.GuidanceOption{{Label: "保守方案", Outcome: "更安全", Tradeoff: "需要更多时间", Recommended: true}},
	})
	if err != nil || answer != "保守方案" {
		t.Fatalf("guidance answer=%q err=%v", answer, err)
	}
}

func TestAskScopeExplainsMechanicalImpactWithoutMakingUserApproveImplementationDetails(t *testing.T) {
	approved, err := askScope(context.Background(), func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		if len(questions) != 1 {
			t.Fatalf("questions = %#v, want one decision", questions)
		}
		prompt := questions[0].Prompt
		if !strings.Contains(prompt, "影响 2 个路径") || !strings.Contains(prompt, "运行 1 个本地执行或验证步骤") {
			t.Fatalf("prompt did not explain mechanical impact: %q", prompt)
		}
		for _, internal := range []string{"src/internal.go", "go test ./...", "批准精确范围", "Builder"} {
			if strings.Contains(prompt, internal) {
				t.Fatalf("prompt transferred implementation approval to the user via %q: %s", internal, prompt)
			}
		}
		return []event.AskAnswer{{Selected: []string{"继续执行"}}}, nil
	}, contract.ScopeProposal{
		WritePaths: []string{"src/internal.go"}, CreatePaths: []string{"src/internal_test.go"}, CommandIDs: []string{"test"},
		RiskFacts: contract.ScopeRiskFacts{AffectedPaths: []string{"src/internal.go", "src/internal_test.go"}, AffectedPathCount: 2, ExistingWriteCount: 1, CreateCount: 1},
	})
	if err != nil || !approved {
		t.Fatalf("approved=%t err=%v", approved, err)
	}
}
