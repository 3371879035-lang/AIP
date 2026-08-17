package native

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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

func TestComplexReflectionTimeoutIsBoundedButNotShortReadOnlyWindow(t *testing.T) {
	if complexReflectionModelCallTimeout != 10*time.Minute {
		t.Fatalf("complex reflection timeout = %s, want 10m", complexReflectionModelCallTimeout)
	}
	if complexReflectionModelCallTimeout <= 2*time.Minute {
		t.Fatalf("complex reflection timeout = %s, must exceed the short read-only window", complexReflectionModelCallTimeout)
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

func TestExecutionModeDirectiveCannotRouteChatIntoAIP(t *testing.T) {
	coordinator := &Coordinator{}
	if coordinator.ShouldHandle("我们先讨论一下这个想法\nAIP 执行模式：完整") {
		t.Fatal("execution mode directive changed a chat-only request into a programming request")
	}
	if !coordinator.ShouldHandle("修复 retry.go 的重试逻辑\nAIP 执行模式：完整") {
		t.Fatal("programming request lost its AIP route after removing execution mode directive")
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

func TestManagedToolchainsDirSearchesAncestorsOfTaskRoot(t *testing.T) {
	root := t.TempDir()
	toolchains := filepath.Join(root, ".toolchains")
	if err := os.MkdirAll(toolchains, 0o755); err != nil {
		t.Fatal(err)
	}
	taskRoot := filepath.Join(root, "repo", "samples", "fixture")
	if err := os.MkdirAll(taskRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := (&Coordinator{}).managedToolchainsDir(taskRoot); got != toolchains {
		t.Fatalf("managed toolchains dir = %q, want %q", got, toolchains)
	}
}

func TestManagedToolchainsDirSkipsCloserDirectoryWithoutManagedPython(t *testing.T) {
	root := t.TempDir()
	wanted := filepath.Join(root, ".toolchains")
	pythonName := "python"
	if runtime.GOOS == "windows" {
		pythonName += ".exe"
	}
	python := filepath.Join(wanted, "python-3.12-standalone", "python", pythonName)
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("managed-python"), 0o700); err != nil {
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
	if err := os.WriteFile(filepath.Join(closer, "aip-reasonix.exe"), []byte("not-python"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := (&Coordinator{}).managedToolchainsDir(taskRoot); got != wanted {
		t.Fatalf("managed toolchains dir = %q, want Python-capable ancestor %q", got, wanted)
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

func TestBootstrapContractProvidesExactAlignmentEvidence(t *testing.T) {
	root := t.TempDir()
	for relative, content := range map[string]string{
		"README.md":                       "platform root\n",
		"aiarena/1v1/actor/agent.py":      "class Agent: pass\n",
		"aiarena/1v1/actor/agent_demo.py": "def demo(): pass\n",
		"algorithm_torch.py":              "def algorithm(): pass\n",
		"learner/train.py":                "def train(): pass\n",
		"unrelated_secret.py":             "secret = True\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inspection, err := aipruntime.InspectProject(root)
	if err != nil {
		t.Fatal(err)
	}
	request := "AIP bootstrap create paths (exact): experiments/unified_memory_moe/unified_memory_moe.py\n" +
		"AIP bootstrap read paths (exact): README.md, aiarena/1v1/actor/agent.py, aiarena/1v1/actor/agent_demo.py, algorithm_torch.py, learner/train.py\n" +
		"AIP bootstrap verification: python -m unittest discover -s experiments/unified_memory_moe"
	want := []string{"README.md", "aiarena/1v1/actor/agent.py", "aiarena/1v1/actor/agent_demo.py", "algorithm_torch.py", "learner/train.py"}
	if got := alignmentEvidence(inspection, request); !slices.Equal(got, want) {
		t.Fatalf("bootstrap alignment evidence = %#v, want %#v", got, want)
	}
}

func TestBootstrapIdeaBriefKeepsFullContractOutOfGraphFacingSummary(t *testing.T) {
	request := "Implement a bounded experiment. The platform is read-only. Never inspect the private training project.\n\nGoal: preserve unified-memory routing, a 133ms p99 bound, and a bounded smoke.\n\nWrite actual implementation code, deterministic tests, and an honest smoke report.\n\nAIP bootstrap create paths (exact): experiments/demo.py\nAIP bootstrap read paths (exact): README.md\nAIP bootstrap verification: python -m unittest discover -s experiments"
	bootstrap, enabled, err := bootstrapExperimentContractFromRequest(request)
	if err != nil || !enabled {
		t.Fatalf("bootstrap parse err=%v enabled=%t", err, enabled)
	}
	brief := bootstrapIdeaBrief(request, []string{"README.md"}, bootstrap)
	if brief.RawRequest != request || brief.IntentSummary == request || len(brief.Requirements) != 3 {
		t.Fatalf("bootstrap brief did not separate audit source from compact intent: %#v", brief)
	}
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	joinedRequirements := make([]string, 0, len(frame.Requirements))
	for _, requirement := range frame.Requirements {
		joinedRequirements = append(joinedRequirements, requirement.Description)
	}
	if frame.Goal != brief.IntentSummary || len(frame.Requirements) != 6 || !strings.Contains(strings.Join(joinedRequirements, "\n"), "unified-memory") || !strings.Contains(strings.Join(joinedRequirements, "\n"), "Never inspect") {
		t.Fatalf("bootstrap meaning frame lost structured semantics: %#v", frame)
	}
	draft := intentDraftFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	if draft.Goal != brief.IntentSummary || len(draft.Requirements) != 3 || draft.Requirements[0].Description == request {
		t.Fatalf("bootstrap intent draft re-expanded raw contract: %#v", draft)
	}
}

func TestBootstrapIdeaBriefPreservesExplicitHostRuntimeContract(t *testing.T) {
	request := "Goal: run a bounded real-platform experiment.\n" +
		"AIP bootstrap create paths (exact): experiments/demo.py\n" +
		"AIP bootstrap read paths (exact): README.md\n" +
		"AIP bootstrap verification: python -m unittest discover -s experiments\n" +
		"AIP runtime platform root (read-only, execution only): use AIP_HOK_PLATFORM_ROOT.\n" +
		"AIP runtime gamecore endpoint: use AIP_GAMECORE_ADDR.\n" +
		"AIP runtime container: use AIP_HOK_DOCKER_IMAGE and verify AIP_HOK_DOCKER_DIGEST.\n" +
		"AIP dependency boundary: do not install runtime dependencies on the Host."
	bootstrap, enabled, err := bootstrapExperimentContractFromRequest(request)
	if err != nil || !enabled {
		t.Fatalf("bootstrap parse err=%v enabled=%t", err, enabled)
	}

	brief := bootstrapIdeaBrief(request, []string{"README.md"}, bootstrap)
	joined := strings.Join(brief.Requirements, "\n")
	for _, want := range []string{
		"AIP_HOK_PLATFORM_ROOT",
		"AIP_GAMECORE_ADDR",
		"AIP_HOK_DOCKER_IMAGE",
		"AIP_HOK_DOCKER_DIGEST",
		"do not install runtime dependencies on the Host",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("bootstrap idea brief lost Host runtime contract %q: %#v", want, brief.Requirements)
		}
	}

	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	descriptions := make([]string, 0, len(frame.Requirements))
	for _, requirement := range frame.Requirements {
		descriptions = append(descriptions, requirement.Description)
	}
	joined = strings.Join(descriptions, "\n")
	for _, want := range []string{"AIP_GAMECORE_ADDR", "AIP_HOK_DOCKER_IMAGE", "AIP_HOK_DOCKER_DIGEST"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("bootstrap MeaningFrame lost Host runtime contract %q: %#v", want, frame.Requirements)
		}
	}
}

func TestApplyBootstrapContractSemanticsDoesNotDuplicateRepairedRequirements(t *testing.T) {
	request := "Goal: run a bounded experiment.\n" +
		"AIP bootstrap create paths (exact): experiments/demo.py\n" +
		"AIP bootstrap read paths (exact): README.md\n" +
		"AIP bootstrap verification: python -m unittest discover -s experiments"
	bootstrap, enabled, err := bootstrapExperimentContractFromRequest(request)
	if err != nil || !enabled {
		t.Fatalf("bootstrap parse err=%v enabled=%t", err, enabled)
	}
	brief := bootstrapIdeaBrief(request, []string{"README.md"}, bootstrap)
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	repaired := contract.IdeaBrief{
		ID: brief.ID, RawRequest: request, IntentSummary: brief.IntentSummary,
		Requirements: make([]string, 0, len(frame.Requirements)),
	}
	for _, requirement := range frame.Requirements {
		repaired.Requirements = append(repaired.Requirements, requirement.Description)
	}
	frame = meaningFrameFromBrief(repaired, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	counts := map[string]int{}
	for _, requirement := range frame.Requirements {
		counts[requirement.Description]++
	}
	for description, count := range counts {
		if count != 1 {
			t.Fatalf("bootstrap requirement duplicated after semantic repair: %q count=%d", description, count)
		}
	}
}

func TestBootstrapMeaningFramePreservesUserQuestionPolicyAsRuleAfterRepair(t *testing.T) {
	request := "我不懂技术选择，这些请你自己决定。只有当选择会改变效果、风险、费用或是否能恢复时才问我。一次只问一个问题，并解释为什么要选、各自的好处、缺点、风险和能不能反悔。\n" +
		"AIP bootstrap create paths (exact): experiments/demo.py\n" +
		"AIP bootstrap read paths (exact): README.md\n" +
		"AIP bootstrap verification: python -m unittest discover -s experiments"
	_, enabled, err := bootstrapExperimentContractFromRequest(request)
	if err != nil || !enabled {
		t.Fatalf("bootstrap parse err=%v enabled=%t", err, enabled)
	}
	// Simulate a model semantic repair that accidentally omits the question
	// policy. The raw user request remains authoritative.
	repaired := contract.IdeaBrief{ID: "repaired", RawRequest: request, IntentSummary: "完成实验", Requirements: []string{"完成实验"}}
	frame := meaningFrameFromBrief(repaired, scope.RouteDecision{Kind: scope.RouteProgramming}, false)
	joined := strings.Join(frame.Rules, "\n")
	for _, want := range []string{"才问我", "一次只问一个问题", "能不能反悔"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("bootstrap meaning frame lost user question policy %q after repair: %#v", want, frame.Rules)
		}
	}
}

func TestBootstrapMeaningFrameFreezesExactCreatePathsAndCommands(t *testing.T) {
	request := "Build the bounded experiment.\n" +
		"AIP bootstrap create paths (exact): experiments/demo/__init__.py, experiments/demo/model.py, experiments/demo/run_platform_smoke.py\n" +
		"AIP bootstrap read paths (exact): README.md\n" +
		"AIP bootstrap verification: python -m unittest discover -s experiments/demo -p test_*.py -v\n" +
		"AIP bootstrap smoke verification: python experiments/demo/run_platform_smoke.py"
	bootstrap, enabled, err := bootstrapExperimentContractFromRequest(request)
	if err != nil || !enabled {
		t.Fatalf("bootstrap parse err=%v enabled=%t", err, enabled)
	}
	brief := bootstrapIdeaBrief(request, []string{"README.md"}, bootstrap)
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)

	var descriptions []string
	for _, requirement := range frame.Requirements {
		descriptions = append(descriptions, requirement.Description)
	}
	joined := strings.Join(descriptions, "\n")
	for _, want := range []string{
		"experiments/demo/__init__.py",
		"experiments/demo/model.py",
		"experiments/demo/run_platform_smoke.py",
		"python -m unittest discover -s experiments/demo -p test_*.py -v",
		"python experiments/demo/run_platform_smoke.py",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("bootstrap MeaningFrame did not freeze %q: %#v", want, frame.Requirements)
		}
	}
}

func TestBootstrapMeaningFramePreservesChineseExperimentSemantics(t *testing.T) {
	request := `请从零实现一个受控实验。

用户目标：验证共享结构化记忆、独立即时上下文和动态并行多时间尺度路由能否在平台上真实运行。

1. 严禁读取 D:\private_project；不访问私人文件，也不进行外网写入。
2. 只在 experiments/unified_memory_moe/ 创建代码；保留 39116 和 44024，不读取、不修改、不删除。
3. 必须真正编写代码、运行测试和有界训练 smoke，不得用 mock、预填结果或模型自述冒充成功。
4. L1、L2、L3 和 Critic 共享结构化记忆，但不共享即时上下文。
5. 运行时必须兼容 action mask、截止时间和安全回退。

真实训练是硬性验收：
- 使用 Windows 上现有 D:\WZtrae\gamecore、WSL Ubuntu-20.04、Python 3.8 和当前干净 worktree 中的官方 hok_env。

AIP bootstrap create paths (exact): experiments/unified_memory_moe/model.py
AIP bootstrap read paths (exact): README.md
AIP bootstrap verification: python -m unittest discover -s experiments/unified_memory_moe -p test_*.py -v
AIP bootstrap smoke: python experiments/unified_memory_moe/run_platform_smoke.py`
	bootstrap, enabled, err := bootstrapExperimentContractFromRequest(request)
	if err != nil || !enabled {
		t.Fatalf("bootstrap parse err=%v enabled=%t", err, enabled)
	}
	brief := bootstrapIdeaBrief(request, []string{"README.md"}, bootstrap)
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteProgramming}, false)

	requirements := make([]string, 0, len(frame.Requirements))
	for _, requirement := range frame.Requirements {
		requirements = append(requirements, requirement.Description)
	}
	joinedRequirements := strings.Join(requirements, "\n")
	joinedPrivacy := strings.Join(frame.PrivacyBoundaries, "\n")
	joinedNonGoals := strings.Join(frame.NonGoals, "\n")
	joinedRules := strings.Join(frame.Rules, "\n")

	if !strings.Contains(frame.Goal, "验证共享结构化记忆") {
		t.Fatalf("bootstrap goal lost the user goal: %#v", frame)
	}
	for _, want := range []string{"共享结构化记忆", "action mask", "不得用 mock", "保留 39116 和 44024", "WSL Ubuntu-20.04", "Python 3.8"} {
		if !strings.Contains(joinedRequirements, want) {
			t.Fatalf("bootstrap requirements lost %q: %#v", want, frame.Requirements)
		}
	}
	if !strings.Contains(joinedPrivacy, `D:\private_project`) || !strings.Contains(joinedPrivacy, "外网写入") {
		t.Fatalf("bootstrap privacy boundary was not typed: %#v", frame.PrivacyBoundaries)
	}
	if !strings.Contains(joinedNonGoals, "只在 experiments/unified_memory_moe/") || !strings.Contains(joinedNonGoals, "39116") {
		t.Fatalf("bootstrap non-goals lost the preservation boundary: %#v", frame.NonGoals)
	}
	if !strings.Contains(joinedRules, "不共享即时上下文") || !strings.Contains(frame.AcceptanceMode, "不得用 mock") {
		t.Fatalf("bootstrap rules or acceptance mode were not typed: %#v", frame)
	}
}

func TestBootstrapDeliveryNeverWritesBackToCompatibilitySource(t *testing.T) {
	request := "Goal: bounded experiment\nAIP bootstrap create paths (exact): experiments/demo.py\nAIP bootstrap read paths (exact): README.md\nAIP bootstrap verification: python -m unittest discover -s experiments"
	outcome, err := (&Coordinator{}).awaitDeliveryLegacy(context.Background(), control.AIPRunRequest{RawInput: request, Interactive: true}, nil, nil, aipruntime.Workspace{}, nil, nil)
	if err != nil || outcome.Decision != contract.DeliveryKeep {
		t.Fatalf("bootstrap delivery outcome=%+v err=%v", outcome, err)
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

func TestPostReflectionFailureCannotDowngradeHarnessState(t *testing.T) {
	disposition := decidePostReflectionFailure(contract.StateReady, errors.New("invalid advisory evidence reference"))
	if disposition.State != contract.StateReady || !disposition.Advisory || disposition.Warning == "" {
		t.Fatalf("post-reflection gained success authority: %#v", disposition)
	}
	disposition = decidePostReflectionFailure(contract.StateNeedsHumanReview, errors.New("invalid advisory output"))
	if disposition.State != contract.StateNeedsHumanReview {
		t.Fatalf("post-reflection changed an existing execution failure: %#v", disposition)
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

func TestFileMeaningFrameBuildsOrderedValueAgenda(t *testing.T) {
	brief := fallbackBrief("帮我做一个文件清理和分类工具", nil, nil)
	frame := meaningFrameFromBrief(brief, scope.RouteDecision{Kind: scope.RouteAmbiguousProgramming}, false)
	agenda, err := semantic.BuildDecisionAgenda(frame, 5)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"unknown-visible-outcome", "unknown-boundary", "unknown-privacy", "unknown-reversibility", "unknown-acceptance"}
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

func TestProjectTestProcessDoesNotBecomeUserBehaviorRequirement(t *testing.T) {
	frame := semantic.MeaningFrame{
		RawRequest: "Build a deterministic file advice function using only supplied metadata.",
		Requirements: []semantic.MeaningRequirement{
			{ID: "req-1", Description: "Return deterministic file advice."},
			{ID: "req-2", Description: "Preserve and extend test_file_advisor.py using Python unittest."},
		},
	}
	filtered, technical := separateVerificationProcessRequirements(frame)
	if len(filtered.Requirements) != 1 || filtered.Requirements[0].ID != "req-1" || len(technical) != 1 || technical[0].ID != "req-2" {
		t.Fatalf("verification process was not separated: frame=%#v technical=%#v", filtered, technical)
	}

	frame.RawRequest = "Add unittest coverage for deterministic file advice."
	filtered, technical = separateVerificationProcessRequirements(frame)
	if len(filtered.Requirements) != 2 || len(technical) != 0 {
		t.Fatalf("an explicit user test requirement was removed: frame=%#v technical=%#v", filtered, technical)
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
			route := scope.ClassifyRoute(request)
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
