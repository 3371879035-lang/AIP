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

func TestTaskVectorRefusesModelDowngrade(t *testing.T) {
	vector := TaskVector{Novelty: 2}
	if _, err := vector.ResolveAssurance(AssuranceA1); err == nil {
		t.Fatal("model downgrade below deterministic floor was accepted")
	}
	got, err := vector.ResolveAssurance(AssuranceA4)
	if err != nil {
		t.Fatal(err)
	}
	if got != AssuranceA4 {
		t.Fatalf("resolved assurance = %q", got)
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
