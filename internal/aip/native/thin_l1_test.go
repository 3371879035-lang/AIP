package native

import (
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/control"
)

func TestThinL1UsesUserRequestDirectlyForClearExecution(t *testing.T) {
	request := "修复 src/retry.go 中指数退避上限的计算"
	if requiresStructuredL1(scope.RouteDecision{Kind: scope.RouteExecute}, userAssurancePreference{}) {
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

func TestThinL1DoesNotUseTaskPhrasesAndStillHonorsExplicitAssurance(t *testing.T) {
	if requiresStructuredL1(scope.RouteDecision{Kind: scope.RouteExecute}, userAssurancePreference{}) {
		t.Fatal("task vocabulary alone must not trigger structured L1")
	}
	if !requiresStructuredL1(scope.RouteDecision{Kind: scope.RouteExecute}, userAssurancePreference{Explicit: true, Requested: graph.AssuranceA2}) {
		t.Fatal("explicit planned mode should request structured L1")
	}
}

func TestAdmissionStructuredL1UsesObservableStructureInsteadOfWording(t *testing.T) {
	existingProject := aipruntime.ProjectInspection{Snapshot: aipruntime.ProjectSnapshot{Files: []aipruntime.FileSnapshot{{Path: "README.md"}}}}
	tests := []struct {
		name       string
		brief      contract.IdeaBrief
		inspection aipruntime.ProjectInspection
		raw        string
		want       bool
	}{
		{name: "simple local change", brief: contract.IdeaBrief{Requirements: []string{"correct one spelling error"}}, inspection: existingProject, raw: "make this small correction", want: false},
		{name: "three observable requirements", brief: contract.IdeaBrief{Requirements: []string{"produce a runnable result", "record the measured output", "reload the saved state"}}, inspection: existingProject, raw: "prepare the work", want: true},
		{name: "unresolved decision", brief: contract.IdeaBrief{Requirements: []string{"prepare the result"}, Unknowns: []string{"whether analysis or execution is wanted"}}, inspection: existingProject, raw: "help with this idea", want: true},
		{name: "unacceptable outcome", brief: contract.IdeaBrief{Requirements: []string{"integrate the components"}, NonGoals: []string{"the old product must not remain the top-level experience"}}, inspection: existingProject, raw: "combine these into one product", want: true},
		{name: "empty project", brief: contract.IdeaBrief{Requirements: []string{"produce a working utility"}}, inspection: aipruntime.ProjectInspection{}, raw: "make the utility", want: true},
		{name: "wording alone is not an action fact", brief: contract.IdeaBrief{Requirements: []string{"publish the release"}}, inspection: existingProject, raw: "publish the release to the external repository", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := admissionRequiresStructuredL1(test.brief, test.inspection, userAssurancePreference{}); got != test.want {
				t.Fatalf("structured L1 = %t, want %t", got, test.want)
			}
		})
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
	if methodSupportRequired(control.AIPModeNormal, route) {
		t.Fatal("clear A1 execution should not create an L2 planning session")
	}
	if !methodSupportRequired(control.AIPModePlan, route) {
		t.Fatal("Plan mode should activate the read-only L2 method view")
	}
	if methodSupportRequired(control.AIPModeGoal, route) {
		t.Fatal("Goal continuity must not turn optional L2 advice into a pre-worker execution gate")
	}
	if methodSupportRequired(control.AIPModeNormal, route) != methodSupportRequired(control.AIPModeNormal, scope.RouteDecision{Kind: scope.RouteExecute, Reason: "word-document-api-sdk"}) {
		t.Fatal("task vocabulary must not select the L2 production route")
	}
}

func TestExplicitL2PlanIsCompiledWithoutMakingLowRiskWorkDefaultToL2(t *testing.T) {
	if methodPlanCompilationRequired(graph.AssuranceA1, false) {
		t.Fatal("clear A1 work should not compile an L2 method plan")
	}
	if !methodPlanCompilationRequired(graph.AssuranceA1, true) {
		t.Fatal("an explicitly requested L2 plan must remain active for A1 work")
	}
	if methodPlanCompilationRequired(graph.AssuranceA4, false) {
		t.Fatal("high assurance without an actual L2 plan must not manufacture a mandatory planning path")
	}
}
