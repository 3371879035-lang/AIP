package native

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/reflection"
	"reasonix/internal/event"
)

func formatReflectionNotice(report reflection.Report) (string, string) {
	var lines []string
	switch report.Phase {
	case reflection.PhasePre:
		for _, part := range report.Feasibility {
			lines = append(lines, fmt.Sprintf("可行性[%s]：%s；依据：%s", part.Category, part.Claim, part.Basis))
		}
		for _, decision := range report.Decisions {
			lines = append(lines,
				"选择："+decision.Choice,
				"理由："+decision.Why,
				"好处："+joinNoticeItems(decision.Benefits),
				"缺点："+joinNoticeItems(decision.Drawbacks),
				"风险："+joinNoticeItems(decision.Risks),
				"应对："+joinNoticeItems(decision.Mitigations),
				"可逆性："+decision.Reversibility,
				"能做到："+joinNoticeItems(decision.CanDo),
				"不能做到："+joinNoticeItems(decision.CannotDo),
				"尚不确定："+joinNoticeItems(decision.Unknowns),
			)
		}
		if len(report.Research) == 0 {
			lines = append(lines, "联网调研：已跳过；理由："+report.ResearchSkipReason)
		} else {
			for _, record := range report.Research {
				lines = append(lines, "联网调研："+record.Query+"；结论："+joinNoticeItems(record.Findings))
				for _, source := range record.Sources {
					lines = append(lines, "来源："+source.Title+" "+source.URL)
				}
			}
		}
		lines = append(lines, fmt.Sprintf("模型预测区间：%.0f%%-%.0f%%（仅为执行前预测，不是经验成功率，不参与 ready 判定）", report.Forecast.Low*100, report.Forecast.High*100))
		return "AIP 工作前反思完成", strings.Join(lines, "\n")
	case reflection.PhasePost:
		appendNoticeList := func(label string, values []string) {
			if len(values) > 0 {
				lines = append(lines, label+"："+joinNoticeItems(values))
			}
		}
		appendNoticeList("已实现", report.Implemented)
		appendNoticeList("未实现", report.NotImplemented)
		appendNoticeList("剩余风险", report.ResidualRisks)
		appendNoticeList("建议人工检查", report.ManualChecks)
		appendNoticeList("证据", report.EvidenceRefs)
		return "AIP 工作后反思完成", strings.Join(lines, "\n")
	default:
		return "AIP 反思报告", "未知反思阶段"
	}
}

func joinNoticeItems(values []string) string {
	if len(values) == 0 {
		return "无"
	}
	return strings.Join(values, "；")
}

func (c *Coordinator) emitReflectionNotice(report reflection.Report) {
	if c.Sink == nil {
		return
	}
	text, detail := formatReflectionNotice(report)
	level := event.LevelInfo
	if report.Phase == reflection.PhasePost && (len(report.NotImplemented) > 0 || len(report.ResidualRisks) > 0) {
		level = event.LevelWarn
	}
	c.Sink.Emit(event.Event{Kind: event.Notice, Level: level, Text: text, Detail: detail, Source: string(controlRoleReflector)})
}

const controlRoleReflector = "reflector"
