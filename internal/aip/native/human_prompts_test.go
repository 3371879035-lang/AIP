package native

import (
	"context"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/event"
)

func TestAskGuidanceUsesUTF8ChineseLabelsAndTradeoffs(t *testing.T) {
	answer, err := askGuidance(context.Background(), func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		if len(questions) != 1 || questions[0].Header != "AIP 需求确认" || questions[0].Options[0].Description != "推荐；更安全；代价：需要更多时间" {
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
