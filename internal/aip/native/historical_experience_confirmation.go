package native

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"reasonix/internal/aip/graph"
	"reasonix/internal/event"
)

const (
	historyReuseChoice   = "复用建议并重新验证"
	historyDeclineChoice = "仅查看建议，按当前任务继续"
)

// historicalExperienceConfirmation is a Host-recorded user decision about a
// suggestion-only history lookup. It is deliberately separate from the
// historical request: the original wording authorizes inspection, while this
// record alone authorizes an L2/L3 advisory projection.
type historicalExperienceConfirmation struct {
	RequestID      string `json:"request_id"`
	TaskHash       string `json:"task_hash"`
	RevisionHash   string `json:"revision_hash"`
	CandidateCount int    `json:"candidate_count"`
	Decision       string `json:"decision"`
	Selected       string `json:"selected"`
	ReuseConfirmed bool   `json:"reuse_confirmed"`
}

func confirmHistoricalExperienceUse(ctx context.Context, ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error), request graph.HistoricalExperienceRequest, suggestions []graph.HistoricalExperienceSuggestion) (historicalExperienceConfirmation, error) {
	if err := request.Validate(); err != nil {
		return historicalExperienceConfirmation{}, err
	}
	if request.Mode != graph.HistoricalSuggest {
		return historicalExperienceConfirmation{}, errors.New("historical confirmation requires suggestion mode")
	}
	if ask == nil {
		return historicalExperienceConfirmation{}, errors.New("historical experience confirmation requires an interactive Ask channel")
	}
	confirmation := historicalExperienceConfirmation{
		RequestID: request.ID, TaskHash: request.TaskHash, RevisionHash: request.RevisionHash,
		CandidateCount: len(suggestions),
	}
	answers, err := ask(ctx, []event.AskQuestion{{
		ID:     "aip-history-reuse-" + request.ID,
		Header: "AIP 历史经验",
		Prompt: historicalExperiencePrompt(suggestions),
		Options: []event.AskOption{
			{Label: historyReuseChoice, Description: "把这些经历仅作为本次任务的候选参考；不会继承旧成功状态，仍会运行当前验收。"},
			{Label: historyDeclineChoice, Description: "保留这次查询的审计记录，但不把历史经历提供给 L2 或 L3。"},
		},
	}})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 {
		if err != nil {
			return historicalExperienceConfirmation{}, err
		}
		return historicalExperienceConfirmation{}, errors.New("historical experience confirmation was not answered")
	}
	confirmation.Selected = strings.TrimSpace(answers[0].Selected[0])
	switch confirmation.Selected {
	case historyReuseChoice:
		confirmation.Decision = "reuse-confirmed"
		confirmation.ReuseConfirmed = true
	case historyDeclineChoice:
		confirmation.Decision = "reuse-declined"
	default:
		return historicalExperienceConfirmation{}, fmt.Errorf("unknown historical experience choice %q", confirmation.Selected)
	}
	return confirmation, nil
}

// historicalExperiencePrompt deliberately contains only archival facts and
// state-difference limitations. It never displays private transcripts,
// unbounded action traces, or an old task's hidden tests.
func historicalExperiencePrompt(suggestions []graph.HistoricalExperienceSuggestion) string {
	const limit = 3
	lines := []string{
		"你明确要求参考以前的经历。以下内容只是带来源状态差异的建议，不会自动改变本次任务、范围、验收或成功状态。",
	}
	for index, suggestion := range suggestions {
		if index >= limit {
			break
		}
		fact := "没有可复用的已发布事实"
		if len(suggestion.Facts) > 0 {
			fact = shortHistoricalText(strings.Join(suggestion.Facts, "；"), 180)
		}
		line := fmt.Sprintf("- %s：%s", suggestion.EpisodeID, fact)
		if len(suggestion.CurrentDifferences) > 0 {
			line += "；当前差异：" + shortHistoricalText(strings.Join(suggestion.CurrentDifferences, "；"), 140)
		}
		if len(suggestion.Limitations) > 0 {
			line += "；限制：" + shortHistoricalText(strings.Join(suggestion.Limitations, "；"), 120)
		}
		lines = append(lines, line)
	}
	if len(suggestions) > limit {
		lines = append(lines, fmt.Sprintf("另有 %d 条候选未在此展示。", len(suggestions)-limit))
	}
	lines = append(lines, "是否将这些建议作为本次任务的候选参考，并在当前环境中重新验证？")
	return strings.Join(lines, "\n")
}

func shortHistoricalText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 || utf8.RuneCountInString(value) <= limit {
		return value
	}
	return string([]rune(value)[:limit]) + "..."
}
