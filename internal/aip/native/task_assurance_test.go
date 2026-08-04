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
