package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/control"
)

type conversationRuntimeStub struct {
	result control.ConversationResult
}

func (s conversationRuntimeStub) SessionID() string { return "test-session" }
func (s conversationRuntimeStub) RunConversation(context.Context, control.ConversationRequest) (control.ConversationResult, error) {
	return s.result, nil
}
func (s conversationRuntimeStub) RunTaskSpan(context.Context, control.TaskSpan, control.TaskSpanRequest) (control.TaskSpanResult, error) {
	return control.TaskSpanResult{}, nil
}

func TestL1AlignmentHasBoundedComplexUnderstandingWindow(t *testing.T) {
	if alignerModelCallTimeout != 5*time.Minute {
		t.Fatalf("L1 alignment timeout = %s, want 5m", alignerModelCallTimeout)
	}
	if alignerModelCallTimeout <= 2*time.Minute {
		t.Fatalf("L1 alignment timeout = %s must exceed the terse read-only window", alignerModelCallTimeout)
	}
}

func TestAlignmentStopReasonPreservesModelTimeout(t *testing.T) {
	if got := alignmentStopReason(fmt.Errorf("model-call-timeout after 2m0s: %w", context.DeadlineExceeded)); got != "alignment-model-call-timeout" {
		t.Fatalf("timeout stop reason = %q", got)
	}
	if got := alignmentStopReason(errors.New("Idea Brief invalid")); got != "alignment-output-invalid" {
		t.Fatalf("invalid-output stop reason = %q", got)
	}
}

func TestComplexReflectionTimeoutIsBoundedButNotShortReadOnlyWindow(t *testing.T) {
	if complexReflectionModelCallTimeout != 10*time.Minute {
		t.Fatalf("complex reflection timeout = %s, want 10m", complexReflectionModelCallTimeout)
	}
	if complexReflectionModelCallTimeout <= 2*time.Minute {
		t.Fatalf("complex reflection timeout = %s, must exceed the short read-only window", complexReflectionModelCallTimeout)
	}
}

func TestMethodPlannerHasComplexPlanningWindow(t *testing.T) {
	if methodPlannerModelCallTimeout != 10*time.Minute {
		t.Fatalf("method planner timeout = %s, want 10m", methodPlannerModelCallTimeout)
	}
	if methodPlannerModelCallTimeout <= 2*time.Minute {
		t.Fatalf("method planner timeout = %s, must exceed the short read-only window", methodPlannerModelCallTimeout)
	}
}

func TestSpecCheckerHasComplexSemanticReviewWindow(t *testing.T) {
	if specCheckerModelCallTimeout != 10*time.Minute {
		t.Fatalf("spec checker timeout = %s, want 10m", specCheckerModelCallTimeout)
	}
	if specCheckerModelCallTimeout <= 2*time.Minute {
		t.Fatalf("spec checker timeout = %s must exceed the terse read-only window", specCheckerModelCallTimeout)
	}
}

func TestSpecCheckTransferDefectsGetOneSemanticRepairBeforeStopping(t *testing.T) {
	finding := semantic.SpecFinding{ID: "omission-1", Kind: "omission", Summary: "user behavior was omitted", ClaimRef: "goal", SourceRef: "source:user-request"}
	for _, verdict := range []semantic.SpecCheckVerdict{semantic.SpecCheckNeedsInput, semantic.SpecCheckBlocked} {
		if !specCheckRequiresSemanticRepair(semantic.SpecCheckResult{Verdict: verdict, Findings: []semantic.SpecFinding{finding}}) {
			t.Fatalf("verdict %s with a concrete transfer defect skipped semantic repair", verdict)
		}
	}
	if specCheckRequiresSemanticRepair(semantic.SpecCheckResult{Verdict: semantic.SpecCheckPass}) {
		t.Fatal("passing spec check triggered semantic repair")
	}
	if specCheckRequiresSemanticRepair(semantic.SpecCheckResult{Verdict: semantic.SpecCheckBlocked}) {
		t.Fatal("finding-free blocked verdict triggered an unguided rewrite")
	}
}

func TestL1ArbitrationHasComplexDecisionWindow(t *testing.T) {
	if l1ArbitrationModelCallTimeout != 10*time.Minute {
		t.Fatalf("L1 arbitration timeout = %s, want 10m", l1ArbitrationModelCallTimeout)
	}
	if l1ArbitrationModelCallTimeout <= 2*time.Minute {
		t.Fatalf("L1 arbitration timeout = %s must exceed the default role window", l1ArbitrationModelCallTimeout)
	}
}

func TestCoordinatorDefaultModelCallLimitSupportsOneCorrectionLoop(t *testing.T) {
	if got := (&Coordinator{}).modelCallLimit(); got != 24 {
		t.Fatalf("default model call limit = %d, want 24", got)
	}
	if got := (&Coordinator{MaxModelCalls: 7}).modelCallLimit(); got != 7 {
		t.Fatalf("explicit model call limit = %d, want 7", got)
	}
}

func TestMethodMetaCheckUsesHostResolvedAssuranceAfterModelEscalationIsCapped(t *testing.T) {
	// The planner's explanation can observe a large verification gap, but only
	// host-observed facts determine whether that becomes the A4 human-review
	// class. Once the host has capped it to A3, a later meta check must not
	// reapply the model vector and reject the same proposal.
	hostVector := graph.TaskVector{Novelty: 2}
	proposal := graph.MethodGraphProposal{
		Vector:    graph.TaskVector{VerificationGap: 3, Novelty: 2},
		Assurance: graph.AssuranceA3,
	}
	if _, err := proposal.Vector.ResolveAssurance(proposal.Assurance); err == nil {
		t.Fatal("fixture no longer represents the model-vector rejection")
	}
	resolved, err := hostResolvedMethodAssurance(hostVector, proposal)
	if err != nil {
		t.Fatalf("host-resolved A3 proposal was rejected: %v", err)
	}
	if resolved != graph.AssuranceA3 {
		t.Fatalf("resolved assurance = %s, want A3", resolved)
	}
}

func TestExplicitAIPRunCommandDoesNotUsePromptKeywordsForAdmission(t *testing.T) {
	for _, request := range []string{
		"我们先讨论一下这个想法\nAIP 执行模式：完整",
		"修复 retry.go 的重试逻辑\nAIP 执行模式：完整",
		"a sentence with no engineering vocabulary",
	} {
		execute, err := routeForRequest(request)
		if err != nil || execute.Kind != scope.RouteExecute || execute.Reason != "explicit-aip-run-command" {
			t.Fatalf("explicit run route for %q = %+v, err=%v", request, execute, err)
		}
	}
}

func TestCoordinatorHandlesChatInsideAIPHost(t *testing.T) {
	coordinator := &Coordinator{}
	conversationCalls := 0
	_, err := coordinator.HandleTurn(context.Background(), control.AIPTurnRequest{
		Run: control.AIPRunRequest{RawInput: "解释一下这个概念", Mode: control.AIPModeNormal, Runtime: conversationRuntimeStub{}},
		RunConversation: func(context.Context) error {
			conversationCalls++
			return nil
		},
		RunExecution: func(context.Context, control.AIPRunRequest, func(context.Context, control.AIPRunRequest) error) error {
			t.Fatal("chat must not start an AIP task run")
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if conversationCalls != 0 {
		t.Fatalf("legacy conversation callback calls = %d, want 0", conversationCalls)
	}
}

func TestCoordinatorNormalTurnExecutesOnlyAfterModelAdmission(t *testing.T) {
	brief := contract.IdeaBrief{IntentSummary: "change observable state", Requirements: []string{"produce the requested artifact"}}
	coordinator := &Coordinator{}
	executionCalls := 0
	_, err := coordinator.HandleTurn(context.Background(), control.AIPTurnRequest{
		TurnID: "turn-admitted",
		Run: control.AIPRunRequest{
			Mode: control.AIPModeNormal, RawInput: "an expression not present in any route table",
			Runtime: conversationRuntimeStub{result: control.ConversationResult{Admission: &brief}},
		},
		RunExecution: func(_ context.Context, run control.AIPRunRequest, _ func(context.Context, control.AIPRunRequest) error) error {
			executionCalls++
			if !run.UserRecorded || run.AdmissionBrief == nil {
				t.Fatalf("execution request did not carry parent admission: %+v", run)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if executionCalls != 1 {
		t.Fatalf("execution calls = %d, want 1", executionCalls)
	}

	executionCalls = 0
	_, err = coordinator.HandleTurn(context.Background(), control.AIPTurnRequest{
		TurnID: "turn-chat",
		Run:    control.AIPRunRequest{Mode: control.AIPModeNormal, RawInput: "same words", Runtime: conversationRuntimeStub{}},
		RunExecution: func(context.Context, control.AIPRunRequest, func(context.Context, control.AIPRunRequest) error) error {
			executionCalls++
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if executionCalls != 0 {
		t.Fatalf("chat execution calls = %d, want 0", executionCalls)
	}
}

func TestCoordinatorAdmitsDurableReadOnlyWorkAsAnAIPRun(t *testing.T) {
	runRequired := true
	stateChangeRequired := false
	brief := contract.IdeaBrief{
		IntentSummary:       "audit the repository and deliver a durable report",
		Requirements:        []string{"inspect the repository", "deliver an evidence-backed report"},
		RunRequired:         &runRequired,
		StateChangeRequired: &stateChangeRequired,
	}
	coordinator := &Coordinator{}
	executionCalls := 0
	receipt, err := coordinator.HandleTurn(context.Background(), control.AIPTurnRequest{
		TurnID: "turn-durable-read-only",
		Run: control.AIPRunRequest{
			Mode: control.AIPModeNormal, RawInput: "audit this repository and deliver a report",
			Runtime: conversationRuntimeStub{result: control.ConversationResult{Admission: &brief}},
		},
		RunExecution: func(_ context.Context, run control.AIPRunRequest, _ func(context.Context, control.AIPRunRequest) error) error {
			executionCalls++
			if run.AdmissionBrief == nil || run.AdmissionBrief.RunRequired == nil || !*run.AdmissionBrief.RunRequired {
				t.Fatalf("durable read-only admission was not carried into the Run: %+v", run.AdmissionBrief)
			}
			if run.AdmissionBrief.StateChangeRequired == nil || *run.AdmissionBrief.StateChangeRequired {
				t.Fatalf("read-only work was rewritten as a mutation: %+v", run.AdmissionBrief)
			}
			coordinator.mu.Lock()
			coordinator.status = contract.AIPRunStatus{RunID: "run-read-only-audit", RunState: contract.RunStateRunning}
			coordinator.mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if executionCalls != 1 || receipt.Disposition != control.TurnDispositionExecute || receipt.RunID != "run-read-only-audit" {
		t.Fatalf("durable read-only turn calls=%d receipt=%+v", executionCalls, receipt)
	}
}

func TestCoordinatorReportsExploreWhenExecutionAdmissionIsWithdrawn(t *testing.T) {
	brief := contract.IdeaBrief{IntentSummary: "inspect the cause", Requirements: []string{"report the cause"}}
	coordinator := &Coordinator{}
	receipt, err := coordinator.HandleTurn(context.Background(), control.AIPTurnRequest{
		TurnID: "turn-read-only-correction",
		Run: control.AIPRunRequest{
			Mode: control.AIPModeNormal, RawInput: "inspect this problem",
			Runtime: conversationRuntimeStub{result: control.ConversationResult{Admission: &brief}},
		},
		RunExecution: func(context.Context, control.AIPRunRequest, func(context.Context, control.AIPRunRequest) error) error {
			coordinator.mu.Lock()
			coordinator.status = contract.AIPRunStatus{RunID: "run-read-only", State: contract.StateNeedsInput, Stage: "explore"}
			coordinator.mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Disposition != control.TurnDispositionExplore {
		t.Fatalf("disposition=%s, want explore after read-only correction", receipt.Disposition)
	}
}

func TestBoundedTaskRootCannotWidenOrEscapeProject(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "fixture")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := boundedTaskRoot(root, nested); got != nested {
		t.Fatalf("task root = %q, want %q", got, nested)
	}
	outside := t.TempDir()
	if got := boundedTaskRoot(root, outside); got != root {
		t.Fatalf("task root escaped project: %q", got)
	}
}

func TestExplicitReadPathsFromNaturalLanguageRestriction(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"string_tools.py", "test_string_tools.py", "private_notes.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paths, restricted, err := explicitReadPathsFromRequest(root, "only read string_tools.py and test_string_tools.py; only modify string_tools.py")
	if err != nil {
		t.Fatal(err)
	}
	if !restricted || !slices.Equal(paths, []string{"string_tools.py", "test_string_tools.py"}) {
		t.Fatalf("restricted=%v paths=%v", restricted, paths)
	}
	paths, restricted, err = explicitReadPathsFromRequest(root, "\u53ea\u5141\u8bb8\u8bfb\u53d6 string_tools.py \u548c test_string_tools.py\uff0c\u53ea\u5141\u8bb8\u4fee\u6539 string_tools.py")
	if err != nil || !restricted || !slices.Equal(paths, []string{"string_tools.py", "test_string_tools.py"}) {
		t.Fatalf("Chinese restriction: restricted=%v paths=%v err=%v", restricted, paths, err)
	}
	if paths, restricted, err = explicitReadPathsFromRequest(root, "fix string_tools.py"); err != nil || restricted || len(paths) != 0 {
		t.Fatalf("ordinary request became restricted: restricted=%v paths=%v err=%v", restricted, paths, err)
	}
	if _, restricted, err = explicitReadPathsFromRequest(root, "only read missing.py"); !restricted || err == nil {
		t.Fatalf("missing explicit evidence did not fail closed: restricted=%v err=%v", restricted, err)
	}
	if paths, restricted, err = explicitReadPathsFromRequest(root, "D:\\runtime 和许可证只能读取或运行，不能输出许可证内容。"); err != nil || restricted || len(paths) != 0 {
		t.Fatalf("resource access mode = paths:%v restricted:%v err:%v, want ordinary discovery", paths, restricted, err)
	}
	if paths, restricted, err = explicitReadPathsFromRequest(root, "the runtime and license may only read or execute; do not print secrets"); err != nil || restricted || len(paths) != 0 {
		t.Fatalf("English resource access mode = paths:%v restricted:%v err:%v, want ordinary discovery", paths, restricted, err)
	}
}

func TestToolchainsDirSearchesAncestorsOfTaskRoot(t *testing.T) {
	t.Setenv("AIP_TOOLCHAINS_HOME", "")
	root := t.TempDir()
	toolchains := filepath.Join(root, ".toolchains")
	if err := os.MkdirAll(toolchains, 0o755); err != nil {
		t.Fatal(err)
	}
	taskRoot := filepath.Join(root, "repo", "samples", "fixture")
	if err := os.MkdirAll(taskRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := (&Coordinator{}).toolchainsDir(taskRoot); got != toolchains {
		t.Fatalf("toolchains dir = %q, want %q", got, toolchains)
	}
}

func TestToolchainsDirPrefersNearestExistingDirectoryWithoutInspectingContents(t *testing.T) {
	t.Setenv("AIP_TOOLCHAINS_HOME", "")
	root := t.TempDir()
	outer := filepath.Join(root, ".toolchains")
	if err := os.MkdirAll(outer, 0o755); err != nil {
		t.Fatal(err)
	}
	taskRoot := filepath.Join(root, "repo", "samples", "fixture")
	closer := filepath.Join(root, "repo", ".toolchains")
	if err := os.MkdirAll(taskRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(closer, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(closer, "runtime-manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := (&Coordinator{}).toolchainsDir(taskRoot); got != closer {
		t.Fatalf("toolchains dir = %q, want nearest existing directory %q", got, closer)
	}
}

func TestToolchainsDirHonorsExplicitConfigurationBeforeDiscovery(t *testing.T) {
	root := t.TempDir()
	discovered := filepath.Join(root, ".toolchains")
	configured := filepath.Join(t.TempDir(), "configured-toolchains")
	if err := os.MkdirAll(discovered, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIP_TOOLCHAINS_HOME", configured)

	if got := (&Coordinator{}).toolchainsDir(root); got != configured {
		t.Fatalf("toolchains dir = %q, want explicit configuration %q", got, configured)
	}
}

func TestVerifierTimeoutScalesWithAssurance(t *testing.T) {
	tests := []struct {
		assurance graph.AssuranceLevel
		want      time.Duration
	}{
		{graph.AssuranceA0, 3 * time.Minute},
		{graph.AssuranceA1, 5 * time.Minute},
		{graph.AssuranceA2, 8 * time.Minute},
		{graph.AssuranceA3, 10 * time.Minute},
		{graph.AssuranceA4, 10 * time.Minute},
	}
	for _, test := range tests {
		if got := verifierModelCallTimeout(test.assurance); got != test.want {
			t.Fatalf("verifier timeout for %s = %s, want %s", test.assurance, got, test.want)
		}
	}
}

func TestCheckerTimeoutScalesWithAssurance(t *testing.T) {
	tests := []struct {
		assurance graph.AssuranceLevel
		want      time.Duration
	}{
		{graph.AssuranceA0, 3 * time.Minute},
		{graph.AssuranceA1, 5 * time.Minute},
		{graph.AssuranceA2, 8 * time.Minute},
		{graph.AssuranceA3, 10 * time.Minute},
		{graph.AssuranceA4, 10 * time.Minute},
	}
	for _, test := range tests {
		if got := checkerModelCallTimeout(test.assurance); got != test.want {
			t.Fatalf("checker timeout for %s = %s, want %s", test.assurance, got, test.want)
		}
	}
}

func TestL1DeliveryHasBoundedDetailedReportWindow(t *testing.T) {
	if l1DeliveryModelCallTimeout != 5*time.Minute {
		t.Fatalf("L1 delivery timeout = %s, want 5m", l1DeliveryModelCallTimeout)
	}
	if l1DeliveryModelCallTimeout >= complexReflectionModelCallTimeout {
		t.Fatalf("L1 delivery timeout = %s must remain below complex reflection timeout %s", l1DeliveryModelCallTimeout, complexReflectionModelCallTimeout)
	}
}

func TestTrustedVerifierTestPathsAcceptExactNewTestFilesOnly(t *testing.T) {
	paths := []string{
		"experiments/unified_memory_moe/test_unified_memory_moe.py",
		"experiments/unified_memory_moe/unified_memory_moe.py",
		"experiments/unified_memory_moe/README.md",
	}
	if got := trustedVerifierTestPaths(paths); !slices.Equal(got, []string{"experiments/unified_memory_moe/test_unified_memory_moe.py"}) {
		t.Fatalf("trusted verifier tests = %#v", got)
	}
}

func TestSmallRepositoryEvidenceSupportsNonTechnicalScopeWithoutGrantingIt(t *testing.T) {
	root := t.TempDir()
	for relative, content := range map[string]string{
		"file_advisor.py":      "def advise(record):\n    raise NotImplementedError\n",
		"test_file_advisor.py": "from file_advisor import advise\n",
	} {
		if err := os.WriteFile(filepath.Join(root, relative), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inspection, err := aipruntime.InspectProject(root)
	if err != nil {
		t.Fatal(err)
	}
	evidence := alignmentEvidence(inspection, "build me a file helper")
	if !slices.Contains(evidence, "file_advisor.py") || !slices.Contains(evidence, "test_file_advisor.py") {
		t.Fatalf("small repository evidence = %v", evidence)
	}
	draft := contract.IntentDraft{RawRequest: "build me a file helper", Goal: "return advice", EvidenceRefs: []string{"file_advisor.py"}}
	if query := intentScopeQuery(draft); !strings.Contains(query, "file_advisor.py") {
		t.Fatalf("trusted selected evidence was not projected into scope query: %q", query)
	}
}

func TestFrozenIntentUsesOnlyOneProvenImplementationFileAsScopeFallback(t *testing.T) {
	root := t.TempDir()
	for relative, content := range map[string]string{
		"file_advisor.py":      "def advise(record):\n    raise NotImplementedError\n",
		"test_file_advisor.py": "from file_advisor import advise\n",
	} {
		if err := os.WriteFile(filepath.Join(root, relative), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inspection, err := aipruntime.InspectProject(root)
	if err != nil {
		t.Fatal(err)
	}
	draft := contract.IntentDraft{
		RawRequest:   "Build a small metadata helper with the frozen behavior.",
		Goal:         "Return deterministic classification from supplied metadata.",
		Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "Return deterministic classification."}},
		EvidenceRefs: []string{"reflection:pre:only"},
	}
	discovery, err := deriveScopeForFrozenIntent(inspection, draft)
	if err != nil {
		t.Fatalf("unique source fallback must derive an exact scope: %v", err)
	}
	if !slices.Equal(discovery.Candidate.WritePaths, []string{"file_advisor.py"}) {
		t.Fatalf("fallback write scope = %#v", discovery.Candidate.WritePaths)
	}

	if err := os.WriteFile(filepath.Join(root, "another.py"), []byte("def formatter():\n    return None\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inspection, err = aipruntime.InspectProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deriveScopeForFrozenIntent(inspection, draft); !errors.Is(err, aipruntime.ErrNeedsScope) {
		t.Fatalf("multiple implementation candidates must require scope input: %v", err)
	}
}

func TestMalformedAlignmentFallbackPreservesFailureAsHighImpactUnknown(t *testing.T) {
	brief := fallbackBrief("build a file helper", nil, errors.New("truncated JSON"))
	draft := intentDraftFromBrief(brief, scope.RouteDecision{Kind: scope.RouteAmbiguousProgramming}, true)
	if len(draft.Unknowns) == 0 || draft.Unknowns[0].Impact != contract.ImpactHigh {
		t.Fatalf("fallback intent lost alignment failure: %+v", draft)
	}
	if draft.Unknowns[0].Reason == "" {
		t.Fatal("alignment failure unknown has no reason")
	}
}

func TestMalformedAlignmentDoesNotOverrideExplicitProgrammingRequest(t *testing.T) {
	request := "In app.js return Welcome, student for the valid login."
	brief := fallbackBrief(request, []string{"app.js", "app.test.js"}, errors.New("requirements used object items"))
	draft := intentDraftFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, true)

	if draft.Goal != request || len(draft.Requirements) != 1 || draft.Requirements[0].Description != request {
		t.Fatalf("explicit user request was not preserved as authority: %+v", draft)
	}
	if len(draft.Unknowns) != 0 {
		t.Fatalf("model format failure blocked an explicit request: %+v", draft.Unknowns)
	}
	if len(brief.Unknowns) == 0 {
		t.Fatal("alignment failure was lost from the audit brief")
	}
}

func TestExplicitProgrammingMeaningFrameDoesNotFreezeModelDecomposition(t *testing.T) {
	brief := contract.IdeaBrief{
		ID: "refactor", RawRequest: "Refactor parse_value into a top-level function.",
		IntentSummary: "Refactor parse_value", Requirements: []string{
			"Create a top-level parse_value function.",
			"Remove parse_value from Parser.",
			"Update all call sites.",
			"Preserve the complete implementation.",
		},
	}
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if len(frame.Requirements) != 1 || frame.Requirements[0].ID != "req-001" || frame.Requirements[0].Description != brief.RawRequest {
		t.Fatalf("explicit task froze model decomposition instead of the user request: %#v", frame.Requirements)
	}
	if frame.Goal != brief.RawRequest || len(frame.Unknowns) != 0 {
		t.Fatalf("explicit task lost user authority or gained a blocking question: %#v", frame)
	}
}

func TestExplicitProgrammingMeaningFramePreservesGroundedEllipticalNonGoals(t *testing.T) {
	raw := "目标是建立最小训练原型，不要求训练出有效游戏策略、收敛或证明 MoE 优于 Dense。"
	brief := contract.IdeaBrief{
		ID: "memory-training", RawRequest: raw,
		NonGoals: []string{
			"不要求训练出有效游戏策略",
			"不要求收敛",
			"不要求证明 MoE 优于 Dense",
			"不要求修改官方源码",
		},
	}
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	want := []string{"不要求训练出有效游戏策略", "不要求收敛", "不要求证明 MoE 优于 Dense"}
	if !slices.Equal(frame.NonGoals, contract.NormalizeStrings(want)) {
		t.Fatalf("source-grounded elliptical non-goals were not preserved: got=%#v want=%#v", frame.NonGoals, want)
	}
}

func TestExplicitProgrammingMeaningFrameRejectsPositiveClauseAsNonGoal(t *testing.T) {
	raw := "不要求证明 MoE 优于 Dense，但训练必须收敛。"
	brief := contract.IdeaBrief{ID: "training", RawRequest: raw, NonGoals: []string{"不要求收敛"}}
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if len(frame.NonGoals) != 0 {
		t.Fatalf("positive user requirement was inverted into a non-goal: %#v", frame.NonGoals)
	}
}

func TestExplicitProgrammingMeaningFrameUsesNearestNegativeScope(t *testing.T) {
	raw := "但是本任务不要求有效策略、收敛。"
	brief := contract.IdeaBrief{ID: "training", RawRequest: raw, NonGoals: []string{"不要求收敛"}}
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if !slices.Equal(frame.NonGoals, []string{"不要求收敛"}) {
		t.Fatalf("a reversal before the governing negative marker rejected a grounded non-goal: %#v", frame.NonGoals)
	}
}

func TestGuidedMeaningDoesNotFreezeModelDecompositionBeforeUserDecision(t *testing.T) {
	selectedOutcome := "Return deterministic keep, archive, or review advice."
	boundary := "Only a provided in-memory JSON record; no real files, recursive scan, UI, watcher, deletion, or movement."
	explicitBrief := contract.IdeaBrief{
		ID: "explicit", RawRequest: selectedOutcome + " " + boundary,
		Requirements: []string{"Invent a dashboard", "Add a database"}, NonGoals: []string{boundary},
	}
	explicit := meaningFrameFromBrief(explicitBrief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if len(explicit.Requirements) != 1 || explicit.Requirements[0].Description != explicitBrief.RawRequest {
		t.Fatalf("explicit frame froze model requirements: %#v", explicit.Requirements)
	}
	if !slices.Equal(explicit.NonGoals, []string{"Only a provided in-memory JSON record", "no real files, recursive scan, UI, watcher, deletion, or movement"}) {
		t.Fatalf("explicit user boundary was not preserved: %#v", explicit.NonGoals)
	}

	guidedBrief := contract.IdeaBrief{ID: "guided", RawRequest: "Build me a file helper", Requirements: []string{"Invent a dashboard", "Add a database"}}
	guided := meaningFrameFromBrief(guidedBrief, scope.RouteDecision{Kind: scope.RouteAmbiguousProgramming}, false)
	if len(guided.Requirements) != 1 || guided.Requirements[0].Description != guidedBrief.RawRequest {
		t.Fatalf("ambiguous frame froze model requirements before guidance: %#v", guided.Requirements)
	}
	for len(guided.Unknowns) > 0 {
		unknown := guided.Unknowns[0]
		selected := "confirmed without changing executable semantics"
		if unknown.ID == "unknown-visible-outcome" {
			selected = selectedOutcome
		}
		if unknown.ID == "unknown-boundary" {
			selected = boundary
		}
		var err error
		guided, _, err = applyMeaningGuidanceSelection(guided, unknown, selected, "user")
		if err != nil {
			t.Fatal(err)
		}
	}

	if len(guided.Requirements) != 1 || guided.Requirements[0].Description != selectedOutcome {
		t.Fatalf("guided visible outcome was not the only frozen requirement: %#v", guided.Requirements)
	}
	if !slices.Equal(explicit.NonGoals, guided.NonGoals) {
		t.Fatalf("equivalent boundaries diverged: explicit=%#v guided=%#v", explicit.NonGoals, guided.NonGoals)
	}
}

func TestAmbiguousRequestCannotReachBuilderWithoutGuidance(t *testing.T) {
	brief := fallbackBrief("帮我做一个电脑文件管理的东西", nil, nil)
	brief.IntentSummary = "模型猜测：用户要清理运行内存"
	brief.Requirements = []string{"模型猜测：这是运行内存清理工具"}
	brief.NonGoals = []string{"模型猜测：不是磁盘文件管理"}
	brief.Unknowns = []string{"是否使用GPU和CUDA", "用户偏好Python还是Rust"}
	draft := intentDraftFromBrief(brief, scope.RouteDecision{Kind: scope.RouteAmbiguousProgramming}, false)
	if len(draft.Unknowns) != 1 || draft.Unknowns[0].ID != "unknown-visible-outcome" || draft.Unknowns[0].Impact != contract.ImpactHigh {
		t.Fatalf("ambiguous request did not create one blocking value question: %+v", draft.Unknowns)
	}
	if len(draft.Requirements) != 0 || len(draft.NonGoals) != 0 || len(draft.ObservableOutcomes) != 0 {
		t.Fatalf("model hypotheses leaked into confirmed ambiguous intent: %+v", draft)
	}
	if draft.Goal != brief.RawRequest {
		t.Fatalf("ambiguous draft goal = %q, want original user request %q", draft.Goal, brief.RawRequest)
	}
	answer := "先把我的文件按内容分类，并告诉我多久没打开、是否该保留；暂时只读，不删除"
	updated, decision, err := applyGuidanceSelection(draft, draft.Unknowns[0], answer, "user")
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Unknowns) != 0 || len(updated.Decisions) != 1 || decision.Selected != answer {
		t.Fatalf("guidance was not recorded semantically: draft=%+v decision=%+v", updated, decision)
	}
	if decision.Outcome == "" || decision.Tradeoff == "" || decision.Risk == "" || decision.Reversibility == "" {
		t.Fatalf("guidance decision lacks consequences: %+v", decision)
	}
	if updated.Goal != answer || len(updated.Requirements) != 1 || updated.Requirements[0].Description != answer {
		t.Fatalf("free-text visible outcome did not replace the model hypothesis: %+v", updated)
	}
}

func TestMeaningFrameGuidancePreservesStructuredRequirements(t *testing.T) {
	brief := fallbackBrief("帮我做一个电脑文件管理的东西", nil, nil)
	brief.Requirements = []string{"给出文件分类和保留建议"}
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteAmbiguousProgramming}, false)
	agenda, err := semantic.BuildDecisionAgenda(frame, 5)
	if err != nil {
		t.Fatal(err)
	}
	unknown, ok := semantic.NextDecisionQuestion(agenda)
	if !ok || unknown.ID != "unknown-visible-outcome" {
		t.Fatalf("first value question = %#v", unknown)
	}
	if len(frame.Requirements) != 1 || frame.Requirements[0].Description != brief.RawRequest {
		t.Fatalf("model decomposition entered ambiguous frozen semantics: %#v", frame.Requirements)
	}
	before := len(frame.Requirements)
	updated, decision, err := applyMeaningGuidanceSelection(frame, unknown, "只读输出文件分类、内容摘要、存放位置和保留建议", "user")
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Requirements) != before || len(updated.Decisions) != 1 {
		t.Fatalf("guidance changed requirement cardinality: frame=%#v decision=%#v", updated, decision)
	}
	if updated.Requirements[0].Semantics.ObservableResult != decision.Selected || len(updated.Requirements[0].DecisionIDs) != 1 {
		t.Fatalf("guidance was not compiled into structured semantics: %#v", updated.Requirements[0])
	}
}

func TestVagueMeaningFrameBuildsDomainNeutralValueAgenda(t *testing.T) {
	brief := fallbackBrief("我有一个还没想清楚的想法", nil, nil)
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteAmbiguousProgramming}, false)
	agenda, err := semantic.BuildDecisionAgenda(frame, 5)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"unknown-visible-outcome", "unknown-boundary", "unknown-acceptance"}
	if len(agenda.Questions) != len(want) {
		t.Fatalf("questions = %#v", agenda.Questions)
	}
	for index, id := range want {
		if agenda.Questions[index].ID != id {
			t.Fatalf("question %d = %q, want %q", index, agenda.Questions[index].ID, id)
		}
	}
}

func TestIntentExplanationLevelAdaptsWithoutChangingRequirements(t *testing.T) {
	clearBrief := contract.IdeaBrief{ID: "clear", RawRequest: "fix parser bug", IntentSummary: "fix parser bug", Requirements: []string{"parser returns the expected value"}}
	clear := intentDraftFromBrief(clearBrief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if clear.ExplanationLevel != contract.ExplanationConcise {
		t.Fatalf("clear task level = %q", clear.ExplanationLevel)
	}
	guidedBrief := clearBrief
	guidedBrief.RawRequest = "帮我做一个文件管理的东西"
	guided := intentDraftFromBrief(guidedBrief, scope.RouteDecision{Kind: scope.RouteAmbiguousProgramming}, false)
	if guided.ExplanationLevel != contract.ExplanationGuided {
		t.Fatalf("ambiguous task level = %q", guided.ExplanationLevel)
	}
	noviceBrief := guidedBrief
	noviceBrief.RawRequest = "我完全不懂编程，帮我做一个文件管理的东西"
	novice := intentDraftFromBrief(noviceBrief, scope.RouteDecision{Kind: scope.RouteAmbiguousProgramming}, false)
	if novice.ExplanationLevel != contract.ExplanationFoundational {
		t.Fatalf("novice task level = %q", novice.ExplanationLevel)
	}
}

func TestExplicitTaskOutlineFreezesUserAuthoredValueChoices(t *testing.T) {
	request := `AIP task:
outcome: Return deterministic advice for one supplied JSON metadata record.
boundary: Only use the supplied record; do not scan, move, delete, or write files.
privacy: Persist nothing and make no external access.
reversibility: Return advice only; never execute file changes.
acceptance: The automated test covers archive, keep, review, and missing-date cases.`
	brief := contract.IdeaBrief{
		ID: "expert-outline", RawRequest: request,
		IntentSummary: "model-authored summary must not become authority",
		Requirements:  []string{"model-authored database requirement"},
	}
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if frame.Goal != "Return deterministic advice for one supplied JSON metadata record." {
		t.Fatalf("goal = %q", frame.Goal)
	}
	if got := frame.Requirements[0].Description; got != frame.Goal {
		t.Fatalf("requirement = %q, want user outcome %q", got, frame.Goal)
	}
	if len(frame.Unknowns) != 0 || len(frame.Decisions) != 5 {
		t.Fatalf("outline must resolve its own value choices: unknowns=%#v decisions=%#v", frame.Unknowns, frame.Decisions)
	}
	if !slices.Equal(frame.NonGoals, []string{"Only use the supplied record", "do not scan, move, delete, or write files"}) {
		t.Fatalf("boundary = %#v", frame.NonGoals)
	}
	if frame.PrivacyBoundaries[0] != "Persist nothing and make no external access." || frame.Reversibility != "Return advice only; never execute file changes." || frame.AcceptanceMode != "The automated test covers archive, keep, review, and missing-date cases." {
		t.Fatalf("outline lost a user value choice: %#v", frame)
	}
}

func TestExplicitTaskOutlineSplitsFileAdvisorBoundaryBehavior(t *testing.T) {
	request := `AIP task:
outcome: Return deterministic advice for one supplied JSON metadata record.
boundary: Only a provided in-memory JSON record; no real files, recursive scan, UI, watcher, deletion, or movement. Classify .pdf/.doc/.docx/.txt/.md as documents; .png/.jpg/.jpeg/.webp as images. Missing path or created_on, invalid dates, or missing last_opened_on require review. Important records or records unused for fewer than 30 days are keep; records unused for 365 days or more are archive; other valid records are review.
privacy: Persist nothing and make no external access.
reversibility: Return advice only; never execute file changes.
acceptance: Automated tests cover archive, keep, review, and missing-date cases.`
	frame := meaningFrameFromBrief(contract.IdeaBrief{ID: "file-advisor", RawRequest: request}, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if len(frame.NonGoals) != 2 {
		t.Fatalf("negative boundary clauses = %#v, want only the two scope restrictions", frame.NonGoals)
	}
	joinedNonGoals := strings.Join(frame.NonGoals, "\n")
	if !strings.Contains(joinedNonGoals, "Only a provided in-memory JSON record") || !strings.Contains(joinedNonGoals, "no real files") {
		t.Fatalf("scope restrictions were not preserved: %#v", frame.NonGoals)
	}
	joinedRequirements := make([]string, 0, len(frame.Requirements))
	for _, requirement := range frame.Requirements {
		joinedRequirements = append(joinedRequirements, requirement.Description)
	}
	joined := strings.Join(joinedRequirements, "\n")
	for _, expected := range []string{"Classify .pdf/.doc/.docx/.txt/.md as documents", "Missing path or created_on", "Important records", "records unused for 365 days or more"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("positive boundary rule %q missing from requirements: %#v", expected, frame.Requirements)
		}
	}
}

func TestIncompleteExplicitTaskOutlineFallsBackToNormalRequest(t *testing.T) {
	brief := contract.IdeaBrief{ID: "incomplete", RawRequest: "AIP task:\noutcome: show a result"}
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if frame.Goal != brief.RawRequest || len(frame.Decisions) != 0 {
		t.Fatalf("incomplete outline became authoritative: %#v", frame)
	}
}

func TestExplicitTaskOutlineAndGuidedChoicesShareFrozenTaskSemantics(t *testing.T) {
	outcome := "Return deterministic advice for one supplied JSON metadata record."
	boundary := "Only use the supplied record; do not scan, move, delete, or write files."
	privacy := "Persist nothing and make no external access."
	reversibility := "Return advice only; never execute file changes."
	acceptance := "The automated test covers archive, keep, review, and missing-date cases."
	expert := meaningFrameFromBrief(contract.IdeaBrief{ID: "expert", RawRequest: "AIP task:\noutcome: " + outcome + "\nboundary: " + boundary + "\nprivacy: " + privacy + "\nreversibility: " + reversibility + "\nacceptance: " + acceptance}, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	guided := semantic.MeaningFrame{
		ID: "guided", RawRequest: "Please guide me to a file helper.", Goal: "Please guide me to a file helper.",
		Requirements: []semantic.MeaningRequirement{{ID: "req-candidate-001", Description: "Please guide me to a file helper.", Semantics: canonicalBehaviorSemantics("Please guide me to a file helper."), SourceRefs: []string{"source:user-request"}}},
		Unknowns: []contract.IntentUnknown{
			{ID: "unknown-visible-outcome", Impact: contract.ImpactHigh},
			{ID: "unknown-boundary", Impact: contract.ImpactHigh},
			{ID: "unknown-privacy", Impact: contract.ImpactHigh},
			{ID: "unknown-reversibility", Impact: contract.ImpactHigh},
			{ID: "unknown-acceptance", Impact: contract.ImpactHigh},
		},
	}
	for _, answer := range []struct{ id, value string }{
		{"unknown-visible-outcome", outcome}, {"unknown-boundary", boundary}, {"unknown-privacy", privacy}, {"unknown-reversibility", reversibility}, {"unknown-acceptance", acceptance},
	} {
		var unknown contract.IntentUnknown
		for _, candidate := range guided.Unknowns {
			if candidate.ID == answer.id {
				unknown = candidate
				break
			}
		}
		var err error
		guided, _, err = applyMeaningGuidanceSelection(guided, unknown, answer.value, "user")
		if err != nil {
			t.Fatal(err)
		}
	}
	expertTask := frozenTaskSemantics(mustCompileMeaningFrame(t, expert))
	guidedTask := frozenTaskSemantics(mustCompileMeaningFrame(t, guided))
	if got, want := graph.HashTaskSemantics(expertTask), graph.HashTaskSemantics(guidedTask); got != want {
		t.Fatalf("equivalent expert and guided tasks diverged: %s != %s", got, want)
	}
}

func mustCompileMeaningFrame(t *testing.T, frame semantic.MeaningFrame) contract.IntentDraft {
	t.Helper()
	frame = semantic.NormalizeMeaningFrame(frame)
	hash, err := semantic.MeaningFrameSHA256(frame)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := semantic.CompileIntent(frame, semantic.SpecCheckResult{Version: semantic.SpecCheckVersion, MeaningFrameSHA256: hash, Verdict: semantic.SpecCheckPass})
	if err != nil {
		t.Fatal(err)
	}
	return draft
}

func TestTechnicalModelUnknownsDoNotBecomeUserValueQuestions(t *testing.T) {
	brief := fallbackBrief("修复 parse_retry_after", nil, nil)
	brief.Unknowns = []string{"Python具体版本", "是否使用GPU"}
	draft := intentDraftFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if len(draft.Unknowns) != 0 {
		t.Fatalf("technical model unknowns became user questions: %+v", draft.Unknowns)
	}
}

func TestClearProgrammingIntentDoesNotPromoteModelInventionsToRequirements(t *testing.T) {
	brief := contract.IdeaBrief{
		ID: "clear", RawRequest: "In app.js return Welcome, student for the valid login.",
		IntentSummary: "Generalize the welcome branch",
		Requirements:  []string{"Use the username parameter dynamically", "Add localization support"},
		NonGoals:      []string{"Do not support hardcoded messages"},
	}
	draft := intentDraftFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if draft.Goal != brief.RawRequest || len(draft.Requirements) != 1 || draft.Requirements[0].Description != brief.RawRequest {
		t.Fatalf("model inventions became frozen semantics: %+v", draft)
	}
	if len(draft.NonGoals) != 0 {
		t.Fatalf("unconfirmed model non-goals became authority: %+v", draft.NonGoals)
	}
}

func TestBroadRequestsShareOneUserVisibleAlignmentGate(t *testing.T) {
	requests := []string{
		"帮我做一个电脑内存管理的东西",
		"给网约车司机做一个乘客助手",
		"做一个电商客服系统",
		"Build me a personal file organizer",
		"帮我搭建一个校园二手交易平台",
	}
	for _, request := range requests {
		t.Run(request, func(t *testing.T) {
			route := scope.RouteDecision{Kind: scope.RouteExplore, Reason: "model-requested-exploration"}
			if route.Kind != scope.RouteAmbiguousProgramming {
				t.Fatalf("route = %s, want ambiguous programming", route.Kind)
			}
			brief := fallbackBrief(request, nil, nil)
			brief.IntentSummary = "unconfirmed model hypothesis"
			brief.Requirements = []string{"unconfirmed technical choice"}
			brief.Unknowns = []string{"which framework"}
			draft := intentDraftFromBrief(brief, route, false)
			if draft.Goal != request || len(draft.Requirements) != 0 || len(draft.Unknowns) != 1 || draft.Unknowns[0].ID != "unknown-visible-outcome" {
				t.Fatalf("ambiguous gate leaked model semantics: %+v", draft)
			}
		})
	}
}

func TestVerificationPreflightStopsBeforeWorkerWithoutTrustedCommand(t *testing.T) {
	if err := verificationPreflight(nil, true); err == nil || err.Error() != "verification-unavailable" {
		t.Fatalf("preflight error = %v", err)
	}
}

func TestCompileCanonicalExecutionRefusesLegacyFallbackWithoutBehaviorCases(t *testing.T) {
	draft := contract.IntentDraft{
		ID: "intent-1", Goal: "normalize a title", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "normalize a title"}},
	}
	scopeProposal := contract.ScopeProposal{ID: "scope-1", ReadPaths: []string{"app.py", "test_app.py"}, WritePaths: []string{"app.py"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	acceptance := contract.AcceptanceBundle{
		IntentID: draft.ID, Frozen: true,
		Criteria: []contract.AcceptanceCriterion{{ID: "assert-1", RequirementIDs: []string{"req-1"}, Kind: "command", CommandID: "test", Description: "behavior passes", Expected: "exit 0"}},
	}
	if _, _, _, err := compileCanonicalExecution(draft, acceptance, scopeProposal); err == nil {
		t.Fatal("canonical compile silently fell back without behavior cases")
	}
}

func TestCompileCanonicalExecutionProjectsFrozenProgram(t *testing.T) {
	draft := contract.IntentDraft{
		ID: "intent-1", Goal: "normalize a title", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "normalize a title"}},
	}
	scopeProposal := contract.ScopeProposal{ID: "scope-1", ReadPaths: []string{"app.py", "test_app.py"}, WritePaths: []string{"app.py"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow}
	acceptance := contract.AcceptanceBundle{
		IntentID: draft.ID, Frozen: true,
		BehaviorCases: []contract.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "Hello", When: "normalize", Then: "hello"},
			{ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "empty", When: "normalize", Then: "empty"},
		},
		Criteria: []contract.AcceptanceCriterion{{ID: "assert-1", RequirementIDs: []string{"req-1"}, Kind: "command", CommandID: "test", Description: "behavior passes", Expected: "exit 0"}},
	}
	canonical, execution, manifest, err := compileCanonicalExecution(draft, acceptance, scopeProposal)
	if err != nil {
		t.Fatal(err)
	}
	if canonical.SemanticSHA256 == "" || manifest.SemanticSHA256 != canonical.SemanticSHA256 || execution.ID != canonical.Program.ID {
		t.Fatalf("canonical authority was not preserved: canonical=%#v manifest=%#v execution=%#v", canonical, manifest, execution)
	}
	if err := aipruntime.ValidateProgram(execution); err != nil {
		t.Fatal(err)
	}
}
