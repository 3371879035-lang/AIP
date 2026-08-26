package native

import (
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

func TestBuildExploreL1DeliveryReportIsReadOnlyAndHonest(t *testing.T) {
	report := buildExploreL1DeliveryReport(
		contract.IdeaBrief{IntentSummary: "验证一个记忆调用实验的可行性"},
		contract.IntentDraft{Goal: "验证记忆调用实验的工程可行性", Requirements: []contract.IntentRequirement{{ID: "r1", Description: "先保留只读探索"}}},
		InteractionPolicy{TaskMode: TaskModeExplore, Explanation: ExplanationFoundational},
	)
	if !strings.Contains(report.Summary, "只读探索") || len(report.FileChanges) != 0 || len(report.Modules) != 0 {
		t.Fatalf("explore report must not imply code execution: %#v", report)
	}
	if len(report.Claims) != 2 || report.Claims[1].Status != graph.ClaimUnknown {
		t.Fatalf("explore claims = %#v", report.Claims)
	}
}
