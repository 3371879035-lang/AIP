package native

import (
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/reflection"
)

func TestBuildL1DeliveryContextClassifiesWorkAndPreservesPreRunForecast(t *testing.T) {
	task := graph.FrozenTask{Goal: "create experiment", Requirements: []string{"run on platform"}, NonGoals: []string{"do not modify platform"}}
	forecast := reflection.ModelForecast{CapabilityKey: "greenfield-python", Model: "same-model", Low: 0.4, High: 0.7, Basis: []string{"new task"}, Assumptions: []string{"platform works"}, FailureFactors: []string{"API mismatch"}, RecordedBeforeRun: true}
	context := buildL1DeliveryContext(task, contract.ScopeProposal{CreatePaths: []string{"experiment.py"}}, &forecast)
	if context.WorkKind != graph.DeliveryGreenfield || context.Forecast.Low != 0.4 || context.Forecast.HistoricalSamples != 0 {
		t.Fatalf("unexpected delivery context: %#v", context)
	}
	if context.Goal != task.Goal || len(context.CreatePaths) != 1 || context.Forecast.FailureFactors[0] != "API mismatch" {
		t.Fatalf("delivery context lost frozen inputs: %#v", context)
	}
	if got := classifyDeliveryWork(contract.ScopeProposal{WritePaths: []string{"a.go"}, CreatePaths: []string{"b.go"}}); got != graph.DeliveryMixed {
		t.Fatalf("mixed scope classified as %q", got)
	}
}

func TestBuildL1DeliveryContextUsesInteractionOnlyForL1Presentation(t *testing.T) {
	context := buildL1DeliveryContext(
		graph.FrozenTask{Goal: "create helper"},
		contract.ScopeProposal{CreatePaths: []string{"helper.go"}},
		nil,
		InteractionPolicy{Explanation: ExplanationFoundational, Delivery: DeliveryDetailed},
	)
	if context.ExplanationStyle != string(ExplanationFoundational) || context.DeliveryStyle != string(DeliveryDetailed) {
		t.Fatalf("delivery context did not preserve L1-only interaction policy: %#v", context)
	}
}

func TestFormatL1DeliveryReportWithNoticeMakesIsolatedStateVisible(t *testing.T) {
	report := graph.L1DeliveryReport{Summary: "README 拼写已在候选工作区修正。"}
	got := formatL1DeliveryReportWithNotice(report, isolatedDeliveryNotice, string(DeliveryCompact))
	if !strings.Contains(got, "任务已完成") || !strings.Contains(got, isolatedDeliveryNotice) {
		t.Fatalf("host delivery notice was not visible: %q", got)
	}
	if strings.Contains(got, report.Summary) {
		t.Fatalf("default presentation must not serialize the worker summary: %q", got)
	}
}

func TestDeliveryPolicyForTaskCompactsClearMechanicalSingleFileModification(t *testing.T) {
	base := InteractionPolicy{Explanation: ExplanationStandard, Delivery: DeliveryNormal, Source: "task-default"}
	got := deliveryPolicyForTask(base, graph.AssuranceA1, true, contract.ScopeProposal{WritePaths: []string{"README.md"}})
	if got.Delivery != DeliveryCompact || got.Source != "host-clear-mechanical-delivery" {
		t.Fatalf("clear mechanical delivery policy = %#v", got)
	}
	if got := deliveryPolicyForTask(base, graph.AssuranceA1, true, contract.ScopeProposal{CreatePaths: []string{"tool.py"}}); got.Delivery != DeliveryNormal {
		t.Fatalf("greenfield task delivery policy = %#v, want normal", got)
	}
	if got := deliveryPolicyForTask(InteractionPolicy{Delivery: DeliveryDetailed}, graph.AssuranceA1, true, contract.ScopeProposal{WritePaths: []string{"README.md"}}); got.Delivery != DeliveryDetailed {
		t.Fatalf("explicit detailed policy = %#v, want detailed", got)
	}
}

func TestFormatL1DeliveryReportExplainsCodeWithoutRequiringDiffReview(t *testing.T) {
	report := graph.L1DeliveryReport{
		Summary:            "完成了统一记忆实验骨架。",
		Modules:            []graph.DeliveryModule{{Name: "记忆路由", Purpose: "选择时间尺度", Files: []string{"experiment.py"}, Functions: []string{"路由专家"}}},
		FileChanges:        []graph.DeliveryFileChange{{Path: "experiment.py", ChangeKind: "created", Purpose: "实验入口", Details: []string{"组合三条时间线程"}, UserImpact: []string{"可以启动训练"}}},
		VerificationAssets: []graph.DeliveryFileChange{{Path: "test_experiment.py", ChangeKind: "created", Purpose: "Verifier 冻结的验收资产", Details: []string{"验证训练入口"}, UserImpact: []string{"说明验证覆盖"}}},
		Decisions:          []graph.DeliveryDecision{{Choice: "独立实验目录", Why: "保护平台源码", Basis: []string{"冻结范围"}, Benefits: []string{"可回滚"}, Drawbacks: []string{"需要额外入口"}, Risks: []string{"接口不匹配"}, Mitigations: []string{"平台 smoke"}, Reversibility: "删除实验目录"}},
		Forecast:           graph.DeliveryForecast{Low: 0.4, High: 0.7, Basis: []string{"新任务"}, Assumptions: []string{"平台可用"}, FailureFactors: []string{"接口差异"}, RecordedBeforeRun: true, HistoricalSamples: 8},
		Claims:             []graph.DeliveryClaim{{Statement: "公开验证通过", Status: graph.ClaimVerified, EvidenceIDs: []string{"harness", "checker"}}},
	}
	got := formatL1DeliveryReport(report, string(DeliveryDetailed))
	for _, want := range []string{"模块：记忆路由", "文件 experiment.py", "代码细节：组合三条时间线程", "验收资产 test_experiment.py", "验证细节：验证训练入口", "为什么这样做：保护平台源码", "执行前成功预测：40%-70%", "历史样本量：8"} {
		if !strings.Contains(got, want) {
			t.Fatalf("delivery explanation missing %q:\n%s", want, got)
		}
	}
}

func TestFormatL1DeliveryReportSuppressesUnsupportedForecastRange(t *testing.T) {
	report := graph.L1DeliveryReport{
		Summary: "任务因外部依赖无法完成。",
		Forecast: graph.DeliveryForecast{
			Low: 0.7, High: 0.95, Basis: []string{"当前任务判断"}, Assumptions: []string{"依赖可用"}, FailureFactors: []string{"运行环境缺少依赖"},
			RecordedBeforeRun: true,
		},
	}
	got := formatL1DeliveryReport(report, string(DeliveryNormal))
	for _, want := range []string{"任务已完成", "验证：当前还没有足够证据确认结果可用"} {
		if !strings.Contains(got, want) {
			t.Fatalf("default presentation missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"执行前成功预测", "历史样本量", "预测依据", "70%", "95%", report.Summary} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("default presentation leaked audit content %q:\n%s", unwanted, got)
		}
	}
}

func TestFormatL1DeliveryReportNormalExplainsBehaviorWithoutCodeWalkthrough(t *testing.T) {
	report := graph.L1DeliveryReport{
		Summary: "已完成小工程。",
		FileChanges: []graph.DeliveryFileChange{{
			Path: "tool.py", ChangeKind: "created", Purpose: "提供温度转换功能",
			Locations: []string{"module docs", "converter"}, Details: []string{"uses 9.0/5.0"},
			UserImpact: []string{"可直接调用转换函数"},
		}},
		VerificationAssets: []graph.DeliveryFileChange{{
			Path: "test_tool.py", ChangeKind: "created", Purpose: "验证正负数和零",
			Locations: []string{"test_positive"}, Details: []string{"pytest.approx"},
			UserImpact: []string{"真实命令已通过"},
		}},
	}
	got := formatL1DeliveryReport(report, string(DeliveryNormal))
	for _, unwanted := range []string{"代码细节：", "验证细节：", "位置："} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("normal delivery must not require code walkthrough %q:\n%s", unwanted, got)
		}
	}
	for _, want := range []string{"已处理：tool.py：提供温度转换功能", "你能看到：可直接调用转换函数", "验证：当前还没有足够证据确认结果可用"} {
		if !strings.Contains(got, want) {
			t.Fatalf("normal delivery missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"验收资产", "test_tool.py", "验收含义", report.Summary} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("normal delivery leaked technical or worker content %q:\n%s", unwanted, got)
		}
	}
}

func TestFormatL1DeliveryReportCompactKeepsProductResultWithoutAuditNarrative(t *testing.T) {
	report := graph.L1DeliveryReport{
		Summary: "README.md 中的 teh 已改为 the，且只修改了这一处文档文本。",
		FileChanges: []graph.DeliveryFileChange{{
			Path: "README.md", ChangeKind: "modified", Purpose: "修正唯一的拼写错误",
			Details: []string{"replace teh with the"}, UserImpact: []string{"文档显示正确拼写"},
		}},
		Decisions: []graph.DeliveryDecision{{
			Choice: "最小修改", Why: "范围受限", Benefits: []string{"小"}, Drawbacks: []string{"无"},
			Risks: []string{"无"}, Mitigations: []string{"验证"}, Reversibility: "revert",
		}},
		Claims: []graph.DeliveryClaim{{Statement: "mechanical verification passed", Status: graph.ClaimVerified, EvidenceIDs: []string{"harness", "checker"}}},
		Risks:  []string{"机械检查未覆盖未来新增的其他拼写错误。"},
	}
	got := formatL1DeliveryReport(report, string(DeliveryCompact))
	for _, want := range []string{"任务已完成，候选结果已保留", "已处理：README.md：修正唯一的拼写错误", "你能看到：文档显示正确拼写", "验证：当前交付声明已有完整证据支持"} {
		if !strings.Contains(got, want) {
			t.Fatalf("compact delivery missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{report.Summary, "mechanical verification passed", "机械检查未覆盖", "方案选择：", "为什么这样做：", "好处：", "缺点：", "替代方案：", "回滚方式："} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("compact delivery leaked audit narrative %q:\n%s", unwanted, got)
		}
	}
	if len([]rune(got)) > 900 {
		t.Fatalf("compact delivery length = %d, want <= 900:\n%s", len([]rune(got)), got)
	}
}

func TestFormatL1DeliveryReportDoesNotOverrideCompletedHostState(t *testing.T) {
	status := contract.AIPRunStatus{
		RunState:          contract.RunStateCompleted,
		DeliveryState:     contract.DeliveryStateDelivered,
		VerificationState: contract.VerificationStateVerified,
	}
	report := graph.L1DeliveryReport{
		Summary: "worker said a check failed",
		Claims:  []graph.DeliveryClaim{{Statement: "stale worker claim", Status: graph.ClaimFailed}},
	}
	got := formatL1DeliveryReportForStatus(status, report, string(DeliveryNormal))
	if !strings.Contains(got, "任务已完成并交付") {
		t.Fatalf("worker evidence overrode AIP Host state:\n%s", got)
	}
	if strings.Contains(got, report.Summary) || strings.Contains(got, "stale worker claim") {
		t.Fatalf("default presentation leaked worker narrative:\n%s", got)
	}
}
