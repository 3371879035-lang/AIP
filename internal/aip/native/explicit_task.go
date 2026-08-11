package native

import (
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/semantic"
)

// explicitTaskOutline is an optional user-authored task record. It is not a
// programming language and does not interpret model output: every value comes
// directly from a labelled line in the user's request.
type explicitTaskOutline struct {
	Outcome       string
	Boundary      string
	Privacy       string
	Reversibility string
	Acceptance    string
}

func parseExplicitTaskOutline(raw string) (explicitTaskOutline, bool) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	foundHeader := false
	current := ""
	outline := explicitTaskOutline{}
	for _, line := range lines {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(line), "-"), "*"))
		if line == "" {
			continue
		}
		if !foundHeader {
			if isExplicitTaskHeader(line) {
				foundHeader = true
			}
			continue
		}
		key, value, hasField := explicitTaskField(line)
		if hasField {
			current = key
			appendExplicitTaskValue(&outline, current, value)
			continue
		}
		if current != "" {
			appendExplicitTaskValue(&outline, current, line)
		}
	}
	if !foundHeader || outline.Outcome == "" || outline.Boundary == "" || outline.Privacy == "" || outline.Reversibility == "" || outline.Acceptance == "" {
		return explicitTaskOutline{}, false
	}
	return outline, true
}

func isExplicitTaskHeader(line string) bool {
	line = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(line, ":"), "：")))
	return line == "aip task" || line == "aip 任务"
}

func explicitTaskField(line string) (string, string, bool) {
	separator := strings.IndexAny(line, ":：")
	if separator < 0 {
		return "", "", false
	}
	key := strings.ToLower(strings.TrimSpace(line[:separator]))
	value := strings.TrimSpace(line[separator+len(string([]rune(line[separator:])[0])):])
	switch key {
	case "outcome", "result", "结果", "可见结果":
		return "outcome", value, true
	case "boundary", "non-goal", "non goal", "边界", "不做", "禁止":
		return "boundary", value, true
	case "privacy", "隐私":
		return "privacy", value, true
	case "reversibility", "执行方式", "可逆性":
		return "reversibility", value, true
	case "acceptance", "验收":
		return "acceptance", value, true
	default:
		return "", "", false
	}
}

func appendExplicitTaskValue(outline *explicitTaskOutline, field, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	appendValue := func(target *string) {
		if *target == "" {
			*target = value
			return
		}
		*target += " " + value
	}
	switch field {
	case "outcome":
		appendValue(&outline.Outcome)
	case "boundary":
		appendValue(&outline.Boundary)
	case "privacy":
		appendValue(&outline.Privacy)
	case "reversibility":
		appendValue(&outline.Reversibility)
	case "acceptance":
		appendValue(&outline.Acceptance)
	}
}

func explicitMeaningFrame(brief contract.IdeaBrief, outline explicitTaskOutline) semantic.MeaningFrame {
	decisionIDs := []string{
		"unknown-visible-outcome", "unknown-boundary", "unknown-privacy", "unknown-reversibility", "unknown-acceptance",
	}
	decisions := []contract.GuidanceDecision{
		explicitTaskDecision("unknown-visible-outcome", outline.Outcome),
		explicitTaskDecision("unknown-boundary", outline.Boundary),
		explicitTaskDecision("unknown-privacy", outline.Privacy),
		explicitTaskDecision("unknown-reversibility", outline.Reversibility),
		explicitTaskDecision("unknown-acceptance", outline.Acceptance),
	}
	frame := semantic.MeaningFrame{
		ID: brief.ID, RawRequest: brief.RawRequest, Goal: outline.Outcome,
		ObservableOutcomes: []string{outline.Outcome},
		PrivacyBoundaries:  []string{outline.Privacy},
		Reversibility:      outline.Reversibility, AcceptanceMode: outline.Acceptance,
		Requirements: []semantic.MeaningRequirement{{
			ID: "req-001", Description: outline.Outcome,
			Semantics: canonicalBehaviorSemantics(outline.Outcome), SourceRefs: []string{"source:user-request"},
			DecisionIDs: decisionIDs,
		}},
		Decisions: decisions, EvidenceRefs: brief.EvidenceRefs,
		ExplanationLevel: explanationLevel(brief.RawRequest, false),
	}
	frame = semantic.ApplyBoundarySelection(frame, outline.Boundary, "unknown-boundary")
	return semantic.NormalizeMeaningFrame(frame)
}

func explicitTaskDecision(questionID, choice string) contract.GuidanceDecision {
	return contract.GuidanceDecision{
		Version: contract.Version, QuestionID: questionID, Selected: choice, Source: "user-explicit-outline",
		Rationale: "The user provided this value directly in an explicit task outline.", Outcome: choice,
	}
}
