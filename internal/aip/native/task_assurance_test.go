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
