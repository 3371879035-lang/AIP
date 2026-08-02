package native

import (
	"strings"
	"testing"

	"reasonix/internal/aip/reflection"
)

func TestPreReflectionNoticeExplainsTradeoffsAndForecastHonesty(t *testing.T) {
	report := reflection.Report{
		Phase: reflection.PhasePre,
		Feasibility: []reflection.FeasibilityPart{{
			Category: reflection.FeasibilityApprox,
			Claim:    "可以完成受控范围内的实现",
			Basis:    "项目已有测试入口",
		}},
		Decisions: []reflection.DecisionExplanation{{
			Choice:        "先做最小闭环",
			Why:           "先验证核心行为",
			Benefits:      []string{"减少误改"},
			Drawbacks:     []string{"暂不覆盖全部场景"},
			Risks:         []string{"边界案例可能遗漏"},
			Mitigations:   []string{"由 Critic 补充反例"},
			Reversibility: "可以创建新 revision",
			CanDo:         []string{"修改批准文件"},
			CannotDo:      []string{"静默扩大权限"},
			Unknowns:      []string{"真实项目泛化效果"},
		}},
		Forecast: reflection.ModelForecast{Low: 0.55, High: 0.75},
	}

	text, detail := formatReflectionNotice(report)
	if text != "AIP 工作前反思完成" {
		t.Fatalf("text = %q", text)
	}
	for _, want := range []string{"好处：减少误改", "缺点：暂不覆盖全部场景", "风险：边界案例可能遗漏", "应对：由 Critic 补充反例", "模型预测区间：55%-75%", "不参与 ready 判定"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
}

func TestPostReflectionNoticeSeparatesEvidenceAndResidualRisk(t *testing.T) {
	report := reflection.Report{
		Phase:          reflection.PhasePost,
		Implemented:    []string{"目标行为通过真实测试"},
		NotImplemented: []string{"没有覆盖外部服务"},
		ResidualRisks:  []string{"外部 API 尚未验证"},
		ManualChecks:   []string{"确认交互文案"},
		EvidenceRefs:   []string{"verification-receipt.json"},
	}

	text, detail := formatReflectionNotice(report)
	if text != "AIP 工作后反思完成" {
		t.Fatalf("text = %q", text)
	}
	for _, want := range []string{"已实现：目标行为通过真实测试", "未实现：没有覆盖外部服务", "剩余风险：外部 API 尚未验证", "证据：verification-receipt.json"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
}
