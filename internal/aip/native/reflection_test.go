package native

import (
	"errors"
	"strings"
	"testing"

	"reasonix/internal/aip/reflection"
)

func TestResearchSignalsAreRiskTriggered(t *testing.T) {
	local := researchSignals("Fix the off-by-one bug in parser.go")
	if local.UserRequested || local.NewDependency || local.ArchitectureDecision || local.SecurityOrLegal {
		t.Fatalf("local fix unexpectedly required research: %+v", local)
	}

	risky := researchSignals("联网搜索 GitHub，选择一个最新安全框架并评估性能和许可证")
	if !risky.UserRequested || !risky.NewDependency || !risky.PerformanceClaim || !risky.SecurityOrLegal || !risky.ExternalFact {
		t.Fatalf("risk signals were missed: %+v", risky)
	}
}

func TestResearchSignalsDoNotTreatRejectedDependencyAsNewDependency(t *testing.T) {
	for _, request := range []string{
		"Fix the parser and do not add dependencies.",
		"Refactor the method, preserve behavior, and do not change unrelated behavior or add dependencies.",
		"实现文件建议器，不新增依赖，也不访问网络。",
		"Build a standard-library-only helper with no external packages.",
	} {
		if signals := researchSignals(request); signals.NewDependency {
			t.Fatalf("negative dependency constraint triggered research: %q => %+v", request, signals)
		}
	}
}

func TestRequiredResearchFailureHasStableStopReason(t *testing.T) {
	reason := reflectionFailureReason(reflection.ResearchTrigger{Required: true}, errors.New("network timeout"))
	if !strings.HasPrefix(reason, "research-unavailable:") {
		t.Fatalf("reason = %q", reason)
	}
	if got := reflectionFailureReason(reflection.ResearchTrigger{}, errors.New("invalid report")); got != "invalid report" {
		t.Fatalf("local reflection reason = %q", got)
	}
}
