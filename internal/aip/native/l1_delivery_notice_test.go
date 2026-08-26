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

func TestFormatL1DeliveryReportExplainsCodeWithoutRequiringDiffReview(t *testing.T) {
	report := graph.L1DeliveryReport{
		Summary:            "完成了统一记忆实验骨架。",
		Modules:            []graph.DeliveryModule{{Name: "记忆路由", Purpose: "选择时间尺度", Files: []string{"experiment.py"}, Functions: []string{"路由专家"}}},
		FileChanges:        []graph.DeliveryFileChange{{Path: "experiment.py", ChangeKind: "created", Purpose: "实验入口", Details: []string{"组合三条时间线程"}, UserImpact: []string{"可以启动训练"}}},
		VerificationAssets: []graph.DeliveryFileChange{{Path: "test_experiment.py", ChangeKind: "created", Purpose: "Verifier 冻结的验收资产", Details: []string{"验证训练入口"}, UserImpact: []string{"说明验证覆盖"}}},
		Decisions:          []graph.DeliveryDecision{{Choice: "独立实验目录", Why: "保护平台源码", Basis: []string{"冻结范围"}, Benefits: []string{"可回滚"}, Drawbacks: []string{"需要额外入口"}, Risks: []string{"接口不匹配"}, Mitigations: []string{"平台 smoke"}, Reversibility: "删除实验目录"}},
		Forecast:           graph.DeliveryForecast{Low: 0.4, High: 0.7, Basis: []string{"新任务"}, Assumptions: []string{"平台可用"}, FailureFactors: []string{"接口差异"}, RecordedBeforeRun: true},
		Claims:             []graph.DeliveryClaim{{Statement: "公开验证通过", Status: graph.ClaimVerified, EvidenceIDs: []string{"harness", "checker"}}},
	}
	got := formatL1DeliveryReport(report, string(DeliveryDetailed))
	for _, want := range []string{"模块：记忆路由", "文件 experiment.py", "代码细节：组合三条时间线程", "验收资产 test_experiment.py", "验证细节：验证训练入口", "为什么这样做：保护平台源码", "执行前成功预测：40%-70%", "历史样本量：0"} {
		if !strings.Contains(got, want) {
			t.Fatalf("delivery explanation missing %q:\n%s", want, got)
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
	for _, want := range []string{"文件 tool.py", "提供温度转换功能", "用户可见影响：可直接调用转换函数", "验收资产 test_tool.py", "验收含义：真实命令已通过"} {
		if !strings.Contains(got, want) {
			t.Fatalf("normal delivery missing %q:\n%s", want, got)
		}
	}
}
