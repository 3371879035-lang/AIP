package native

import (
	"context"
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/reflection"
	"reasonix/internal/event"
)

func buildL1DeliveryContext(task graph.FrozenTask, scope contract.ScopeProposal, forecast *reflection.ModelForecast, policies ...InteractionPolicy) graph.L1DeliveryContext {
	policy := InteractionPolicy{Explanation: ExplanationStandard, Delivery: DeliveryNormal}
	if len(policies) > 0 {
		policy = policies[0]
	}
	context := graph.L1DeliveryContext{
		WorkKind:         classifyDeliveryWork(scope),
		Goal:             task.Goal,
		Requirements:     append([]string(nil), task.Requirements...),
		NonGoals:         append([]string(nil), task.NonGoals...),
		WritePaths:       append([]string(nil), scope.WritePaths...),
		CreatePaths:      append([]string(nil), scope.CreatePaths...),
		ExplanationStyle: string(policy.Explanation),
		DeliveryStyle:    string(policy.Delivery),
	}
	if forecast != nil {
		context.Forecast = graph.DeliveryForecast{
			CapabilityKey:     forecast.CapabilityKey,
			Model:             forecast.Model,
			Low:               forecast.Low,
			High:              forecast.High,
			Basis:             append([]string(nil), forecast.Basis...),
			Assumptions:       append([]string(nil), forecast.Assumptions...),
			FailureFactors:    append([]string(nil), forecast.FailureFactors...),
			RecordedBeforeRun: forecast.RecordedBeforeRun,
		}
	}
	return context
}

// deliveryPolicyForTask keeps a clear, single-file mechanical correction from
// turning into a full audit narrative. The complete evidence-bound report is
// still persisted; this only selects its user-facing presentation. Explicit
// compact or detailed requests always take precedence.
func deliveryPolicyForTask(policy InteractionPolicy, assurance graph.AssuranceLevel, mechanicalAcceptance bool, scope contract.ScopeProposal) InteractionPolicy {
	if policy.Delivery != DeliveryNormal {
		return policy
	}
	if graph.AtLeast(assurance, graph.AssuranceA2) || !mechanicalAcceptance {
		return policy
	}
	if len(scope.CreatePaths) != 0 || len(scope.WritePaths) != 1 {
		return policy
	}
	policy.Delivery = DeliveryCompact
	policy.Source = "host-clear-mechanical-delivery"
	return policy
}

func classifyDeliveryWork(scope contract.ScopeProposal) graph.DeliveryWorkKind {
	hasWrites := len(scope.WritePaths) > 0
	hasCreates := len(scope.CreatePaths) > 0
	switch {
	case hasWrites && hasCreates:
		return graph.DeliveryMixed
	case hasCreates:
		return graph.DeliveryGreenfield
	case hasWrites:
		return graph.DeliveryModification
	default:
		return ""
	}
}

func formatL1DeliveryReport(report graph.L1DeliveryReport, deliveryStyles ...string) string {
	return formatL1DeliveryReportForStatus(inferPresentationStatus(report), report, deliveryStyles...)
}

func formatL1DeliveryReportForStatus(status contract.AIPRunStatus, report graph.L1DeliveryReport, deliveryStyles ...string) string {
	deliveryStyle := DeliveryNormal
	if len(deliveryStyles) > 0 {
		switch DeliveryStyle(strings.TrimSpace(deliveryStyles[0])) {
		case DeliveryCompact, DeliveryDetailed:
			deliveryStyle = DeliveryStyle(strings.TrimSpace(deliveryStyles[0]))
		}
	}
	if deliveryStyle != DeliveryDetailed {
		return formatDefaultAIPPresentation(status, report, deliveryStyle == DeliveryCompact)
	}

	var lines []string
	if strings.TrimSpace(report.Summary) != "" {
		lines = append(lines, report.Summary)
	}
	for _, module := range report.Modules {
		lines = append(lines,
			"模块："+module.Name,
			"职责："+module.Purpose,
			"文件："+strings.Join(module.Files, "、"),
			"功能："+strings.Join(module.Functions, "；"),
		)
	}
	for _, change := range report.FileChanges {
		line := fmt.Sprintf("文件 %s（%s）：%s", change.Path, change.ChangeKind, change.Purpose)
		if deliveryStyle == DeliveryDetailed && len(change.Locations) > 0 {
			line += "\n位置：" + strings.Join(change.Locations, "、")
		}
		if deliveryStyle == DeliveryDetailed && len(change.Details) > 0 {
			line += "\n代码细节：" + strings.Join(change.Details, "；")
		}
		if len(change.UserImpact) > 0 {
			line += "\n用户可见影响：" + strings.Join(change.UserImpact, "；")
		}
		lines = append(lines, line)
	}
	for _, asset := range report.VerificationAssets {
		line := fmt.Sprintf("验收资产 %s（%s）：%s", asset.Path, asset.ChangeKind, asset.Purpose)
		if deliveryStyle == DeliveryDetailed && len(asset.Locations) > 0 {
			line += "\n位置：" + strings.Join(asset.Locations, "、")
		}
		if deliveryStyle == DeliveryDetailed && len(asset.Details) > 0 {
			line += "\n验证细节：" + strings.Join(asset.Details, "；")
		}
		if len(asset.UserImpact) > 0 {
			line += "\n验收含义：" + strings.Join(asset.UserImpact, "；")
		}
		lines = append(lines, line)
	}
	for _, decision := range report.Decisions {
		decisionLines := []string{
			"方案选择：" + decision.Choice,
			"为什么这样做：" + decision.Why,
		}
		if deliveryStyle != DeliveryCompact {
			decisionLines = append(decisionLines,
				"好处："+strings.Join(decision.Benefits, "；"),
				"缺点："+strings.Join(decision.Drawbacks, "；"),
				"替代方案："+noticeList(decision.Alternatives),
				"风险："+strings.Join(decision.Risks, "；"),
				"风险应对："+strings.Join(decision.Mitigations, "；"),
				"可逆性："+decision.Reversibility,
			)
		}
		if deliveryStyle == DeliveryDetailed {
			decisionLines = append(decisionLines, "依据："+strings.Join(decision.Basis, "；"))
		}
		lines = append(lines, decisionLines...)
	}
	if report.Forecast.RecordedBeforeRun {
		forecastLines := []string{
			"预测依据：" + noticeList(report.Forecast.Basis),
			"成立假设：" + noticeList(report.Forecast.Assumptions),
			"主要失败因素：" + noticeList(report.Forecast.FailureFactors),
		}
		if report.Forecast.HistoricalSamples > 0 {
			forecastLines = append([]string{
				fmt.Sprintf("执行前成功预测：%.0f%%-%.0f%%", report.Forecast.Low*100, report.Forecast.High*100),
			}, forecastLines...)
			forecastLines = append(forecastLines,
				fmt.Sprintf("历史样本量：%d。该区间是执行前模型判断，不是 Harness 结果，也不改变成功状态。", report.Forecast.HistoricalSamples),
			)
		} else {
			forecastLines = append([]string{
				"执行前成功预测：暂无可靠区间。",
			}, forecastLines...)
			forecastLines = append(forecastLines,
				"历史样本量：0。当前只有本次任务的定性判断，不是 Harness 结果，也不改变成功状态。",
			)
		}
		lines = append(lines, forecastLines...)
	}
	for _, claim := range report.Claims {
		lines = append(lines, fmt.Sprintf("结果声明 [%s]：%s（证据：%s）", claim.Status, claim.Statement, noticeList(claim.EvidenceIDs)))
	}
	if len(report.Risks) > 0 {
		lines = append(lines, "剩余风险："+strings.Join(report.Risks, "；"))
	}
	if strings.TrimSpace(report.Rollback) != "" {
		lines = append(lines, "回滚方式："+report.Rollback)
	}
	return strings.Join(lines, "\n")
}

func formatCompactL1DeliveryReport(report graph.L1DeliveryReport) string {
	return formatDefaultAIPPresentation(inferPresentationStatus(report), report, true)
}

func inferPresentationStatus(report graph.L1DeliveryReport) contract.AIPRunStatus {
	status := contract.AIPRunStatus{
		RunState: contract.RunStateCompleted, DeliveryState: contract.DeliveryStateNone,
		VerificationState: contract.VerificationStateUnverified,
	}
	verified, partial, failed := deliveryClaimCounts(report)
	if len(report.FileChanges)+len(report.Modules) > 0 {
		status.DeliveryState = contract.DeliveryStateCandidate
	}
	switch {
	case failed > 0:
		status.RunState = contract.RunStateBlocked
		if verified+partial > 0 {
			status.VerificationState = contract.VerificationStatePartiallyVerified
		}
	case verified > 0 && partial == 0:
		status.VerificationState = contract.VerificationStateVerified
	case verified+partial > 0:
		status.VerificationState = contract.VerificationStatePartiallyVerified
	}
	return status
}

func formatDefaultAIPPresentation(status contract.AIPRunStatus, report graph.L1DeliveryReport, compact bool) string {
	status = mergePresentationEvidence(status, report)
	lines := []string{presentationHeadline(status)}
	if status.Stage == "explore" {
		lines = append(lines, "已整理当前目标和边界；本轮没有修改项目。", "下一步：可以继续讨论，或明确要求开始执行。")
		return strings.Join(lines, "\n")
	}

	if changes := presentationChanges(report, compact); len(changes) > 0 {
		lines = append(lines, "已处理："+strings.Join(changes, "；"))
	}
	if impacts := presentationImpacts(report, compact); len(impacts) > 0 {
		lines = append(lines, "你能看到："+strings.Join(impacts, "；"))
	}
	lines = append(lines, presentationVerification(status.VerificationState))
	if next := presentationNextStep(status); next != "" {
		lines = append(lines, next)
	}
	return strings.Join(presentationUniqueStrings(lines), "\n")
}

func mergePresentationEvidence(status contract.AIPRunStatus, report graph.L1DeliveryReport) contract.AIPRunStatus {
	verified, partial, failed := deliveryClaimCounts(report)
	if status.RunState == "" {
		status.RunState = contract.RunStateCompleted
	}
	if status.DeliveryState == "" {
		status.DeliveryState = contract.DeliveryStateNone
	}
	if status.VerificationState == "" {
		status.VerificationState = contract.VerificationStateUnverified
	}
	if status.DeliveryState == contract.DeliveryStateNone && len(report.FileChanges)+len(report.Modules) > 0 {
		status.DeliveryState = contract.DeliveryStateCandidate
	}
	if failed > 0 && status.RunState == contract.RunStateRunning {
		status.RunState = contract.RunStateBlocked
	}
	if status.VerificationState == contract.VerificationStateUnverified {
		switch {
		case failed > 0 && verified+partial > 0:
			status.VerificationState = contract.VerificationStatePartiallyVerified
		case failed == 0 && verified > 0 && partial == 0:
			status.VerificationState = contract.VerificationStateVerified
		case verified+partial > 0:
			status.VerificationState = contract.VerificationStatePartiallyVerified
		}
	}
	return status
}

func deliveryClaimCounts(report graph.L1DeliveryReport) (verified, partial, failed int) {
	for _, claim := range report.Claims {
		switch claim.Status {
		case graph.ClaimVerified:
			verified++
		case graph.ClaimPartial:
			partial++
		case graph.ClaimFailed:
			failed++
		}
	}
	return verified, partial, failed
}

func presentationHeadline(status contract.AIPRunStatus) string {
	if status.Stage == "explore" {
		return "只读探索已完成。"
	}
	switch status.RunState {
	case contract.RunStateBlocked:
		if status.VerificationState == contract.VerificationStateVerified {
			return "任务已暂停，已有通过验证的候选结果。"
		}
		if status.DeliveryState == contract.DeliveryStateCandidate {
			return "任务尚未完成，候选结果和当前进度已保留。"
		}
		return "任务尚未完成，当前进度已保留。"
	case contract.RunStateFailed:
		return "任务未完成，当前进度和证据已保留。"
	case contract.RunStateCancelled:
		return "任务已取消。"
	case contract.RunStateRunning:
		return "任务仍在进行。"
	case contract.RunStateCompleted:
		if status.DeliveryState == contract.DeliveryStateDelivered {
			return "任务已完成并交付。"
		}
		if status.DeliveryState == contract.DeliveryStateCandidate {
			return "任务已完成，候选结果已保留。"
		}
		return "任务已完成。"
	default:
		return "本轮工作已有结果。"
	}
}

func presentationChanges(report graph.L1DeliveryReport, compact bool) []string {
	limit := 5
	if compact {
		limit = 3
	}
	changes := make([]string, 0, limit)
	for _, change := range report.FileChanges {
		path := strings.TrimSpace(change.Path)
		purpose := compactDeliveryText(change.Purpose, 100)
		if path == "" {
			continue
		}
		item := path
		if purpose != "" {
			item += "：" + purpose
		}
		changes = append(changes, item)
		if len(changes) == limit {
			break
		}
	}
	return changes
}

func presentationImpacts(report graph.L1DeliveryReport, compact bool) []string {
	limit := 4
	if compact {
		limit = 2
	}
	var impacts []string
	for _, change := range report.FileChanges {
		for _, impact := range change.UserImpact {
			if impact = compactDeliveryText(impact, 120); impact != "" {
				impacts = append(impacts, impact)
			}
			if len(impacts) == limit {
				return presentationUniqueStrings(impacts)
			}
		}
	}
	return presentationUniqueStrings(impacts)
}

func presentationUniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func presentationVerification(state contract.VerificationState) string {
	switch state {
	case contract.VerificationStateVerified:
		return "验证：当前交付声明已有完整证据支持。"
	case contract.VerificationStatePartiallyVerified:
		return "验证：部分结果已有证据支持，仍有内容未完成或无法在当前环境确认。"
	default:
		return "验证：当前还没有足够证据确认结果可用。"
	}
}

func presentationNextStep(status contract.AIPRunStatus) string {
	if status.RunState == contract.RunStateBlocked {
		if status.NeedsInput {
			return "需要你决定或补充必要信息后，AIP 才会继续同一个任务。"
		}
		return "下一步：继续同一个任务，先补齐失败诊断或验证，再决定是否修改。"
	}
	if status.RunState == contract.RunStateCompleted && status.DeliveryState == contract.DeliveryStateCandidate {
		return "候选结果仍在隔离工作区，源项目尚未写回。"
	}
	return ""
}

func compactDeliveryText(value string, limit int) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	if limit <= 0 || len([]rune(value)) <= limit {
		return value
	}
	runes := []rune(value)
	return strings.TrimSpace(string(runes[:limit])) + "..."
}

func noticeList(values []string) string {
	if len(values) == 0 {
		return "无"
	}
	return strings.Join(values, "；")
}

func (c *Coordinator) emitL1DeliveryReport(report graph.L1DeliveryReport, deliveryStyles ...string) {
	c.emitL1DeliveryReportWithNotice(report, "", deliveryStyles...)
}

func (c *Coordinator) emitL1DeliveryReportWithNotice(report graph.L1DeliveryReport, notice string, deliveryStyles ...string) {
	if strings.TrimSpace(report.Summary) == "" {
		return
	}
	formatted := formatL1DeliveryReportWithStatusAndNotice(c.Status(), report, notice, deliveryStyles...)
	c.mu.RLock()
	publish := c.publishL1Message
	c.mu.RUnlock()
	if publish != nil {
		publish(context.Background(), formatted)
	}
	if c.Sink != nil {
		c.Sink.Emit(event.Event{
			Kind: event.Notice, Level: event.LevelInfo, Text: "AIP L1 工程交付说明",
			Detail: formatted, Source: "aip-l1",
		})
	}
}

func formatL1DeliveryReportWithNotice(report graph.L1DeliveryReport, notice string, deliveryStyles ...string) string {
	return formatL1DeliveryReportWithStatusAndNotice(inferPresentationStatus(report), report, notice, deliveryStyles...)
}

func formatL1DeliveryReportWithStatusAndNotice(status contract.AIPRunStatus, report graph.L1DeliveryReport, notice string, deliveryStyles ...string) string {
	formatted := formatL1DeliveryReportForStatus(status, report, deliveryStyles...)
	if notice = strings.TrimSpace(notice); notice != "" {
		formatted += "\n" + notice
	}
	return formatted
}
