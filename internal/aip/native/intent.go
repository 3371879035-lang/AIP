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
	brief := contract.IdeaBrief{
		Version: contract.Version, ID: "idea-" + shortID(request), RawRequest: request,
		IntentSummary: strings.TrimSpace(request), Requirements: []string{strings.TrimSpace(request)},
		NonGoals:     []string{"do not modify files outside approved scope", "do not install dependencies"},
		EvidenceRefs: evidence,
	}
	if alignErr != nil {
		brief.Unknowns = []string{"Alignment output could not be validated: " + alignErr.Error()}
	}
	return contract.NormalizeBrief(brief)
}

// bootstrapIdeaBrief preserves the complete user contract as RawRequest while
// keeping its graph-facing intent compact. Exact paths and commands remain in
// the host-owned bootstrap scope, and the Verifier still receives the original
// request as provenance rather than four duplicated copies in a Worker view.
func bootstrapIdeaBrief(request string, evidence []string, bootstrap bootstrapExperimentContract) contract.IdeaBrief {
	semantics := parseBootstrapUserSemantics(request)
	summary := semantics.Goal
	if summary == "" {
		summary = "Implement the bounded bootstrap experiment in the exact approved files, preserve the read-only platform boundary, and verify it with the frozen command."
	}
	requirements := semantics.Requirements
	if len(requirements) == 0 {
		requirements = []string{summary}
	}
	return contract.NormalizeBrief(contract.IdeaBrief{
		Version:       contract.Version,
		ID:            "idea-" + shortID(request),
		RawRequest:    request,
		IntentSummary: summary,
		Requirements:  requirements,
		NonGoals: []string{
			"do not modify files outside the exact bootstrap scope",
			"do not install dependencies or claim unverified platform execution",
		},
		EvidenceRefs: append(append([]string(nil), evidence...), bootstrap.ReadPaths...),
	})
}

type bootstrapUserSemantics struct {
	Goal              string
	Requirements      []string
	Rules             []string
	NonGoals          []string
	PrivacyBoundaries []string
	AcceptanceMode    string
}

// parseBootstrapUserSemantics keeps user-authored semantic units separate from
// the host-owned path and command contract. It is deliberately conservative:
// only labelled goals, numbered statements, and explicit boundary or
// acceptance statements become frozen semantics.
func parseBootstrapUserSemantics(request string) bootstrapUserSemantics {
	var result bootstrapUserSemantics
	acceptance := make([]string, 0, 2)
	for _, rawLine := range strings.Split(strings.ReplaceAll(request, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(strings.ToLower(line), "aip bootstrap ") {
			continue
		}

		unit, listed := bootstrapSemanticUnit(line)
		if bootstrapHostContractUnit(unit) {
			result.Requirements = append(result.Requirements, unit)
			continue
		}
		if goal, ok := bootstrapGoal(unit); ok {
			if result.Goal == "" {
				result.Goal = goal
			}
			result.Requirements = append(result.Requirements, goal)
			continue
		}

		lower := strings.ToLower(unit)
		explicitBoundary := containsMeaningSignal(lower, []string{
			"read-only", "never inspect", "private", "do not read", "do not modify", "do not delete", "do not write",
			"只在", "严禁", "不访问", "不读取", "不修改", "不删除", "不写入", "保留",
		})
		explicitAcceptance := containsMeaningSignal(lower, []string{
			"actual implementation", "run test", "smoke", "honest", "unverified", "mock", "prefill",
			"真正", "运行测试", "训练", "冒充成功", "预填", "真实",
		})
		explicitDecisionRule := containsMeaningSignal(lower, []string{
			"ask me only", "one question at a time", "explain the choice", "explain the trade-off", "reversible",
			"才问我", "一次只问一个问题", "为什么要选", "各自的好处", "能不能反悔",
		})
		if listed || explicitBoundary || explicitAcceptance {
			result.Requirements = append(result.Requirements, unit)
		}
		if listed || explicitDecisionRule {
			result.Rules = append(result.Rules, unit)
		}
		if containsMeaningSignal(lower, []string{
			"private", "never inspect", "do not read", "external write", "network write",
			"私人", "隐私", "严禁读取", "不访问", "外网写入",
		}) {
			result.PrivacyBoundaries = append(result.PrivacyBoundaries, unit)
		}
		if explicitBoundary {
			result.NonGoals = append(result.NonGoals, unit)
		}
		if explicitAcceptance {
			acceptance = append(acceptance, unit)
		}
	}
	result.Requirements = contract.NormalizeStrings(result.Requirements)
	result.Rules = contract.NormalizeStrings(result.Rules)
	result.NonGoals = contract.NormalizeStrings(result.NonGoals)
	result.PrivacyBoundaries = contract.NormalizeStrings(result.PrivacyBoundaries)
	result.AcceptanceMode = strings.Join(contract.NormalizeStrings(acceptance), "\n")
	return result
}

// bootstrapHostContractUnit identifies explicit runtime facts supplied by the
// AIP Host. These facts are not model suggestions: they describe the approved
// execution environment that downstream roles must use. Keeping them in the
// frozen requirements prevents semantic repair from dropping an endpoint,
// pinned runtime, or dependency boundary while the Host still retains all
// authority over how those values are resolved and enforced.
func bootstrapHostContractUnit(unit string) bool {
	lower := strings.ToLower(strings.TrimSpace(unit))
	return strings.HasPrefix(lower, "aip runtime ") || strings.HasPrefix(lower, "aip dependency boundary:")
}

func bootstrapSemanticUnit(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if len(line) >= 2 && strings.ContainsRune("-*+", rune(line[0])) && (line[1] == ' ' || line[1] == '\t') {
		return strings.TrimSpace(line[2:]), true
	}
	runes := []rune(line)
	index := 0
	for index < len(runes) && runes[index] >= '0' && runes[index] <= '9' {
		index++
	}
	if index == 0 || index >= len(runes) || !strings.ContainsRune(".、)）", runes[index]) {
		return strings.TrimSpace(line), false
	}
	return strings.TrimSpace(string(runes[index+1:])), true
}

func bootstrapGoal(unit string) (string, bool) {
	for _, prefix := range []string{"Goal:", "Goal：", "用户目标:", "用户目标：", "目标:", "目标："} {
		if strings.HasPrefix(unit, prefix) {
			goal := strings.TrimSpace(strings.TrimPrefix(unit, prefix))
			return goal, goal != ""
		}
	}
	return "", false
}

func intentDraftFromBrief(brief contract.IdeaBrief, route scope.RouteDecision, alignmentFailed bool) contract.IntentDraft {
	brief = contract.NormalizeBrief(brief)
	ambiguous := route.Kind == scope.RouteAmbiguousProgramming
	goal := brief.IntentSummary
	requirements := make([]contract.IntentRequirement, 0, len(brief.Requirements))
	var outcomes, nonGoals []string
	if _, bootstrap, err := bootstrapExperimentContractFromRequest(brief.RawRequest); bootstrap && err == nil {
		for index, requirement := range brief.Requirements {
			requirements = append(requirements, contract.IntentRequirement{ID: fmt.Sprintf("req-%03d", index+1), Description: requirement})
		}
		outcomes = append([]string(nil), brief.Requirements...)
		nonGoals = append([]string(nil), brief.NonGoals...)
	} else if !ambiguous {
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
	if bootstrap, enabled, err := bootstrapExperimentContractFromRequest(brief.RawRequest); enabled && err == nil {
		bootstrapSemantics := parseBootstrapUserSemantics(brief.RawRequest)
		requirements := make([]semantic.MeaningRequirement, 0, len(brief.Requirements))
		for index, requirement := range brief.Requirements {
			requirements = append(requirements, semantic.MeaningRequirement{
				ID: fmt.Sprintf("req-%03d", index+1), Description: requirement,
				Semantics: canonicalBehaviorSemantics(requirement), SourceRefs: []string{"source:user-request"},
			})
		}
		frame := semantic.MeaningFrame{
			ID: brief.ID, RawRequest: brief.RawRequest, Goal: brief.IntentSummary,
			ObservableOutcomes: append([]string(nil), brief.Requirements...), NonGoals: append([]string(nil), brief.NonGoals...),
			Rules:             append([]string(nil), bootstrapSemantics.Rules...),
			PrivacyBoundaries: append([]string(nil), bootstrapSemantics.PrivacyBoundaries...),
			AcceptanceMode:    bootstrapSemantics.AcceptanceMode,
			EvidenceRefs:      brief.EvidenceRefs, ExplanationLevel: contract.ExplanationConcise, Requirements: requirements,
		}
		frame.NonGoals = append(frame.NonGoals, bootstrapSemantics.NonGoals...)
		frame = applyBootstrapContractSemantics(frame, bootstrap)
		return semantic.NormalizeMeaningFrame(frame)
	}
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

func applyBootstrapContractSemantics(frame semantic.MeaningFrame, bootstrap bootstrapExperimentContract) semantic.MeaningFrame {
	units := []struct {
		description string
		privacy     bool
		acceptance  bool
	}{
		{description: "Create exactly these approved files: " + strings.Join(bootstrap.CreatePaths, ", ")},
		{description: "Read only these approved project files: " + strings.Join(bootstrap.ReadPaths, ", "), privacy: true},
	}
	commands := make([]string, 0, len(bootstrap.Commands))
	for _, command := range bootstrap.Commands {
		commands = append(commands, strings.TrimSpace(command.Command))
	}
	units = append(units, struct {
		description string
		privacy     bool
		acceptance  bool
	}{description: "Run exactly these acceptance commands: " + strings.Join(commands, " ; "), acceptance: true})

	for _, unit := range units {
		if strings.TrimSpace(unit.description) == "" {
			continue
		}
		if !meaningFrameHasRequirement(frame, unit.description) {
			frame.Requirements = append(frame.Requirements, semantic.MeaningRequirement{
				ID:          fmt.Sprintf("req-%03d", len(frame.Requirements)+1),
				Description: unit.description,
				Semantics:   canonicalBehaviorSemantics(unit.description),
				SourceRefs:  []string{"source:user-request"},
			})
		}
		frame.ObservableOutcomes = append(frame.ObservableOutcomes, unit.description)
		frame.Rules = append(frame.Rules, unit.description)
		if unit.privacy {
			frame.PrivacyBoundaries = append(frame.PrivacyBoundaries, unit.description)
			frame.NonGoals = append(frame.NonGoals, "Do not read project files outside the exact bootstrap read paths.")
		}
		if unit.acceptance {
			if frame.AcceptanceMode != "" {
				frame.AcceptanceMode += "\n"
			}
			frame.AcceptanceMode += unit.description
		}
	}
	return semantic.NormalizeMeaningFrame(frame)
}

func meaningFrameHasRequirement(frame semantic.MeaningFrame, description string) bool {
	want := strings.TrimSpace(description)
	for _, requirement := range frame.Requirements {
		if strings.TrimSpace(requirement.Description) == want {
			return true
		}
	}
	return false
}

func separateVerificationProcessRequirements(frame semantic.MeaningFrame) (semantic.MeaningFrame, []semantic.MeaningRequirement) {
	request := strings.ToLower(strings.TrimSpace(frame.RawRequest))
	verificationSignals := []string{"test", "unittest", "pytest", "coverage", "测试", "测试覆盖", "验收用例"}
	if containsMeaningSignal(request, verificationSignals) {
		return semantic.NormalizeMeaningFrame(frame), nil
	}
	kept := make([]semantic.MeaningRequirement, 0, len(frame.Requirements))
	technical := []semantic.MeaningRequirement{}
	for _, requirement := range frame.Requirements {
		if containsMeaningSignal(strings.ToLower(requirement.Description), verificationSignals) {
			technical = append(technical, requirement)
			continue
		}
		kept = append(kept, requirement)
	}
	frame.Requirements = kept
	return semantic.NormalizeMeaningFrame(frame), technical
}

func canonicalBehaviorSemantics(observableResult string) contract.RequirementSemantics {
	return contract.RequirementSemantics{
		Subject: "intended user", Trigger: "the requested capability is used", ObservableResult: observableResult,
	}
}

func explicitlyConfirmedStatements(rawRequest string, candidates []string) []string {
	normalizedRequest := strings.ToLower(strings.TrimSpace(rawRequest))
	confirmed := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate != "" && strings.Contains(normalizedRequest, strings.ToLower(candidate)) {
			confirmed = append(confirmed, candidate)
		}
	}
	return contract.NormalizeStrings(confirmed)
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
	lower := strings.ToLower(request)
	if containsMeaningSignal(lower, []string{"文件", "消息", "隐私", "数据", "账号", "file", "message", "privacy", "data"}) {
		unknowns = append(unknowns, valueUnknown("unknown-privacy", "它可以读取和保存哪些数据，哪些数据绝对不能碰？", "数据边界会改变权限和隐私风险。"))
	}
	if containsMeaningSignal(lower, []string{"删除", "移动", "写入", "清理", "delete", "move", "write", "clean"}) {
		unknowns = append(unknowns, valueUnknown("unknown-reversibility", "哪些动作必须只给建议，哪些动作可以执行并且如何撤销？", "可逆性会改变执行权限和恢复策略。"))
	}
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

func containsMeaningSignal(value string, signals []string) bool {
	for _, signal := range signals {
		if strings.Contains(value, signal) {
			return true
		}
	}
	return false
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
	if err := verificationPreflight(commands, false); err != nil {
		return contract.AcceptanceBundle{}, err
	}
	criteria := make([]contract.AcceptanceCriterion, 0, len(draft.Requirements)*len(commands))
	for i, requirement := range draft.Requirements {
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
