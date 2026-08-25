package adapter

import (
	"context"
	"errors"
	"testing"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/tool"
)

type parentExecutionFactory struct {
	registry        *tool.Registry
	controllerCalls int
}

func (f *parentExecutionFactory) NewAIPController(context.Context, string, ReasonixOptions, control.AIPRole, control.AIPPolicySpec, event.Sink) (*control.Controller, error) {
	f.controllerCalls++
	return nil, errors.New("child controller must not be created for parent execution")
}

func (f *parentExecutionFactory) NewAIPExecutionRegistry(context.Context, string, control.AIPPolicySpec) (*tool.Registry, error) {
	return f.registry, nil
}

func (f *parentExecutionFactory) NewAIPParentRegistry(context.Context, string, control.AIPRole, control.AIPPolicySpec) (*tool.Registry, error) {
	return f.registry, nil
}

type parentExecutionPort struct {
	calls   int
	request control.ParentTaskAgentRequest
}

func (p *parentExecutionPort) SessionID() string { return "parent-session" }

func (p *parentExecutionPort) Understand(ctx context.Context, request control.ParentTaskAgentRequest) (control.ParentTaskAgentResult, error) {
	return p.Execute(ctx, request)
}

func (p *parentExecutionPort) Execute(_ context.Context, request control.ParentTaskAgentRequest) (control.ParentTaskAgentResult, error) {
	p.calls++
	p.request = request
	return control.ParentTaskAgentResult{SessionID: "parent-session", Response: "implemented", Transcript: `{"kind":"tool_result"}`}, nil
}

func (p *parentExecutionPort) Deliver(ctx context.Context, request control.ParentTaskAgentRequest) (control.ParentTaskAgentResult, error) {
	return p.Execute(ctx, request)
}

func TestReasonixWorkerUsesParentTaskAgentInsteadOfChildBuilder(t *testing.T) {
	factory := &parentExecutionFactory{registry: tool.NewRegistry()}
	parent := &parentExecutionPort{}
	worker := &ReasonixWorker{Options: ReasonixOptions{Factory: factory, ParentTaskAgent: parent}}
	result, err := worker.Execute(context.Background(), aipruntime.WorkerRequest{
		Program: contract.Program{Capabilities: []contract.Capability{{
			ID: "write", ReadPaths: []string{"app.go"}, WritePaths: []string{"app.go"},
		}}},
		WorkspaceRoot: t.TempDir(),
		Attempt:       2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if parent.calls != 1 || factory.controllerCalls != 0 {
		t.Fatalf("parent calls=%d child controller calls=%d", parent.calls, factory.controllerCalls)
	}
	if result.SessionID != "parent-session" || result.CallID != "parent-agent-attempt-2" || result.Text != "implemented" {
		t.Fatalf("worker result = %+v", result)
	}
	if parent.request.Registry != factory.registry || !parent.request.Policy.AllowDynamicCommands {
		t.Fatalf("parent execution request lost isolated registry or policy: %+v", parent.request)
	}
}

type parentL1Port struct {
	understandCalls int
	deliverCalls    int
	lastRequest     control.ParentTaskAgentRequest
}

func (p *parentL1Port) SessionID() string { return "parent-l1-session" }

func (p *parentL1Port) Understand(_ context.Context, request control.ParentTaskAgentRequest) (control.ParentTaskAgentResult, error) {
	p.understandCalls++
	p.lastRequest = request
	return control.ParentTaskAgentResult{
		SessionID:  "parent-l1-session",
		Response:   `{"intent_summary":"fix parser","requirements":["preserve suffix support"],"non_goals":[],"unknowns":[],"evidence_refs":["source:user-request"]}`,
		Transcript: `{"kind":"message"}`,
	}, nil
}

func (p *parentL1Port) Execute(context.Context, control.ParentTaskAgentRequest) (control.ParentTaskAgentResult, error) {
	return control.ParentTaskAgentResult{}, errors.New("L1 alignment must not call execution")
}

func (p *parentL1Port) Deliver(_ context.Context, request control.ParentTaskAgentRequest) (control.ParentTaskAgentResult, error) {
	p.deliverCalls++
	p.lastRequest = request
	return control.ParentTaskAgentResult{SessionID: "parent-l1-session", Response: `{"summary":"delivery"}`, Transcript: `{"kind":"message"}`}, nil
}

func TestParentL1DeliveryUsesParentSessionAndReadOnlyProjection(t *testing.T) {
	factory := &parentExecutionFactory{registry: tool.NewRegistry()}
	parent := &parentL1Port{}
	result, err := (ReasonixOptions{Factory: factory, ParentTaskAgent: parent}).parentL1Result(
		context.Background(), t.TempDir(), "l1-delivery", "summarize verified evidence", "README.md",
	)
	if err != nil {
		t.Fatal(err)
	}
	if parent.deliverCalls != 1 || parent.understandCalls != 0 || factory.controllerCalls != 0 {
		t.Fatalf("delivery calls=%d understand calls=%d child controller calls=%d", parent.deliverCalls, parent.understandCalls, factory.controllerCalls)
	}
	if result.SessionID != "parent-l1-session" || result.Output != `{"summary":"delivery"}` {
		t.Fatalf("parent L1 delivery result = %+v", result)
	}
	if !parent.lastRequest.Policy.ReadOnly || parent.lastRequest.Registry != factory.registry {
		t.Fatalf("parent L1 delivery escaped its read-only projection: %+v", parent.lastRequest)
	}
}

func TestAlignIdeaBriefUsesParentL1Session(t *testing.T) {
	factory := &parentExecutionFactory{registry: tool.NewRegistry()}
	parent := &parentL1Port{}
	candidate, err := AlignIdeaBrief(context.Background(), "fix parser", t.TempDir(), nil, ReasonixOptions{
		Factory: factory, ParentTaskAgent: parent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if parent.understandCalls != 1 || factory.controllerCalls != 0 {
		t.Fatalf("understand calls=%d child controller calls=%d", parent.understandCalls, factory.controllerCalls)
	}
	if candidate.SessionID != "parent-l1-session" || candidate.Brief.IntentSummary != "fix parser" {
		t.Fatalf("alignment candidate = %+v", candidate)
	}
	if parent.lastRequest.Policy.ReadOnly != true || parent.lastRequest.Registry != factory.registry {
		t.Fatalf("parent L1 request lost isolated read-only context: %+v", parent.lastRequest)
	}
}
