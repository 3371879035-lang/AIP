package native

import (
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/intent"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/sandbox"
)

func fallbackBrief(request string, evidence []string, alignErr error) contract.IdeaBrief {
	runRequired := true
	stateChangeRequired := true
	brief := contract.IdeaBrief{
		Version: contract.Version, ID: "idea-" + shortID(request), RawRequest: request,
		IntentSummary: strings.TrimSpace(request), RunRequired: &runRequired, StateChangeRequired: &stateChangeRequired, Requirements: []string{strings.TrimSpace(request)},
		NonGoals:     []string{"do not modify files outside approved scope", "do not install dependencies"},
		EvidenceRefs: evidence,
	}
	if alignErr != nil {
		brief.Unknowns = []string{"Alignment output could not be validated: " + alignErr.Error()}
	}
	return contract.NormalizeBrief(brief)
}

func intentDraftFromBrief(brief contract.IdeaBrief, route scope.RouteDecision, alignmentFailed bool) contract.IntentDraft {
	brief = contract.NormalizeBrief(brief)
	ambiguous := route.Kind == scope.RouteAmbiguousProgramming
	goal := brief.IntentSummary
	requirements := make([]contract.IntentRequirement, 0, len(brief.Requirements))
	var outcomes, nonGoals []string
	if !ambiguous {
		// For an explicit code task, the user's own request is the frozen
		// semantic authority. Model decomposition remains in IdeaBrief for
		// explanation and audit, but cannot silently add requirements or
		// non-goals that the user never chose.
		confirmed := strings.TrimSpace(brief.RawRequest)
		if confirmed == "" {
			confirmed = strings.TrimSpace(brief.IntentSummary)
		}
		goal = confirmed
		requirements = []contract.IntentRequirement{{ID: "req-001", Description: confirmed}}
		outcomes = []string{confirmed}
		nonGoals = nil
	} else {
		goal = brief.RawRequest
	}
	var unknowns []contract.IntentUnknown
	if ambiguous {
		reason := "宽泛请求中的模型解释只是待确认假设，不能直接冻结为需求。"
		if alignmentFailed {
			reason = "模型对齐输出无法验证，AIP 不能把失败结果静默当作已确认意图。"
		}
		unknowns = []contract.IntentUnknown{visibleOutcomeUnknown(reason)}
	}
	draft := contract.IntentDraft{
		Version: contract.Version, ID: brief.ID, RawRequest: brief.RawRequest, Goal: goal,
		ObservableOutcomes: outcomes, Requirements: requirements,
		NonGoals: nonGoals, Unknowns: unknowns, EvidenceRefs: brief.EvidenceRefs,
		ExplanationLevel: explanationLevel(brief.RawRequest, ambiguous),
	}
	return contract.NormalizeIntentDraft(draft)
}

func meaningFrameFromBrief(brief contract.IdeaBrief, route scope.RouteDecision, alignmentFailed bool) semantic.MeaningFrame {
	brief = contract.NormalizeBrief(brief)
	if outline, ok := parseExplicitTaskOutline(brief.RawRequest); ok {
		return explicitMeaningFrame(brief, outline)
	}
	ambiguous := route.Kind == scope.RouteAmbiguousProgramming
	frame := semantic.MeaningFrame{
		ID: brief.ID, RawRequest: brief.RawRequest, Goal: brief.RawRequest,
		EvidenceRefs: brief.EvidenceRefs, ExplanationLevel: explanationLevel(brief.RawRequest, ambiguous),
	}
	if !ambiguous {
		result := strings.TrimSpace(brief.RawRequest)
		if result == "" {
			result = strings.TrimSpace(brief.IntentSummary)
		}
		frame.Goal = result
		frame.ObservableOutcomes = []string{result}
		// Alignment can make useful plans, but its decomposition is not user
		// authority. Freeze exactly what the explicit requester said; later
		// nodes may use the alignment output only as a candidate explanation.
		frame.Requirements = []semantic.MeaningRequirement{{
			ID: "req-001", Description: result,
			Semantics: canonicalBehaviorSemantics(result), SourceRefs: []string{"source:user-request"},
		}}
		for _, boundary := range explicitlyConfirmedStatements(brief.RawRequest, brief.NonGoals) {
			frame = semantic.ApplyBoundarySelection(frame, boundary, "")
		}
		return semantic.NormalizeMeaningFrame(frame)
	}

	// A vague request starts as a single user-authored candidate. Guidance
	// replaces it with the user's selected visible outcome; model hypotheses
	// remain audit material and cannot silently become frozen requirements.
	frame.Requirements = []semantic.MeaningRequirement{{
		ID: "req-candidate-001", Description: brief.RawRequest,
		Semantics: canonicalBehaviorSemantics(brief.RawRequest), SourceRefs: []string{"source:user-request"},
	}}
	frame.Unknowns = meaningUnknowns(brief.RawRequest, alignmentFailed)
	return semantic.NormalizeMeaningFrame(frame)
}

func canonicalBehaviorSemantics(observableResult string) contract.RequirementSemantics {
	return contract.RequirementSemantics{
		Subject: "intended user", Trigger: "the requested capability is used", ObservableResult: observableResult,
	}
}

func explicitlyConfirmedStatements(rawRequest string, candidates []string) []string {
	normalizedRequest := normalizeGroundingText(rawRequest)
	confirmed := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		normalizedCandidate := normalizeGroundingText(candidate)
		if candidate != "" && (strings.Contains(normalizedRequest, normalizedCandidate) || groundedEllipticalNonGoal(normalizedRequest, normalizedCandidate)) {
			confirmed = append(confirmed, candidate)
		}
	}
	return contract.NormalizeStrings(confirmed)
}

func normalizeGroundingText(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
}

var negativeStatementPrefixes = []string{
	"不要求", "不需要", "无需", "不必", "不要", "不得", "禁止", "不能",
	"does not require", "do not require", "not required", "do not", "must not", "should not", "without",
}

func groundedEllipticalNonGoal(normalizedRequest, normalizedCandidate string) bool {
	core := ""
	for _, prefix := range negativeStatementPrefixes {
		if strings.HasPrefix(normalizedCandidate, prefix) {
			core = strings.TrimSpace(strings.TrimLeft(normalizedCandidate[len(prefix):], ":：,，;；"))
			break
		}
	}
	if len(core) < 2 {
		return false
	}
	for offset := 0; offset < len(normalizedRequest); {
		relative := strings.Index(normalizedRequest[offset:], core)
		if relative < 0 {
			return false
		}
		coreStart := offset + relative
		segmentStart := strings.LastIndexAny(normalizedRequest[:coreStart], "\n\r。！？!?；;") + 1
		beforeCore := normalizedRequest[segmentStart:coreStart]
		negativeTail, grounded := tailAfterLastNegativeMarker(beforeCore)
		if grounded && !scopeReversedBeforeCore(negativeTail) && !positiveRequirementAfterCore(normalizedRequest[coreStart+len(core):]) {
			return true
		}
		offset = coreStart + len(core)
	}
	return false
}

func tailAfterLastNegativeMarker(value string) (string, bool) {
	lastIndex, markerLength := -1, 0
	for _, marker := range negativeStatementPrefixes {
		if index := strings.LastIndex(value, marker); index > lastIndex {
			lastIndex, markerLength = index, len(marker)
		}
	}
	if lastIndex < 0 {
		return "", false
	}
	return value[lastIndex+markerLength:], true
}

func scopeReversedBeforeCore(value string) bool {
	for _, marker := range []string{"但是", "但", "然而", "不过", "必须", "需要", "应当", " but ", " however ", " must ", " required ", " should "} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

func positiveRequirementAfterCore(value string) bool {
	if boundary := strings.IndexAny(value, "\n\r。！？!?；;，,"); boundary >= 0 {
		value = value[:boundary]
	}
	for _, marker := range []string{"必须", "需要", "应当", "务必", " must ", " required ", " should "} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

func meaningUnknowns(request string, alignmentFailed bool) []contract.IntentUnknown {
	reason := "宽泛请求中的模型解释只是待确认假设，不能直接冻结为需求。"
	if alignmentFailed {
		reason = "模型对齐输出无法验证，AIP 不能把失败结果静默当作已确认意图。"
	}
	unknowns := []contract.IntentUnknown{visibleOutcomeUnknown(reason)}
	unknowns = append(unknowns,
		valueUnknown("unknown-boundary", "首个可验收版本明确不处理什么？", "边界会改变实现范围和验收标准。"),
		valueUnknown("unknown-acceptance", "你准备用什么看得见的结果判断它真的完成了？", "验收方式决定检查系统需要冻结哪些证据。"),
	)
	return unknowns
}

func valueUnknown(id, question, reason string) contract.IntentUnknown {
	return contract.IntentUnknown{
		ID: id, Question: question, Impact: contract.ImpactHigh, Reason: reason,
		Options: []contract.GuidanceOption{{
			Label: "直接描述你的取舍", Recommended: true,
			Outcome:  "把用户可见的选择记录进语义 revision。",
			Tradeoff: "多一次确认，但避免由模型代替用户决定价值取舍。",
		}, {Label: "暂停本次任务", Outcome: "不启动 Builder", Tradeoff: "保留当前证据，之后再继续。"}},
	}
}

func applyMeaningGuidanceSelection(frame semantic.MeaningFrame, unknown contract.IntentUnknown, selected, source string) (semantic.MeaningFrame, contract.GuidanceDecision, error) {
	selected = strings.TrimSpace(selected)
	if selected == "" {
		return semantic.MeaningFrame{}, contract.GuidanceDecision{}, errors.New("guidance selection is empty")
	}
	for _, option := range unknown.Options {
		if option.Label != selected {
			continue
		}
		if !option.Recommended {
			return semantic.MeaningFrame{}, contract.GuidanceDecision{}, errors.New("guidance-stopped")
		}
		return semantic.MeaningFrame{}, contract.GuidanceDecision{}, errors.New("guidance-requires-free-text")
	}
	decision := contract.GuidanceDecision{
		Version: contract.Version, IntentID: frame.ID, QuestionID: unknown.ID,
		Selected: selected, Source: source, Rationale: "用户确认了会改变程序语义的价值取舍。",
		Outcome: selected, Tradeoff: "增加一次确认，但避免模型把技术猜测当作用户决定。",
		Risk:          "自然语言仍可能遗漏边界；SpecChecker 和 Verifier 会在执行前独立检查。",
		Reversibility: "Worker 启动前可创建新 revision 修改该决定。",
		EvidenceRefs:  frame.EvidenceRefs, Alternatives: append([]contract.GuidanceOption(nil), unknown.Options...),
	}
	updated, err := semantic.ApplyMeaningDecision(frame, decision)
	if err != nil {
		return semantic.MeaningFrame{}, contract.GuidanceDecision{}, err
	}
	if unknown.ID == "unknown-visible-outcome" && len(updated.Requirements) == 1 {
		updated.Requirements[0].Description = selected
		updated.Requirements[0].Semantics.ObservableResult = selected
		updated.Requirements[0].DecisionIDs = contract.NormalizeStrings(append(updated.Requirements[0].DecisionIDs, unknown.ID))
	}
	return semantic.NormalizeMeaningFrame(updated), decision, nil
}

func visibleOutcomeUnknown(reason string) contract.IntentUnknown {
	return contract.IntentUnknown{
		ID:       "unknown-visible-outcome",
		Question: "你希望这个功能首先交付什么看得见、可验收的结果？请直接输入结果，不需要选择技术方案。",
		Impact:   contract.ImpactHigh, Reason: reason,
		Options: []contract.GuidanceOption{
			{
				Label: "输入具体可验收结果", Recommended: true,
				Outcome:  "用自由文本描述你实际想看到的结果，AIP 再把它冻结为需求。",
				Tradeoff: "会多一次确认，但可避免模型把技术猜测当成你的真实目标。",
			},
			{
				Label: "暂停本次任务", Outcome: "不启动 Builder",
				Tradeoff: "保留当前证据，之后可以继续补充需求。",
			},
		},
	}
}

func applyGuidanceSelection(draft contract.IntentDraft, unknown contract.IntentUnknown, selected, source string) (contract.IntentDraft, contract.GuidanceDecision, error) {
	selected = strings.TrimSpace(selected)
	if selected == "" {
		return contract.IntentDraft{}, contract.GuidanceDecision{}, errors.New("guidance selection is empty")
	}
	var option *contract.GuidanceOption
	for i := range unknown.Options {
		if unknown.Options[i].Label == selected {
			option = &unknown.Options[i]
			break
		}
	}
	if option != nil {
		if !option.Recommended {
			return contract.IntentDraft{}, contract.GuidanceDecision{}, errors.New("guidance-stopped")
		}
		return contract.IntentDraft{}, contract.GuidanceDecision{}, errors.New("guidance-requires-free-text")
	}
	decision := contract.GuidanceDecision{
		Version: contract.Version, IntentID: draft.ID, QuestionID: unknown.ID,
		Selected: selected, Source: source,
		Rationale:     "用户用自由文本确认了可观察、可验收的结果；该回答取代模型尚未确认的意图假设。",
		Outcome:       selected,
		Tradeoff:      "增加一次需求确认，但避免技术猜测被误当作用户目标。",
		Risk:          "自然语言结果仍可能遗漏边界；Verifier 会在执行前补充可检验案例。",
		Reversibility: "Worker 启动前可以创建新需求 revision 修改该决定。",
		EvidenceRefs:  draft.EvidenceRefs,
		Alternatives:  append([]contract.GuidanceOption{}, unknown.Options...),
	}
	updated, err := intent.ApplyGuidance(draft, decision)
	if err != nil {
		return contract.IntentDraft{}, contract.GuidanceDecision{}, err
	}
	if unknown.ID == "unknown-visible-outcome" {
		updated.Goal = selected
		updated.ObservableOutcomes = []string{selected}
	}
	updated.Requirements = append(updated.Requirements, contract.IntentRequirement{
		ID: fmt.Sprintf("req-guidance-%03d", len(updated.Decisions)), Description: selected,
	})
	return contract.NormalizeIntentDraft(updated), decision, nil
}

func explanationLevel(request string, needsGuidance bool) contract.ExplanationLevel {
	lower := strings.ToLower(strings.TrimSpace(request))
	noviceSignals := []string{"不懂编程", "没有接触过编程", "编程小白", "完全不懂", "beginner", "novice", "no programming experience"}
	for _, signal := range noviceSignals {
		if strings.Contains(lower, signal) {
			return contract.ExplanationFoundational
		}
	}
	if needsGuidance {
		return contract.ExplanationGuided
	}
	return contract.ExplanationConcise
}

func verificationPreflight(commands []aipruntime.CommandSpec, requireSandbox bool) error {
	if len(commands) == 0 {
		return errors.New("verification-unavailable")
	}
	if requireSandbox {
		for _, command := range commands {
			if command.EnforceSandbox && !sandbox.Available() {
				return errors.New("sandbox-unavailable")
			}
		}
	}
	return nil
}

func acceptanceFromIntent(draft contract.IntentDraft, proposal contract.ScopeProposal, commands []aipruntime.CommandSpec) (contract.AcceptanceBundle, error) {
	criteria := make([]contract.AcceptanceCriterion, 0, len(draft.Requirements)*max(1, len(commands)))
	for i, requirement := range draft.Requirements {
		if len(commands) == 0 {
			criteria = append(criteria, contract.AcceptanceCriterion{
				ID: fmt.Sprintf("accept-%03d-manual", i+1), RequirementIDs: []string{requirement.ID},
				Kind: "manual", Description: requirement.Description,
				Expected:     "The delivered candidate visibly satisfies this requirement; automatic verification is not yet available.",
				EvidenceRefs: []string{"candidate-review-required"},
			})
			continue
		}
		for j, command := range commands {
			criteria = append(criteria, contract.AcceptanceCriterion{
				ID: fmt.Sprintf("accept-%03d-%03d", i+1, j+1), RequirementIDs: []string{requirement.ID},
				Kind: "command", CommandID: command.ID,
				Description:  requirement.Description,
				Expected:     "The trusted verification command exits successfully.",
				EvidenceRefs: []string{"trusted-command:" + command.ID},
			})
		}
	}
	intentHash, err := contract.SHA256(contract.NormalizeIntentDraft(draft))
	if err != nil {
		return contract.AcceptanceBundle{}, err
	}
	scopeHash, err := contract.SHA256(contract.NormalizeScope(proposal))
	if err != nil {
		return contract.AcceptanceBundle{}, err
	}
	bundle := contract.NormalizeAcceptanceBundle(contract.AcceptanceBundle{
		Version: contract.Version, IntentID: draft.ID, IntentSHA256: intentHash,
		ScopeSHA256: scopeHash, Criteria: criteria, Frozen: true,
	})
	if readiness := intent.CheckReadiness(draft, bundle); !readiness.Ready {
		return contract.AcceptanceBundle{}, fmt.Errorf("generated acceptance is not ready: %s", strings.Join(readiness.BlockingReasons, "; "))
	}
	return bundle, nil
}

// manualAcceptancePlan freezes what must be reviewed without pretending that
// a project already has an executable oracle. It permits the Worker to produce
// a candidate while mechanically preventing automatic Ready/Completed claims.
func manualAcceptancePlan(draft contract.IntentDraft) (contract.AcceptancePlan, string, error) {
	draft = contract.NormalizeIntentDraft(draft)
	requirements := make([]contract.Requirement, 0, len(draft.Requirements))
	cases := make([]contract.BehaviorCase, 0, len(draft.Requirements))
	for index, requirement := range draft.Requirements {
		requirements = append(requirements, contract.Requirement{ID: requirement.ID, Description: requirement.Description})
		cases = append(cases, contract.BehaviorCase{
			ID: fmt.Sprintf("manual-%03d", index+1), RequirementIDs: []string{requirement.ID}, Kind: contract.BehaviorPositive,
			Given:        "the confirmed task and its authorized inputs",
			When:         "the candidate is reviewed in an environment capable of exercising the requested result",
			Then:         requirement.Description,
			OracleHint:   "manual review is required because no independent executable verifier existed before implementation",
			EvidenceRefs: []string{"candidate-review-required"},
		})
	}
	intentHash, err := contract.SHA256(draft)
	if err != nil {
		return contract.AcceptancePlan{}, "", err
	}
	return intent.FreezeAcceptancePlan(requirements, contract.AcceptancePlan{
		Version: contract.Version, IntentID: draft.ID, IntentSHA256: intentHash,
		Mode: contract.VerificationManual, Cases: cases,
	})
}
