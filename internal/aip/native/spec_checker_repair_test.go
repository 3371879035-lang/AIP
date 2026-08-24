package native

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/provider"
)

type specRepairProvider struct {
	outputs []string
	calls   int
}

func (p *specRepairProvider) Name() string { return "spec-repair-test" }

func (p *specRepairProvider) Stream(_ context.Context, _ provider.Request) (<-chan provider.Chunk, error) {
	index := p.calls
	p.calls++
	if index >= len(p.outputs) {
		index = len(p.outputs) - 1
	}
	stream := make(chan provider.Chunk, 2)
	stream <- provider.Chunk{Type: provider.ChunkText, Text: p.outputs[index]}
	stream <- provider.Chunk{Type: provider.ChunkDone}
	close(stream)
	return stream, nil
}

func TestSpecCheckerGetsOneConstrainedRepairForInvalidFindingReferences(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.py"), []byte("def parse():\n    pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &specRepairProvider{outputs: []string{
		`{"verdict":"needs_input","findings":[{"id":"finding-1","kind":"omission","summary":"a test might need a technical update","claim_ref":"req-1 annotated","source_ref":"evidence:app.py"}],"evidence_refs":[]}`,
		`{"verdict":"pass","findings":[],"evidence_refs":["source:user-request"]}`,
	}}
	factory := &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	checker := &adapter.ReasonixSpecChecker{Options: adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"),
		Budget: budget, Factory: factory,
	}}
	frame := semantic.NormalizeMeaningFrame(semantic.MeaningFrame{
		ID: "meaning-1", RawRequest: "refactor parse", Goal: "refactor parse",
		Requirements: []semantic.MeaningRequirement{{
			ID: "req-1", Description: "move parse",
			Semantics:  contract.RequirementSemantics{ObservableResult: "parse is moved"},
			SourceRefs: []string{"source:user-request"},
		}},
		EvidenceRefs: []string{"app.py"},
	})
	result, transcript, err := checker.Review(context.Background(), frame, root, []string{"app.py"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Verdict != semantic.SpecCheckPass || backend.calls != 2 {
		t.Fatalf("repair result=%#v calls=%d", result, backend.calls)
	}
	if transcript == "" || budget.Status().Calls != 2 {
		t.Fatalf("repair evidence was not recorded: transcript=%q budget=%#v", transcript, budget.Status())
	}
}

func TestAlignerRepairsGroupedIdeaBriefOnceWithoutChangingUserSemantics(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("official platform notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &specRepairProvider{outputs: []string{
		`{"intent_summary":"build a bounded experiment","requirements":{"boundaries":["create only experiments/new/","keep platform read-only"],"evidence":["use real observations"]},"non_goals":[],"unknowns":[],"evidence_refs":{"path":"README.md"}}`,
		`{"intent_summary":"build a bounded experiment","requirements":["create only experiments/new/","keep platform read-only","use real observations"],"non_goals":[],"unknowns":[],"evidence_refs":["README.md"]}`,
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	candidate, err := adapter.AlignIdeaBrief(context.Background(), "authoritative request", root, []string{"README.md"}, adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"), Budget: budget,
		Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if backend.calls != 2 || budget.Status().Calls != 2 {
		t.Fatalf("grouped format repair calls: provider=%d budget=%d", backend.calls, budget.Status().Calls)
	}
	if len(candidate.Brief.Requirements) != 3 || candidate.Brief.Requirements[0] != "create only experiments/new/" {
		t.Fatalf("repaired brief lost user semantics: %#v", candidate.Brief)
	}
	if candidate.Transcript == "" || candidate.SessionID == "" {
		t.Fatalf("repair receipt missing: %#v", candidate)
	}
}

func TestAlignerCanonicalizesEquivalentApprovedEvidenceWithoutRepair(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("official platform notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &specRepairProvider{outputs: []string{
		`{"intent_summary":"build a bounded experiment","requirements":["create only experiments/new/"],"non_goals":[],"unknowns":[],"evidence_refs":["source:user-request（authoritative task and boundaries）","README.md（official platform notes）"]}`,
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	candidate, err := adapter.AlignIdeaBrief(context.Background(), "authoritative request", root, []string{"README.md"}, adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"), Budget: budget,
		Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if backend.calls != 1 || budget.Status().Calls != 1 {
		t.Fatalf("equivalent evidence label invoked repair: provider=%d budget=%d", backend.calls, budget.Status().Calls)
	}
	want := []string{"README.md", "source:user-request"}
	if !slices.Equal(candidate.Brief.EvidenceRefs, want) {
		t.Fatalf("canonical evidence refs = %#v, want %#v", candidate.Brief.EvidenceRefs, want)
	}
}

func TestAlignerDoesNotRepairEvidenceAuthorityViolation(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("official platform notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &specRepairProvider{outputs: []string{
		`{"intent_summary":"build a bounded experiment","requirements":["create only experiments/new/"],"non_goals":[],"unknowns":[],"evidence_refs":["forbidden.md"]}`,
		`{"intent_summary":"should never be called","requirements":["ignore authority"],"non_goals":[],"unknowns":[],"evidence_refs":["README.md"]}`,
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	_, err := adapter.AlignIdeaBrief(context.Background(), "authoritative request", root, []string{"README.md"}, adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"), Budget: budget,
		Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	})
	if err == nil {
		t.Fatal("evidence authority violation was accepted")
	}
	if backend.calls != 1 || budget.Status().Calls != 1 {
		t.Fatalf("semantic authority failure invoked repair: provider=%d budget=%d", backend.calls, budget.Status().Calls)
	}
}
