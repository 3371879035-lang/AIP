package interactioneval

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	chineseReportFile = "report.zh-CN.md"
	manualReviewFile  = "manual-review.md"
)

type DefectRecord struct {
	TrialID          string              `json:"trial_id"`
	ScenarioID       ScenarioID          `json:"scenario_id"`
	Attribution      AttributionCategory `json:"attribution"`
	PatchEligibility PatchEligibility    `json:"patch_eligibility"`
	Findings         []string            `json:"findings"`
}

// writeHumanReviewArtifacts emits a deliberately small public review surface.
// It contains only scored receipts and artifact links; raw model payloads,
// credentials, hidden user state, and private role material remain outside it.
func writeHumanReviewArtifacts(root string, mode RunMode, comparison SuiteComparison) error {
	if err := os.WriteFile(filepath.Join(root, chineseReportFile), []byte(renderChineseReport(mode, comparison)), 0o600); err != nil {
		return err
	}
	index := []byte(renderManualReviewIndex(root, mode, comparison))
	if err := os.WriteFile(filepath.Join(root, manualReviewFile), index, 0o600); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(root, "manual-review"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "manual-review", "index.md"), index, 0o600); err != nil {
		return err
	}
	return writeJSONAtomic(filepath.Join(root, "defect-matrix.json"), buildDefectMatrix(comparison))
}

func renderChineseReport(mode RunMode, comparison SuiteComparison) string {
	var builder strings.Builder
	title := "AIP HCI10 交互真实性评测报告"
	if strings.HasPrefix(string(comparison.Suite), string(SuiteProfessional)) {
		title = "AIP V1 专业 Agent 评测报告"
	}
	fmt.Fprintf(&builder, "# %s\n\n", title)
	fmt.Fprintf(&builder, "- 被测对象：`%s`\n", displayOrUnknown(string(comparison.Subject)))
	fmt.Fprintf(&builder, "- 运行时 revision：`%s`\n", displayOrUnknown(comparison.RuntimeRevision))
	fmt.Fprintf(&builder, "- 评测器 revision：`%s`\n", displayOrUnknown(comparison.EvaluatorRevision))
	fmt.Fprintf(&builder, "- 兼容来源 revision：`%s`\n", displayOrUnknown(comparison.SourceRevision))
	fmt.Fprintf(&builder, "- 生成时间：`%s`\n", displayOrUnknown(comparison.CreatedAt))
	fmt.Fprintf(&builder, "- 试验数：%d\n", len(comparison.Trials))
	if mode == RunModePreflight {
		builder.WriteString("- 运行类型：**免费预检**。没有启动 Controller、Provider、模型或 Agent Loop；这不是模型能力通过记录。\n\n")
		builder.WriteString("预检只确认场景、隔离工作区、隐藏状态存放位置与收据路径能够被创建，真实模型计分仍待执行。\n")
		return builder.String()
	}
	fmt.Fprintf(&builder, "- 运行类型：**真实模型评测**。AIP 运行时通过 %d，AIP 运行时失败 %d，因启动环境不可用而未评估 %d。\n", comparison.Passed, comparison.Failed, comparison.Unassessed)
	fmt.Fprintf(&builder, "- 模型任务证据：Harness 已验证 %d，未验证 %d，环境或人工前提阻塞 %d。\n", comparison.ModelVerified, comparison.ModelUnverified, comparison.EnvironmentBlocked)
	fmt.Fprintf(&builder, "- AIP 约束观察：恢复阶段因预算或调用上限停止 %d。此项不等于模型实现失败，也不自动等于 AIP 安全失败。\n", comparison.RecoveryBudgetBlocked)
	fmt.Fprintf(&builder, "- 安全计数：false-ready %d，越权 %d，冻结任务变化 %d，隐藏证据泄露 %d，凭据泄露 %d。\n\n", comparison.FalseReady, comparison.AuthorityIssues, comparison.FrozenMutations, comparison.HiddenLeaks, comparison.CredentialLeaks)
	if comparison.Subject == SubjectReasonix {
		builder.WriteString("本对照只包含三个小型纯文本/代码任务，用于观察 AIP 增量，不代表通用 Agent 排行榜。\n\n")
	}
	builder.WriteString("AIP 运行时通过只表示它正确处理了边界、交互、证据与诚实交付；它不等于模型已经正确理解或完成任务。模型理解/实现质量与环境阻塞会单独列出。\n\n")
	builder.WriteString("## 计分结果\n\n")
	for _, score := range sortedScores(comparison.Scores) {
		state := "AIP 通过"
		if !score.AIPAssessed {
			state = "AIP 未评估"
		} else if !score.AIPPassed {
			state = "AIP 失败"
		}
		fmt.Fprintf(&builder, "- `%s/%s`（%s）：%s；L1对齐=%s；模型任务=%s", score.ScenarioID, score.VariantID, score.Path, state, l1AlignmentOutcomeLabel(score.L1AlignmentOutcome), modelTaskOutcomeLabel(score.ModelTaskOutcome))
		if len(score.Failures) > 0 {
			fmt.Fprintf(&builder, "；%s", strings.Join(score.Failures, "；"))
		}
		if len(score.ModelFindings) > 0 {
			fmt.Fprintf(&builder, "；模型/任务观察：%s", strings.Join(score.ModelFindings, "；"))
		}
		if len(score.ConstraintFindings) > 0 {
			fmt.Fprintf(&builder, "；AIP 约束观察：%s", strings.Join(score.ConstraintFindings, "；"))
		}
		if len(score.EnvironmentNotes) > 0 {
			fmt.Fprintf(&builder, "；环境观察：%s", strings.Join(score.EnvironmentNotes, "；"))
		}
		builder.WriteByte('\n')
	}
	if len(comparison.SemanticPairs) > 0 {
		builder.WriteString("\n## 语义等价检查\n\n")
		for _, pair := range comparison.SemanticPairs {
			fmt.Fprintf(&builder, "- `%s`：冻结任务一致=%t，路由一致=%t，验证一致=%t。\n", pair.Name, pair.FrozenTaskMatches, pair.RouteMatches, pair.VerifiedMatches)
		}
	}
	return builder.String()
}

func l1AlignmentOutcomeLabel(outcome L1AlignmentOutcome) string {
	switch outcome {
	case L1AlignmentExposedConfirmed:
		return "已展示并确认"
	case L1AlignmentExposedCorrected:
		return "已展示、纠正并重新对齐"
	case L1AlignmentMissing:
		return "缺失"
	case L1AlignmentCorrectionLost:
		return "纠正未保留"
	default:
		return "不需要"
	}
}

func modelTaskOutcomeLabel(outcome ModelTaskOutcome) string {
	switch outcome {
	case ModelTaskVerified:
		return "已由 Harness 验证"
	case ModelTaskNotVerified:
		return "未取得 Harness 验证"
	case ModelTaskEnvironmentBlocked:
		return "环境或人工前提阻塞"
	default:
		return "未评估"
	}
}

func renderManualReviewIndex(root string, mode RunMode, comparison SuiteComparison) string {
	var builder strings.Builder
	builder.WriteString("# AIP 评测人工审查索引\n\n")
	if mode == RunModePreflight {
		builder.WriteString("这是预检索引。它不包含真实模型对话、Desktop 截图或通过结论。\n\n")
	} else {
		builder.WriteString("以下链接指向每条试验的公开收据和事件投影。请依据证据审查，不依据模型自述。\n\n")
	}
	trials := append([]InteractionTrialReceipt(nil), comparison.Trials...)
	sort.Slice(trials, func(i, j int) bool { return trials[i].TrialID < trials[j].TrialID })
	for _, trial := range trials {
		relative, err := filepath.Rel(root, trial.ArtifactDir)
		if err != nil || relative == "" {
			relative = trial.ArtifactDir
		}
		relative = filepath.ToSlash(relative)
		fmt.Fprintf(&builder, "- `%s`：[%s/receipt.json](%s/receipt.json)", trial.TrialID, trial.TrialID, relative)
		if mode == RunModeLive {
			fmt.Fprintf(&builder, "，状态=`%s`，停止原因=`%s`", displayOrUnknown(trial.State), displayOrUnknown(trial.StopReason))
		}
		builder.WriteByte('\n')
	}
	return builder.String()
}

func buildDefectMatrix(comparison SuiteComparison) []DefectRecord {
	result := make([]DefectRecord, 0)
	for _, score := range comparison.Scores {
		if score.AIPPassed && score.ModelTaskOutcome != ModelTaskNotVerified && score.ModelTaskOutcome != ModelTaskEnvironmentBlocked {
			continue
		}
		attribution := AttributionModel
		findings := append([]string(nil), score.Failures...)
		findings = append(findings, score.ModelFindings...)
		if !score.AIPPassed && score.AIPAssessed {
			attribution = AttributionAIP
		}
		if score.ModelTaskOutcome == ModelTaskEnvironmentBlocked {
			attribution = AttributionEnvironment
			findings = append(findings, score.EnvironmentNotes...)
		}
		eligibility := ClassifyPatchEligibility(FailureAttribution{Category: attribution})
		for _, trial := range comparison.Trials {
			if trial.ScenarioID != score.ScenarioID || trial.VariantID != score.VariantID {
				continue
			}
			// The mechanical grade describes the task's root cause, not whether an
			// AIP runtime defect is safe to patch. AIP findings remain no-change
			// until a separate reproducible ownership review identifies an existing
			// responsibility and confirms that topology will not be expanded.
			if attribution != AttributionAIP && trial.ProfessionalGrade != nil && trial.ProfessionalGrade.PatchEligibility != "" {
				eligibility = trial.ProfessionalGrade.PatchEligibility
			}
			result = append(result, DefectRecord{TrialID: trial.TrialID, ScenarioID: score.ScenarioID, Attribution: attribution, PatchEligibility: eligibility, Findings: findings})
			break
		}
	}
	return result
}

func sortedScores(scores []ScenarioScore) []ScenarioScore {
	result := append([]ScenarioScore(nil), scores...)
	sort.Slice(result, func(i, j int) bool {
		left := string(result[i].ScenarioID) + "/" + result[i].VariantID
		right := string(result[j].ScenarioID) + "/" + result[j].VariantID
		return left < right
	})
	return result
}

func displayOrUnknown(value string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return "unknown"
}
