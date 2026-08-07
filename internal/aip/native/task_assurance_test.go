package native

import (
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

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
	if level, err := noVerification.MinimumAssurance(); err != nil || level != graph.AssuranceA4 {
		t.Fatalf("missing verification vector = %+v level=%s err=%v", noVerification, level, err)
	}
}

func TestAssessTaskAssuranceRaisesExternalAndIrreversibleRequests(t *testing.T) {
	commands := []aipruntime.CommandSpec{{ID: "test"}}
	external := assessTaskAssurance("请安装一个第三方服务的 MCP 并修改代码", contract.IntentDraft{}, contract.ScopeProposal{WritePaths: []string{"one.go"}}, commands)
	if external.Vector.ExternalDependency != 2 {
		t.Fatalf("external dependency risk = %d, want 2", external.Vector.ExternalDependency)
	}
	if level, err := external.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA3 {
		t.Fatalf("external request level=%s err=%v, want A3", level, err)
	}
	irreversible := assessTaskAssurance("删除旧的私人数据并发布到生产环境", contract.IntentDraft{}, contract.ScopeProposal{WritePaths: []string{"one.go"}}, commands)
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
	if level, err := mechanical.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA0 || mechanical.Vector.Novelty != 0 {
		t.Fatalf("behavior-preserving task = %+v level=%s err=%v, want A0", mechanical, level, err)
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
	if level, err := assessment.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA0 {
		t.Fatalf("source refactor level=%s err=%v, want A0", level, err)
	}
}

func TestAssessTaskAssuranceKeepsDataDeletionAtA4(t *testing.T) {
	commands := []aipruntime.CommandSpec{{ID: "test"}}
	assessment := assessTaskAssurance("Delete customer data from the production database.", contract.IntentDraft{}, contract.ScopeProposal{WritePaths: []string{"cleanup.go"}}, commands)
	if assessment.Vector.IrreversibilityRisk != 2 {
		t.Fatalf("data deletion lost irreversible risk: %+v", assessment)
	}
	if level, err := assessment.Vector.MinimumAssurance(); err != nil || level != graph.AssuranceA4 {
		t.Fatalf("data deletion level=%s err=%v, want A4", level, err)
	}
}
