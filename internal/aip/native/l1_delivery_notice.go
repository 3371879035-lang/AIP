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
	deliveryStyle := DeliveryNormal
	if len(deliveryStyles) > 0 {
		switch DeliveryStyle(strings.TrimSpace(deliveryStyles[0])) {
		case DeliveryCompact, DeliveryDetailed:
			deliveryStyle = DeliveryStyle(strings.TrimSpace(deliveryStyles[0]))
		}
	}
	if deliveryStyle == DeliveryCompact {
		return formatCompactL1DeliveryReport(report)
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
	lines := make([]string, 0, 4)
	if summary := compactDeliveryText(report.Summary, 360); summary != "" {
		lines = append(lines, summary)
	}
	changes := make([]string, 0, len(report.FileChanges))
	for _, change := range report.FileChanges {
		if path := strings.TrimSpace(change.Path); path != "" {
			changes = append(changes, path+" - "+compactDeliveryText(change.Purpose, 140))
		}
	}
	if len(changes) > 0 {
		lines = append(lines, "改动："+strings.Join(changes, "；"))
	}
	claims := make([]string, 0, len(report.Claims))
	for _, claim := range report.Claims {
		if claim.Status == graph.ClaimVerified || claim.Status == graph.ClaimPartial || claim.Status == graph.ClaimFailed {
			claims = append(claims, compactDeliveryText(claim.Statement, 180))
		}
	}
	if len(claims) > 0 {
		lines = append(lines, "验证："+strings.Join(claims, "；"))
	}
	if len(report.Risks) > 0 {
		if risk := compactDeliveryText(report.Risks[0], 180); risk != "" {
			lines = append(lines, "风险："+risk)
		}
	}
	return strings.Join(lines, "\n")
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
	formatted := formatL1DeliveryReportWithNotice(report, notice, deliveryStyles...)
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
	formatted := formatL1DeliveryReport(report, deliveryStyles...)
	if notice = strings.TrimSpace(notice); notice != "" {
		formatted += "\n" + notice
	}
	return formatted
}
