package native

import (
	"testing"

	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
)

func TestThinL1UsesUserRequestDirectlyForClearExecution(t *testing.T) {
	request := "修复 src/retry.go 中指数退避上限的计算"
	if requiresStructuredL1(request, scope.RouteDecision{Kind: scope.RouteExecute}, userAssurancePreference{}) {
		t.Fatal("clear local repair should not require an extra L1 model call")
	}
	brief := directIdeaBrief(request, []string{"src/retry.go"})
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteExecute}, false)
	check, err := directSpecCheck(frame)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := semantic.CompileIntent(frame, check); err != nil {
		t.Fatalf("direct task should compile: %v", err)
	}
}

func TestThinL1EscalatesFromZeroAndExplicitPlanning(t *testing.T) {
	if !requiresStructuredL1("从零创建一个记忆调用 MoE 训练实验", scope.RouteDecision{Kind: scope.RouteExecute}, userAssurancePreference{}) {
		t.Fatal("from-zero engineering needs a visible L1 understanding checkpoint")
	}
	if !requiresStructuredL1("修复 retry.go", scope.RouteDecision{Kind: scope.RouteExecute}, userAssurancePreference{Explicit: true, Requested: graph.AssuranceA2}) {
		t.Fatal("explicit planned mode should request structured L1")
	}
}

func TestIndependentSpecCheckerIsReservedForExplicitHighAssurance(t *testing.T) {
	frame := semantic.MeaningFrame{Goal: "fix retry", RawRequest: "fix retry", Requirements: []semantic.MeaningRequirement{{ID: "r1", Description: "fix retry"}}}
	if requiresIndependentSpecCheck(userAssurancePreference{}, frame) {
		t.Fatal("ordinary structured L1 work must not add the independent SpecChecker call")
	}
	if !requiresIndependentSpecCheck(userAssurancePreference{Explicit: true, Requested: graph.AssuranceA3}, frame) {
		t.Fatal("explicit A3 work must retain the independent semantic check")
	}
}

func TestMethodSupportIsOptionalForClearExecution(t *testing.T) {
	route := scope.RouteDecision{Kind: scope.RouteExecute}
	if methodSupportRequired("修复 src/retry.go 中的退避计算", route, graph.AssuranceA1) {
		t.Fatal("clear A1 execution should not create an L2 planning session")
	}
	if !methodSupportRequired("修复 src/retry.go 中的退避计算，先调研方案", route, graph.AssuranceA1) {
		t.Fatal("an explicit research request should activate L2")
	}
	if !methodSupportRequired("修复 src/retry.go 中的退避计算", route, graph.AssuranceA2) {
		t.Fatal("A2 work should activate L2 method support")
	}
}

func TestExplicitL2PlanIsCompiledWithoutMakingLowRiskWorkDefaultToL2(t *testing.T) {
	if methodPlanCompilationRequired(graph.AssuranceA1, false) {
		t.Fatal("clear A1 work should not compile an L2 method plan")
	}
	if !methodPlanCompilationRequired(graph.AssuranceA1, true) {
		t.Fatal("an explicitly requested L2 plan must remain active for A1 work")
	}
	if !methodPlanCompilationRequired(graph.AssuranceA2, false) {
		t.Fatal("A2 work must retain the required L2 planning path")
	}
}
