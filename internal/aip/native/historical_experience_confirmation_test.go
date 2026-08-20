package native

import (
	"context"
	"strings"
	"testing"

	"reasonix/internal/aip/graph"
	"reasonix/internal/event"
)

func TestConfirmHistoricalExperienceUseRequiresASecondUserDecision(t *testing.T) {
	request := graph.HistoricalExperienceRequest{
		ID: "history-request", TaskHash: "task", RevisionHash: "revision", UserQuote: "参考以前", Query: "fix parser", Mode: graph.HistoricalSuggest,
	}
	suggestions := []graph.HistoricalExperienceSuggestion{{
		RequestID: request.ID, EpisodeID: "episode-1", SuggestedUse: "adapt", Facts: []string{"old baseline exposed a parser boundary"},
		Attributions: []string{"private attribution must not be displayed"}, Actions: []string{"private action trace must not be displayed"},
		CurrentDifferences: []string{"repository revision changed"}, EvidenceIDs: []string{"memory-review"}, Mode: graph.HistoricalSuggest,
	}}
	confirmation, err := confirmHistoricalExperienceUse(context.Background(), func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		if len(questions) != 1 || questions[0].Header != "AIP 历史经验" {
			t.Fatalf("unexpected question: %#v", questions)
		}
		if strings.Contains(questions[0].Prompt, "private attribution") || strings.Contains(questions[0].Prompt, "private action") {
			t.Fatalf("history confirmation exposed non-fact content: %s", questions[0].Prompt)
		}
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{historyReuseChoice}}}, nil
	}, request, suggestions)
	if err != nil || !confirmation.ReuseConfirmed || confirmation.Decision != "reuse-confirmed" {
		t.Fatalf("confirmation=%#v err=%v", confirmation, err)
	}
}

func TestConfirmHistoricalExperienceUseCanDeclineProjection(t *testing.T) {
	request := graph.HistoricalExperienceRequest{ID: "history-request", TaskHash: "task", RevisionHash: "revision", UserQuote: "参考以前", Query: "fix parser", Mode: graph.HistoricalSuggest}
	confirmation, err := confirmHistoricalExperienceUse(context.Background(), func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{historyDeclineChoice}}}, nil
	}, request, nil)
	if err != nil || confirmation.ReuseConfirmed || confirmation.Decision != "reuse-declined" {
		t.Fatalf("confirmation=%#v err=%v", confirmation, err)
	}
}
