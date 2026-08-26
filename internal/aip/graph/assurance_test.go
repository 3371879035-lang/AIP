package graph

import "testing"

func TestTaskVectorMinimumAssurance(t *testing.T) {
	cases := []struct {
		name string
		in   TaskVector
		want AssuranceLevel
	}{
		{name: "mechanical regression", in: TaskVector{}, want: AssuranceA0},
		{name: "new visible behavior", in: TaskVector{VerificationGap: 1}, want: AssuranceA1},
		{name: "ambiguous cross-file task", in: TaskVector{Ambiguity: 2, Scope: 2}, want: AssuranceA2},
		{name: "novel external capability", in: TaskVector{Novelty: 2, ExternalDependency: 2}, want: AssuranceA3},
		{name: "irreversible work", in: TaskVector{IrreversibilityRisk: 2}, want: AssuranceA4},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.in.MinimumAssurance()
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("MinimumAssurance() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTaskVectorResolvesModelAssuranceWithinHostRiskCeiling(t *testing.T) {
	vector := TaskVector{Novelty: 2}
	if _, err := vector.ResolveAssurance(AssuranceA1); err == nil {
		t.Fatal("model downgrade below deterministic floor was accepted")
	}
	got, err := vector.ResolveAssurance(AssuranceA4)
	if err != nil {
		t.Fatal(err)
	}
	if got != AssuranceA3 {
		t.Fatalf("unproven A4 escalation resolved assurance = %q, want A3", got)
	}
	got, err = (TaskVector{IrreversibilityRisk: 1}).ResolveAssurance(AssuranceA4)
	if err != nil {
		t.Fatal(err)
	}
	if got != AssuranceA4 {
		t.Fatalf("host-observed A4 escalation resolved assurance = %q", got)
	}
}

func TestAtLeastUsesTheDeclaredAssuranceOrder(t *testing.T) {
	if !AtLeast(AssuranceA3, AssuranceA2) || AtLeast(AssuranceA1, AssuranceA2) || AtLeast("unknown", AssuranceA0) {
		t.Fatal("assurance ordering is not closed over known levels")
	}
}

func TestMethodGraphProposalAllowsOnlyBoundedReflectionNodes(t *testing.T) {
	template := GraphTemplate{Version: "aip-graph-v1", Nodes: []NodeTemplate{{
		ID: "inspect", Kind: NodeInspect, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "inspect"},
	}}}
	proposal := MethodGraphProposal{
		Vector:       TaskVector{Novelty: 2},
		Assurance:    AssuranceA3,
		Alternatives: 3,
		Delta: GraphDelta{RequestedBy: RoleAligner, Reason: "compare existing experience", AddNodes: []NodeTemplate{{
			ID: "memory", Kind: NodeMemoryRecall, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "memory-review"},
		}}},
	}
	if _, err := proposal.Apply(template); err != nil {
		t.Fatal(err)
	}

	proposal.Delta.AddNodes[0].Kind = NodeBuilder
	proposal.Delta.AddNodes[0].Role = RoleBuilder
	if _, err := proposal.Apply(template); err == nil {
		t.Fatal("dynamic proposal was allowed to add a builder")
	}
}

func TestApplyMethodProposalInsertsOnlyIntoHostReflectionLane(t *testing.T) {
	template := GraphTemplate{Version: "aip-graph-v1", Nodes: []NodeTemplate{
		{ID: "freeze-task", Kind: NodeFreezeTask, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "task"}},
		{ID: "method-graph", Kind: NodeMethodGraph, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "method"}},
		{ID: "reflection", Kind: NodeMetaCheck, Role: RoleCritic, Contract: PromptContract{Role: RoleCritic, OutputSchema: "reflection"}},
	}, Edges: []Edge{{From: "freeze-task", To: "method-graph"}, {From: "method-graph", To: "reflection"}}}
	instance, err := Start(template, GraphSeed{})
	if err != nil {
		t.Fatal(err)
	}
	instance, err = FreezeTask(instance, FrozenTask{Goal: "g", Requirements: []string{"r"}})
	if err != nil {
		t.Fatal(err)
	}
	proposal := MethodGraphProposal{
		Vector: TaskVector{Novelty: 2}, Assurance: AssuranceA3, Alternatives: 2,
		Delta: GraphDelta{RequestedBy: RoleAligner, Reason: "compare alternatives", AddNodes: []NodeTemplate{{
			ID: "method-alternatives", Kind: NodeAlternative, Role: RoleAligner,
			Contract: PromptContract{Role: RoleAligner, OutputSchema: "alternatives"},
		}}},
	}
	updated, err := ApplyMethodProposal(instance, proposal, "method-graph", "reflection")
	if err != nil {
		t.Fatal(err)
	}
	if updated.TemplateHash == instance.TemplateHash {
		t.Fatal("method graph did not produce a new template identity")
	}
	if updated.FrozenTaskHash != instance.FrozenTaskHash {
		t.Fatal("method graph changed frozen task identity")
	}
	if state := updated.State["method-alternatives"]; state.Status != Pending {
		t.Fatalf("dynamic method node state = %+v, want pending", state)
	}
	want := map[string]bool{"method-graph->method-alternatives": true, "method-alternatives->reflection": true}
	for _, edge := range updated.Template.Edges {
		delete(want, edge.From+"->"+edge.To)
		if edge.From == "method-graph" && edge.To == "reflection" {
			t.Fatal("host reflection lane was not replaced")
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing host-owned insertion edges: %v", want)
	}
}

func TestApplyMethodProposalWithHostVectorKeepsModelRiskVectorAdvisory(t *testing.T) {
	template := GraphTemplate{Version: "aip-graph-v1", Nodes: []NodeTemplate{
		{ID: "freeze-task", Kind: NodeFreezeTask, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "task"}},
		{ID: "method-graph", Kind: NodeMethodGraph, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "method"}},
		{ID: "reflection", Kind: NodeMetaCheck, Role: RoleCritic, Contract: PromptContract{Role: RoleCritic, OutputSchema: "reflection"}},
	}, Edges: []Edge{{From: "freeze-task", To: "method-graph"}, {From: "method-graph", To: "reflection"}}}
	instance, err := Start(template, GraphSeed{})
	if err != nil {
		t.Fatal(err)
	}
	instance, err = FreezeTask(instance, FrozenTask{Goal: "replace a typo", Requirements: []string{"replace teh with the"}})
	if err != nil {
		t.Fatal(err)
	}
	proposal := MethodGraphProposal{
		// This is a model explanation, not a Host-observed fact. The old
		// implementation accidentally used it as the deterministic floor.
		Vector:    TaskVector{VerificationGap: 3},
		Assurance: AssuranceA3,
		Delta: GraphDelta{RequestedBy: RoleAligner, Reason: "extra review", AddNodes: []NodeTemplate{{
			ID: "method-alternatives", Kind: NodeAlternative, Role: RoleAligner,
			Contract: PromptContract{Role: RoleAligner, OutputSchema: "alternatives"},
		}}},
	}
	updated, err := ApplyMethodProposalWithHostVector(instance, proposal, TaskVector{Novelty: 1}, "method-graph", "reflection")
	if err != nil {
		t.Fatalf("host A1 vector should accept an optional A3 method request: %v", err)
	}
	if updated.TemplateHash == instance.TemplateHash {
		t.Fatal("accepted method proposal did not preserve normal graph progression")
	}
}

func TestApplyMethodProposalRejectsModelEdgesAndPostAcceptanceMutation(t *testing.T) {
	template := GraphTemplate{Version: "aip-graph-v1", Nodes: []NodeTemplate{
		{ID: "freeze-task", Kind: NodeFreezeTask, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "task"}},
		{ID: "method-graph", Kind: NodeMethodGraph, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "method"}},
		{ID: "reflection", Kind: NodeMetaCheck, Role: RoleCritic, Contract: PromptContract{Role: RoleCritic, OutputSchema: "reflection"}},
	}, Edges: []Edge{{From: "freeze-task", To: "method-graph"}, {From: "method-graph", To: "reflection"}}}
	instance, err := Start(template, GraphSeed{})
	if err != nil {
		t.Fatal(err)
	}
	instance, err = FreezeTask(instance, FrozenTask{Goal: "g", Requirements: []string{"r"}})
	if err != nil {
		t.Fatal(err)
	}
	proposal := MethodGraphProposal{Vector: TaskVector{}, Assurance: AssuranceA0, Delta: GraphDelta{RequestedBy: RoleAligner, Reason: "bad", AddEdges: []Edge{{From: "method-graph", To: "reflection"}}}}
	if _, err := ApplyMethodProposal(instance, proposal, "method-graph", "reflection"); err == nil {
		t.Fatal("model-provided method edge was accepted")
	}
	instance.AcceptanceFrozen = true
	if _, err := ApplyMethodProposal(instance, MethodGraphProposal{Vector: TaskVector{}, Assurance: AssuranceA0, Delta: GraphDelta{RequestedBy: RoleAligner, Reason: "late"}}, "method-graph", "reflection"); err == nil {
		t.Fatal("method graph changed after acceptance freeze")
	}
}
