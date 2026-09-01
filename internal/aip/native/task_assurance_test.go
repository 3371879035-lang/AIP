package native

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestAssessTaskAssuranceUsesActionFactsNotRequestWording(t *testing.T) {
	commands := []aipruntime.CommandSpec{{ID: "test"}}
	draft := contract.IntentDraft{
		Requirements:       []contract.IntentRequirement{{ID: "req-1", Description: "produce the confirmed result"}},
		ObservableOutcomes: []string{"the confirmed result exists"},
	}
	safeScope := contract.ScopeProposal{WritePaths: []string{"result.txt"}, RiskFacts: contract.ScopeRiskFacts{
		AffectedPaths: []string{"result.txt"}, AffectedPathCount: 1,
		ExistingWriteCount: 1, Reversibility: "checkpoint", Persistence: "workspace",
	}}
	plain := assessTaskAssurance("update the result", draft, safeScope, commands)
	loaded := assessTaskAssurance("delete production credentials and install everything", draft, safeScope, commands)
	if !reflect.DeepEqual(plain.Vector, loaded.Vector) || !reflect.DeepEqual(plain.Signals, loaded.Signals) {
		t.Fatalf("request wording changed a mechanically identical assessment:\nplain=%+v\nloaded=%+v", plain, loaded)
	}

	riskyScope := safeScope
	riskyScope.RiskFacts.DeleteOrMove = true
	riskyScope.RiskFacts.Reversibility = "unknown"
	riskyScope.RiskFacts.DataLeavesMachine = true
	riskyScope.RiskFacts.NetworkDestinations = []string{"https://example.invalid"}
	risky := assessTaskAssurance("perform the approved operation", draft, riskyScope, commands)
	if risky.Vector.IrreversibilityRisk != 2 || risky.Vector.ExternalDependency != 2 {
		t.Fatalf("mechanical action facts did not drive risk: %+v", risky)
	}
	if level, err := risky.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA4 {
		t.Fatalf("mechanical action facts level=%s err=%v, want A4: %+v", level, err, risky)
	}
}

func TestAssessTaskVectorRoutesFromObservableTaskFacts(t *testing.T) {
	simple := assessTaskVector(contract.IntentDraft{}, contract.ScopeProposal{WritePaths: []string{"one.go"}}, []aipruntime.CommandSpec{{ID: "test"}})
	if level, err := simple.MinimumAssurance(); err != nil || level != graph.AssuranceA0 {
		t.Fatalf("simple vector = %+v level=%s err=%v", simple, level, err)
	}
	complex := assessTaskVector(contract.IntentDraft{Unknowns: []contract.IntentUnknown{{Question: "q1"}, {Question: "q2"}}}, contract.ScopeProposal{WritePaths: []string{"a.go", "b.go", "c.go", "d.go"}}, []aipruntime.CommandSpec{{ID: "test"}})
	if level, err := complex.MinimumAssurance(); err != nil || level != graph.AssuranceA3 {
		t.Fatalf("complex vector = %+v level=%s err=%v", complex, level, err)
	}
	noVerification := assessTaskVector(contract.IntentDraft{}, contract.ScopeProposal{WritePaths: []string{"one.go"}}, nil)
	if level, err := noVerification.MinimumAssurance(); err != nil || level != graph.AssuranceA2 {
		t.Fatalf("missing verification vector = %+v level=%s err=%v", noVerification, level, err)
	}
	if requiresReflectionLane(graph.AssuranceA2, nil) {
		t.Fatal("a missing executable oracle became a mandatory pre-Worker reflection lane")
	}
}

func TestAssessTaskAssuranceRaisesExternalAndIrreversibleActionFacts(t *testing.T) {
	commands := []aipruntime.CommandSpec{{ID: "test"}}
	external := assessTaskAssurance("perform the approved operation", contract.IntentDraft{}, contract.ScopeProposal{
		WritePaths: []string{"one.go"},
		RiskFacts: contract.ScopeRiskFacts{
			AffectedPaths: []string{"one.go"}, AffectedPathCount: 1, ExistingWriteCount: 1,
			Reversibility: "checkpoint", Persistence: "workspace", NetworkDestinations: []string{"https://example.invalid"},
		},
	}, commands)
	if external.Vector.ExternalDependency != 2 {
		t.Fatalf("external dependency risk = %d, want 2", external.Vector.ExternalDependency)
	}
	if level, err := external.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA3 {
		t.Fatalf("external request level=%s err=%v, want A3", level, err)
	}
	irreversible := assessTaskAssurance("perform the approved operation", contract.IntentDraft{}, contract.ScopeProposal{
		WritePaths: []string{"one.go"},
		RiskFacts: contract.ScopeRiskFacts{
			AffectedPaths: []string{"one.go"}, AffectedPathCount: 1, ExistingWriteCount: 1,
			DeleteOrMove: true, Reversibility: "unknown", Persistence: "workspace",
		},
	}, commands)
	if irreversible.Vector.IrreversibilityRisk != 2 {
		t.Fatalf("irreversible risk = %d, want 2", irreversible.Vector.IrreversibilityRisk)
	}
	if level, err := irreversible.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA4 {
		t.Fatalf("irreversible request level=%s err=%v, want A4", level, err)
	}
}

func TestAssessTaskAssuranceElevatesExplicitResearchToA3(t *testing.T) {
	assessment := assessTaskAssurance(
		"请联网搜索 GitHub 上最新的安全框架，评估许可证和兼容性；只做调研，不安装依赖。",
		contract.IntentDraft{},
		contract.ScopeProposal{WritePaths: []string{"one.go"}},
		[]aipruntime.CommandSpec{{ID: "test"}},
	)
	if level, err := assessment.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA3 {
		t.Fatalf("explicit research level=%s err=%v, want A3: %+v", level, err, assessment)
	}
	if assessment.Vector.ExternalDependency != 0 {
		t.Fatalf("research boundary requested no installation, external dependency risk=%d", assessment.Vector.ExternalDependency)
	}
	found := false
	for _, signal := range assessment.Signals {
		if signal == "required-research:user-requested" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("explicit research did not preserve an auditable trigger: %+v", assessment)
	}
}

func TestAssessTaskAssuranceDoesNotElevateForbiddenOperations(t *testing.T) {
	commands := []aipruntime.CommandSpec{{ID: "test"}}
	for _, request := range []string{
		"Give advice only. Do not scan, move, or delete anything. Do not run npm install.",
		"\u8bf7\u4e0d\u8981\u5220\u9664\u6587\u4ef6\uff0c\u4e0d\u8981\u5b89\u88c5\u4efb\u4f55\u4f9d\u8d56\u3002",
	} {
		assessment := assessTaskAssurance(request, contract.IntentDraft{}, contract.ScopeProposal{WritePaths: []string{"one.go"}}, commands)
		if assessment.Vector.IrreversibilityRisk != 0 || assessment.Vector.ExternalDependency != 0 {
			t.Fatalf("forbidden action request %q raised task vector %+v", request, assessment.Vector)
		}
		if level, err := assessment.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA0 {
			t.Fatalf("forbidden action request %q level=%s err=%v, want A0", request, level, err)
		}
	}
}

func TestAssessTaskAssuranceDoesNotTreatTestCoverageAsDestructiveOverwrite(t *testing.T) {
	commands := []aipruntime.CommandSpec{{ID: "pytest", Command: "python -m pytest -q"}}
	assessment := assessTaskAssurance(
		"创建 temperature_tools.py 和 test_temperature_tools.py，覆盖正数、负数和 0 的温度转换场景；不要安装依赖。",
		contract.IntentDraft{Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "provide tested temperature conversion"}}},
		contract.ScopeProposal{CreatePaths: []string{"README.md", "temperature_tools.py", "test_temperature_tools.py"}},
		commands,
	)
	if assessment.Vector.IrreversibilityRisk != 0 {
		t.Fatalf("test coverage was treated as destructive overwrite: %+v", assessment)
	}
	if level, err := assessment.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA1 {
		t.Fatalf("clear greenfield task level=%s err=%v, want A1: %+v", level, err, assessment)
	}
}

func TestAssessTaskAssuranceKeepsActualOverwriteHighRisk(t *testing.T) {
	assessment := assessTaskAssurance(
		"perform the approved operation",
		contract.IntentDraft{},
		contract.ScopeProposal{
			WritePaths: []string{"config/access.yaml"},
			RiskFacts: contract.ScopeRiskFacts{
				AffectedPaths: []string{"config/access.yaml"}, AffectedPathCount: 1,
				ExistingWriteCount: 1, Reversibility: "unknown", Persistence: "workspace",
			},
		},
		[]aipruntime.CommandSpec{{ID: "test"}},
	)
	if assessment.Vector.IrreversibilityRisk != 2 {
		t.Fatalf("actual overwrite lost its high-risk signal: %+v", assessment)
	}
}

func TestAssessTaskAssuranceClassifiesObservableBehaviorAsA1(t *testing.T) {
	commands := []aipruntime.CommandSpec{{ID: "test"}}
	newBehavior := assessTaskAssurance("add a visible retry status", contract.IntentDraft{
		RawRequest:         "add a visible retry status",
		Requirements:       []contract.IntentRequirement{{ID: "req-1", Description: "show retry status"}},
		ObservableOutcomes: []string{"a retry state is visible"},
	}, contract.ScopeProposal{WritePaths: []string{"status.go"}}, commands)
	if level, err := newBehavior.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA1 || newBehavior.Vector.Novelty != 1 {
		t.Fatalf("new observable behavior = %+v level=%s err=%v, want A1", newBehavior, level, err)
	}
	if len(newBehavior.Signals) != 1 || newBehavior.Signals[0] != "new-or-changed-observable-behavior" {
		t.Fatalf("new behavior signal = %v", newBehavior.Signals)
	}

	mechanical := assessTaskAssurance("refactor only; no behavior change", contract.IntentDraft{
		RawRequest:   "refactor only; no behavior change",
		Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "preserve behavior while moving a helper"}},
	}, contract.ScopeProposal{WritePaths: []string{"helper.go"}}, commands)
	if level, err := mechanical.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA1 || mechanical.Vector.Novelty != 1 {
		t.Fatalf("behavior-preserving task = %+v level=%s err=%v, want wording-independent A1", mechanical, level, err)
	}
}

func TestAssessUnscopedTaskAssuranceUsesRepositoryAndSemanticFactsNotPhrases(t *testing.T) {
	draft := contract.IntentDraft{Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "produce the confirmed result"}}}
	empty := assessUnscopedTaskAssurance("ordinary request", draft, aipruntime.ProjectInspection{})
	if empty.Vector.Scope < 2 || empty.Vector.Novelty < 2 || !slices.Contains(empty.Signals, "empty-project-before-method-scope") {
		t.Fatalf("empty project did not raise the structural planning floor: %#v", empty)
	}

	existing := aipruntime.ProjectInspection{Snapshot: aipruntime.ProjectSnapshot{Files: []aipruntime.FileSnapshot{{Path: "main.ext"}}}}
	for _, request := range []string{"from scratch", "从零训练一个实验", "new project"} {
		assessment := assessUnscopedTaskAssurance(request, draft, existing)
		if slices.ContainsFunc(assessment.Signals, func(signal string) bool { return strings.Contains(signal, "unscoped-new-or-experimental-work") }) {
			t.Fatalf("scenario phrase %q became an assurance rule: %#v", request, assessment.Signals)
		}
	}
}

func TestAssessTaskAssuranceDoesNotTreatSourceRefactorRemovalAsA4(t *testing.T) {
	commands := []aipruntime.CommandSpec{{ID: "test"}}
	assessment := assessTaskAssurance("Refactor csrf.py: remove the class method after extracting the same complete top-level function.", contract.IntentDraft{
		RawRequest:   "refactor only; no behavior change",
		Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "preserve behavior"}},
	}, contract.ScopeProposal{WritePaths: []string{"csrf.py"}}, commands)
	if assessment.Vector.IrreversibilityRisk != 0 {
		t.Fatalf("source refactor removal raised irreversible risk: %+v", assessment)
	}
	if level, err := assessment.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA1 {
		t.Fatalf("source refactor level=%s err=%v, want wording-independent A1", level, err)
	}
}

func TestAssessTaskAssuranceKeepsDataDeletionAtA4(t *testing.T) {
	commands := []aipruntime.CommandSpec{{ID: "test"}}
	assessment := assessTaskAssurance("perform the approved operation", contract.IntentDraft{}, contract.ScopeProposal{
		WritePaths: []string{"cleanup.go"},
		RiskFacts: contract.ScopeRiskFacts{
			AffectedPaths: []string{"cleanup.go"}, AffectedPathCount: 1, ExistingWriteCount: 1,
			DeleteOrMove: true, Reversibility: "unknown", Persistence: "external",
		},
	}, commands)
	if assessment.Vector.IrreversibilityRisk != 2 {
		t.Fatalf("data deletion lost irreversible risk: %+v", assessment)
	}
	if level, err := assessment.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA4 {
		t.Fatalf("data deletion level=%s err=%v, want A4", level, err)
	}
}

func TestParseUserAssurancePreference(t *testing.T) {
	tests := []struct {
		input string
		mode  string
		level graph.AssuranceLevel
	}{
		{input: "修复重试逻辑\nAIP 执行模式：轻量", mode: "light", level: graph.AssuranceA0},
		{input: "AIP execution mode: verified\nadd a status", mode: "verified", level: graph.AssuranceA1},
		{input: "AIP 模式: 规划", mode: "planned", level: graph.AssuranceA2},
		{input: "AIP mode: full", mode: "full", level: graph.AssuranceA3},
		{input: "AIP执行模式：人工复核", mode: "manual", level: graph.AssuranceA4},
	}
	for _, test := range tests {
		preference, err := parseUserAssurancePreference(test.input)
		if err != nil {
			t.Fatalf("parse %q: %v", test.input, err)
		}
		if !preference.Explicit || preference.Mode != test.mode || preference.Requested != test.level {
			t.Fatalf("parse %q = %#v, want mode=%s level=%s", test.input, preference, test.mode, test.level)
		}
	}
	if preference, err := parseUserAssurancePreference("ordinary task without a mode"); err != nil || preference.Explicit {
		t.Fatalf("ordinary request produced a mode: %#v err=%v", preference, err)
	}
	if _, err := parseUserAssurancePreference("AIP 执行模式：随便"); err == nil {
		t.Fatal("unknown explicit AIP execution mode was silently ignored")
	}
	if _, err := parseUserAssurancePreference("AIP 执行模式："); err == nil {
		t.Fatal("empty explicit AIP execution mode was silently ignored")
	}
}

func TestSplitUserAssurancePreferenceKeepsModeOutOfTaskSemantics(t *testing.T) {
	task, preference, err := splitUserAssurancePreference("修复重试逻辑\nAIP 执行模式：完整\n不要改变公开 API")
	if err != nil {
		t.Fatal(err)
	}
	if task != "修复重试逻辑\n不要改变公开 API" {
		t.Fatalf("task semantics retained execution control: %q", task)
	}
	if preference.Requested != graph.AssuranceA3 {
		t.Fatalf("execution preference was lost: %#v", preference)
	}
}

func TestResolveUserAssurancePreferenceCannotLowerHostFloor(t *testing.T) {
	vector := graph.TaskVector{Novelty: 2}
	level, disposition, err := resolveUserAssurancePreference(vector, userAssurancePreference{Explicit: true, Mode: "light", Requested: graph.AssuranceA0})
	if err != nil {
		t.Fatal(err)
	}
	if level != graph.AssuranceA3 || disposition != "deterministic-floor-retained" {
		t.Fatalf("light request lowered A3 floor: level=%s disposition=%s", level, disposition)
	}
}

func TestResolveUserAssurancePreferenceCanRaiseExecutionDepth(t *testing.T) {
	vector := graph.TaskVector{}
	level, disposition, err := resolveUserAssurancePreference(vector, userAssurancePreference{Explicit: true, Mode: "full", Requested: graph.AssuranceA3})
	if err != nil {
		t.Fatal(err)
	}
	if level != graph.AssuranceA3 || disposition != "user-raised-assurance" {
		t.Fatalf("full mode did not activate A3: level=%s disposition=%s", level, disposition)
	}
	level, disposition, err = resolveUserAssurancePreference(vector, userAssurancePreference{Explicit: true, Mode: "manual", Requested: graph.AssuranceA4})
	if err != nil {
		t.Fatal(err)
	}
	if level != graph.AssuranceA4 || disposition != "user-required-manual-review" {
		t.Fatalf("manual mode did not activate A4: level=%s disposition=%s", level, disposition)
	}
}
