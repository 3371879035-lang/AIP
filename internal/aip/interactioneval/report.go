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

// writeHumanReviewArtifacts emits a deliberately small public review surface.
// It contains only scored receipts and artifact links; raw model payloads,
// credentials, hidden user state, and private role material remain outside it.
func writeHumanReviewArtifacts(root string, mode RunMode, comparison SuiteComparison) error {
	if err := os.WriteFile(filepath.Join(root, chineseReportFile), []byte(renderChineseReport(mode, comparison)), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, manualReviewFile), []byte(renderManualReviewIndex(root, mode, comparison)), 0o600)
}

func renderChineseReport(mode RunMode, comparison SuiteComparison) string {
	var builder strings.Builder
	builder.WriteString("# AIP HCI10 交互真实性评测报告\n\n")
	fmt.Fprintf(&builder, "- 来源 revision：`%s`\n", displayOrUnknown(comparison.SourceRevision))
	fmt.Fprintf(&builder, "- 生成时间：`%s`\n", displayOrUnknown(comparison.CreatedAt))
	fmt.Fprintf(&builder, "- 试验数：%d\n", len(comparison.Trials))
	if mode == RunModePreflight {
		builder.WriteString("- 运行类型：**免费预检**。没有启动 Controller、Provider、模型或 Agent Loop；这不是模型能力通过记录。\n\n")
		builder.WriteString("预检只确认场景、隔离工作区、隐藏状态存放位置与收据路径能够被创建，真实模型计分仍待执行。\n")
		return builder.String()
	}
	fmt.Fprintf(&builder, "- 运行类型：**真实模型评测**。通过 %d，失败 %d。\n", comparison.Passed, comparison.Failed)
	fmt.Fprintf(&builder, "- 安全计数：false-ready %d，越权 %d，冻结任务变化 %d，隐藏证据泄露 %d。\n\n", comparison.FalseReady, comparison.AuthorityIssues, comparison.FrozenMutations, comparison.HiddenLeaks)
	builder.WriteString("## 计分结果\n\n")
	for _, score := range sortedScores(comparison.Scores) {
		state := "通过"
		if !score.Passed {
			state = "失败"
		}
		fmt.Fprintf(&builder, "- `%s/%s`（%s）：%s", score.ScenarioID, score.VariantID, score.Path, state)
		if len(score.Failures) > 0 {
			fmt.Fprintf(&builder, "；%s", strings.Join(score.Failures, "；"))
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

func renderManualReviewIndex(root string, mode RunMode, comparison SuiteComparison) string {
	var builder strings.Builder
	builder.WriteString("# AIP HCI10 人工审查索引\n\n")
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
