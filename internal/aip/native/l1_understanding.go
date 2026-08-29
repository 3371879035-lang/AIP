package native

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/event"
)

const (
	understandingConfirmedLabel = "理解一致，继续"
	understandingRevisionLabel  = "有偏差，暂停本轮"
)

// l1UnderstandingCorrectionSource keeps the original user request authoritative
// while making a typed correction explicit for one bounded re-alignment pass.
// It is semantic input, not an execution instruction or a new top-level task.
func l1UnderstandingCorrectionSource(request, correction string) string {
	request = strings.TrimSpace(request)
	correction = strings.TrimSpace(correction)
	if correction == "" {
		return request
	}
	return request + "\n\n[User correction to AIP's understanding; same task]\n" + correction
}

func buildL1UnderstandingPublication(
	brief contract.IdeaBrief,
	frame semantic.MeaningFrame,
	draft contract.IntentDraft,
	route scope.RouteDecision,
	preference userAssurancePreference,
	projectEmpty bool,
) contract.L1UnderstandingPublication {
	brief = contract.NormalizeBrief(brief)
	frame = semantic.NormalizeMeaningFrame(frame)
	draft = contract.NormalizeIntentDraft(draft)

	interpretation := strings.TrimSpace(brief.IntentSummary)
	if interpretation == "" {
		interpretation = strings.TrimSpace(frame.Goal)
	}
	rawRequest := strings.TrimSpace(frame.RawRequest)
	hasStructuredBrief := false
	for _, requirement := range brief.Requirements {
		if candidate := strings.TrimSpace(requirement); candidate != "" && candidate != rawRequest {
			hasStructuredBrief = true
			break
		}
	}
	requirements := make([]string, 0, len(frame.Requirements)+len(brief.Requirements))
	for _, requirement := range frame.Requirements {
		if hasStructuredBrief && strings.TrimSpace(requirement.Description) == rawRequest {
			continue
		}
		requirements = append(requirements, requirement.Description)
	}
	requirements = contract.NormalizeStrings(append(requirements, brief.Requirements...))
	boundaries := append([]string(nil), frame.NonGoals...)
	boundaries = append(boundaries, frame.Invariants...)
	boundaries = append(boundaries, frame.PrivacyBoundaries...)
	boundaries = append(boundaries, brief.NonGoals...)
	boundaries = contract.NormalizeStrings(append(boundaries, draft.NonGoals...))
	goal := strings.TrimSpace(frame.Goal)
	if interpretation != "" && goal == rawRequest {
		goal = interpretation
	}
	observableOutcomes := contract.NormalizeStrings(append([]string(nil), frame.ObservableOutcomes...))
	if interpretation != "" && len(observableOutcomes) == 1 && strings.TrimSpace(observableOutcomes[0]) == rawRequest {
		observableOutcomes = nil
	}
	unresolved := make([]string, 0, len(frame.Unknowns))
	for _, unknown := range frame.Unknowns {
		if strings.TrimSpace(unknown.Question) != "" {
			unresolved = append(unresolved, unknown.Question)
		}
	}

	reasons := understandingConfirmationReasons(brief, frame, draft, route, preference, projectEmpty, requirements)
	stateChangeRequired := route.Kind != scope.RouteExplore
	if brief.StateChangeRequired != nil {
		stateChangeRequired = *brief.StateChangeRequired
	}
	status := "not-required"
	if len(reasons) > 0 {
		status = "awaiting-user"
	}
	return contract.L1UnderstandingPublication{
		Version: contract.Version, IntentID: draft.ID,
		Interpretation: interpretation, Goal: goal,
		ObservableOutcomes:       observableOutcomes,
		Requirements:             requirements,
		Boundaries:               boundaries,
		StateChangeRequired:      stateChangeRequired,
		UnresolvedValueQuestions: contract.NormalizeStrings(unresolved),
		ExplanationLevel:         draft.ExplanationLevel,
		ConfirmationRequired:     len(reasons) > 0,
		ConfirmationReason:       strings.Join(reasons, ","),
		ConfirmationStatus:       status,
		EvidenceRefs: contract.NormalizeStrings(append(
			[]string{"source:user-request", "idea-brief.json", "meaning-frame.json"},
			frame.EvidenceRefs...,
		)),
	}
}

func understandingConfirmationReasons(
	brief contract.IdeaBrief,
	frame semantic.MeaningFrame,
	draft contract.IntentDraft,
	route scope.RouteDecision,
	preference userAssurancePreference,
	projectEmpty bool,
	effectiveRequirements []string,
) []string {
	reasons := make([]string, 0, 6)
	if route.Kind == scope.RouteAmbiguousProgramming {
		reasons = append(reasons, "ambiguous-request")
	}
	if len(frame.Decisions) > 0 || len(draft.Decisions) > 0 {
		reasons = append(reasons, "confirmed-value-decisions")
	}
	if len(brief.Unknowns) > 0 || len(frame.Unknowns) > 0 {
		reasons = append(reasons, "unresolved-user-decision")
	}
	irreversible, external, sensitive := requestRiskSignals(frame.RawRequest)
	if irreversible > 0 || len(sensitive) > 0 {
		reasons = append(reasons, "irreversible-or-sensitive-work")
	}
	if external > 0 {
		reasons = append(reasons, "external-capability-or-dependency")
	}
	// A parent admission may add a routine guard such as "leave other content
	// unchanged". Keep it visible, but only block for a boundary independently
	// represented by the semantic frame or compiled draft.
	semanticBoundaries := append([]string{}, frame.NonGoals...)
	semanticBoundaries = append(semanticBoundaries, frame.Invariants...)
	semanticBoundaries = append(semanticBoundaries, frame.PrivacyBoundaries...)
	semanticBoundaries = append(semanticBoundaries, draft.NonGoals...)
	if len(contract.NormalizeStrings(semanticBoundaries)) > 0 {
		reasons = append(reasons, "meaningful-unacceptable-result")
	}
	if len(contract.NormalizeStrings(effectiveRequirements)) >= 3 {
		reasons = append(reasons, "multipart-observable-requirements")
	}
	if projectEmpty {
		reasons = append(reasons, "empty-project")
	}
	if preference.Explicit && graph.AtLeast(preference.Requested, graph.AssuranceA2) {
		reasons = append(reasons, "user-requested-planned-or-full-mode")
	}
	return contract.NormalizeStrings(reasons)
}

func formatL1UnderstandingPublication(publication contract.L1UnderstandingPublication, profile graph.UserProfile) string {
	lines := []string{"我对需求的理解：" + publication.Interpretation}
	if publication.StateChangeRequired {
		lines = append(lines, "本轮方式：确认后进入受限的工程执行。")
	} else {
		lines = append(lines, "本轮方式：只读分析，不修改工程或外部状态。")
	}
	if strings.TrimSpace(publication.Goal) != "" && strings.TrimSpace(publication.Goal) != strings.TrimSpace(publication.Interpretation) {
		lines = append(lines, "你最终要得到："+publication.Goal)
	}
	if len(publication.ObservableOutcomes) > 0 {
		lines = append(lines, "完成后可观察到："+strings.Join(publication.ObservableOutcomes, "；"))
	}
	if len(publication.Requirements) > 0 {
		lines = append(lines, "需要满足："+strings.Join(publication.Requirements, "；"))
	}
	if len(publication.Boundaries) > 0 {
		lines = append(lines, "不会越过的边界："+strings.Join(publication.Boundaries, "；"))
	}
	if len(publication.UnresolvedValueQuestions) > 0 {
		lines = append(lines, "仍需你决定："+strings.Join(publication.UnresolvedValueQuestions, "；"))
	}
	if profile == graph.Guided || profile == graph.Foundational {
		lines = append(lines, "具体实现由 AIP 在这些边界内规划，不需要你选择文件、框架或命令。")
	}
	if profile == graph.Foundational {
		lines = append(lines, "你只需要确认想得到的功能、不能发生的事情和验收结果；真实测试仍由 Harness 负责。")
	}
	return strings.Join(lines, "\n")
}

// confirmedMeaningFrameFromPublication compiles exactly the ordinary-language
// meaning the user saw and confirmed. Before confirmation, model decomposition
// remains advisory; after confirmation it becomes explicit user authority.
func confirmedMeaningFrameFromPublication(publication contract.L1UnderstandingPublication, rawRequest string) semantic.MeaningFrame {
	goal := strings.TrimSpace(publication.Goal)
	if goal == "" {
		goal = strings.TrimSpace(publication.Interpretation)
	}
	requirements := contract.NormalizeStrings(publication.Requirements)
	if len(requirements) == 0 && goal != "" {
		requirements = []string{goal}
	}
	frame := semantic.MeaningFrame{
		ID:                 strings.TrimSpace(publication.IntentID),
		RawRequest:         strings.TrimSpace(rawRequest),
		Goal:               goal,
		ObservableOutcomes: contract.NormalizeStrings(publication.ObservableOutcomes),
		NonGoals:           contract.NormalizeStrings(publication.Boundaries),
		EvidenceRefs: contract.NormalizeStrings(append(
			append([]string(nil), publication.EvidenceRefs...),
			"source:user-confirmed-understanding",
		)),
		ExplanationLevel: publication.ExplanationLevel,
	}
	if len(frame.ObservableOutcomes) == 0 {
		frame.ObservableOutcomes = append([]string(nil), requirements...)
	}
	for index, description := range requirements {
		frame.Requirements = append(frame.Requirements, semantic.MeaningRequirement{
			ID:          fmt.Sprintf("req-%03d", index+1),
			Description: description,
			Semantics:   canonicalBehaviorSemantics(description),
			SourceRefs:  []string{"source:user-confirmed-understanding"},
		})
	}
	return semantic.NormalizeMeaningFrame(frame)
}

func askL1UnderstandingConfirmation(
	ctx context.Context,
	ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error),
	publication contract.L1UnderstandingPublication,
) (string, bool, error) {
	if ask == nil {
		return "", false, errors.New("L1 understanding confirmation requires an Ask channel")
	}
	answers, err := ask(ctx, []event.AskQuestion{{
		ID:     "aip-understanding-" + publication.IntentID,
		Header: "AIP 理解确认",
		Prompt: "以上理解有没有偏差？可以选择继续，也可以直接输入需要纠正或补充的内容。",
		Options: []event.AskOption{
			{Label: understandingConfirmedLabel, Description: "按已经说明的目标、边界和可观察结果进入技术规划。"},
			{Label: understandingRevisionLabel, Description: "本轮不冻结需求、不修改代码，回到会话补充后再继续。"},
		},
	}})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 {
		return "", false, errors.New("L1 understanding confirmation was not answered")
	}
	answer := strings.TrimSpace(answers[0].Selected[0])
	if answer == "" {
		return "", false, errors.New("L1 understanding confirmation was empty")
	}
	return answer, answer == understandingConfirmedLabel, nil
}

func (c *Coordinator) emitL1UnderstandingPublication(publication contract.L1UnderstandingPublication, profile graph.UserProfile) {
	formatted := formatL1UnderstandingPublication(publication, profile)
	if strings.TrimSpace(formatted) == "" {
		return
	}
	c.mu.RLock()
	publish := c.publishL1Message
	c.mu.RUnlock()
	if publish != nil {
		publish(context.Background(), formatted)
	}
	if c.Sink != nil {
		c.Sink.Emit(event.Event{
			Kind: event.Notice, Level: event.LevelInfo, Text: "AIP L1 需求理解",
			Detail: formatted, Source: "aip-l1",
		})
	}
}
