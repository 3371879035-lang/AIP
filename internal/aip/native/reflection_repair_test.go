package native

import (
	"context"
	"strings"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/reflection"
	"reasonix/internal/provider"
)

type reflectionRepairProvider struct {
	outputs  []string
	requests []provider.Request
}

func (p *reflectionRepairProvider) Name() string { return "reflection-repair-test" }

func (p *reflectionRepairProvider) Stream(_ context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	p.requests = append(p.requests, request)
	index := len(p.requests) - 1
	if index >= len(p.outputs) {
		index = len(p.outputs) - 1
	}
	stream := make(chan provider.Chunk, 2)
	stream <- provider.Chunk{Type: provider.ChunkText, Text: p.outputs[index]}
	stream <- provider.Chunk{Type: provider.ChunkDone}
	close(stream)
	return stream, nil
}

func TestReflectorGetsOneSchemaOnlyRepair(t *testing.T) {
	backend := &reflectionRepairProvider{outputs: []string{
		`{"feasibility":"achievable","decisions":[{"topic":"schema"}]}`,
		validPreReflectionJSON(),
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	reflector := &adapter.ReasonixReflector{Options: adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: t.TempDir(), Budget: budget,
		Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	}}

	result, err := reflector.PreReflect(context.Background(), "implement the bounded parser change", t.TempDir(), nil, reflection.ResearchTrigger{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Report.Feasibility) != 1 || len(backend.requests) != 2 || budget.Status().Calls != 2 {
		t.Fatalf("repair result=%#v requests=%d budget=%#v", result.Report, len(backend.requests), budget.Status())
	}
	repairPrompt := backend.requests[1].Messages[len(backend.requests[1].Messages)-1].Content
	for _, required := range []string{"format repair", "Do not call tools", "Do not research", "Do not add", `"feasibility"`} {
		if !strings.Contains(repairPrompt, required) {
			t.Fatalf("reflection repair prompt missing %q: %s", required, repairPrompt)
		}
	}
	for _, tool := range backend.requests[1].Tools {
		if tool.Name == "web_search" || tool.Name == "web_fetch" {
			t.Fatalf("reflection format repair received network tool %q", tool.Name)
		}
	}
	manifest := budget.CallManifest()
	if len(manifest.Calls) != 2 || manifest.Calls[1].Role != "pre-reflector-format-repair" || !manifest.Calls[1].OutputRecorded {
		t.Fatalf("repair call was not audited: %#v", manifest)
	}
}

func TestReflectorRepairsSemanticallyIncompleteReportOnce(t *testing.T) {
	backend := &reflectionRepairProvider{outputs: []string{
		`{
  "feasibility":[{"category":"direct","claim":"bounded change","basis":"project evidence"}],
  "decisions":[{"id":"d1","choice":"reuse the existing parser","why":"the project already trusts it","basis":["project:index"],"benefits":["small diff"],"drawbacks":["keeps parser limits"],"risks":[],"mitigations":["boundary tests"],"reversibility":"revert patch","can_do":["bounded fix"],"cannot_do":["guarantee external data"],"unknowns":[]}],
  "research":[],
  "research_skip_reason":"controlled local change with no unstable external fact",
  "forecast":{"capability_key":"repository-change","low":0.6,"high":0.8,"basis":["project evidence"],"assumptions":["tests available"],"failure_factors":["hidden edge"]},
  "implemented":[],"not_implemented":[],"residual_risks":[],"manual_checks":[],"evidence_refs":[]
}`,
		validPreReflectionJSON(),
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	reflector := &adapter.ReasonixReflector{Options: adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: t.TempDir(), Budget: budget,
		Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	}}

	result, err := reflector.PreReflect(context.Background(), "implement the bounded parser change", t.TempDir(), nil, reflection.ResearchTrigger{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Report.Decisions) != 1 || len(backend.requests) != 2 || budget.Status().Calls != 2 {
		t.Fatalf("semantic repair result=%#v requests=%d budget=%#v", result.Report, len(backend.requests), budget.Status())
	}
	repairPrompt := backend.requests[1].Messages[len(backend.requests[1].Messages)-1].Content
	if !strings.Contains(repairPrompt, "must record a risk or an unknown") {
		t.Fatalf("semantic validation error was not supplied to repair: %s", repairPrompt)
	}
}

func TestReflectorStopsAfterOneInvalidRepair(t *testing.T) {
	backend := &reflectionRepairProvider{outputs: []string{
		`{"feasibility":"achievable"}`,
		`{"feasibility":"still-invalid"}`,
		validPreReflectionJSON(),
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 5)
	reflector := &adapter.ReasonixReflector{Options: adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: t.TempDir(), Budget: budget,
		Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	}}

	_, err := reflector.PreReflect(context.Background(), "implement the bounded parser change", t.TempDir(), nil, reflection.ResearchTrigger{})
	if err == nil || !strings.Contains(err.Error(), "remained invalid") {
		t.Fatalf("second invalid reflection output did not fail closed: %v", err)
	}
	if len(backend.requests) != 2 || budget.Status().Calls != 2 {
		t.Fatalf("reflector retried beyond the single repair: requests=%d budget=%#v", len(backend.requests), budget.Status())
	}
}

func validPreReflectionJSON() string {
	return `{
  "feasibility":[{"category":"direct","claim":"bounded change","basis":"project evidence"}],
  "decisions":[{"id":"d1","choice":"reuse the existing parser","why":"the project already trusts it","basis":["project:index"],"benefits":["small diff"],"drawbacks":["keeps parser limits"],"risks":["edge mismatch"],"mitigations":["boundary tests"],"reversibility":"revert patch","can_do":["bounded fix"],"cannot_do":["guarantee external data"],"unknowns":["production inputs"]}],
  "research":[],
  "research_skip_reason":"controlled local change with no unstable external fact",
  "forecast":{"capability_key":"repository-change","model":"ignored","low":0.6,"high":0.8,"basis":["project evidence"],"assumptions":["tests available"],"failure_factors":["hidden edge"]},
  "implemented":[],"not_implemented":[],"residual_risks":[],"manual_checks":[],"evidence_refs":[]
}`
}
