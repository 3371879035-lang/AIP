package adapter

import (
	"context"
	"errors"
	"strings"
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
	request control.TaskSpanRequest
	span    control.TaskSpan
}

func (p *parentExecutionPort) SessionID() string { return "parent-session" }

func (p *parentExecutionPort) RunConversation(context.Context, control.ConversationRequest) (control.ConversationResult, error) {
	return control.ConversationResult{}, errors.New("execution adapter test must not run a conversation turn")
}

func (p *parentExecutionPort) RunTaskSpan(_ context.Context, span control.TaskSpan, request control.TaskSpanRequest) (control.TaskSpanResult, error) {
	p.calls++
	p.request = request
	p.span = span
	return control.TaskSpanResult{SessionID: "parent-session", Response: "implemented", Transcript: `{"kind":"tool_result"}`}, nil
}

func TestReasonixWorkerUsesTaskRuntimeInsteadOfChildBuilder(t *testing.T) {
	factory := &parentExecutionFactory{registry: tool.NewRegistry()}
	parent := &parentExecutionPort{}
	worker := &ReasonixWorker{Options: ReasonixOptions{Factory: factory, Runtime: parent}}
	result, err := worker.Execute(context.Background(), aipruntime.WorkerRequest{
		Program: contract.Program{Capabilities: []contract.Capability{{
			ID: "write", ReadPaths: []string{"app.go"}, WritePaths: []string{"app.go"},
		}}},
		WorkspaceRoot:      t.TempDir(),
		Attempt:            2,
		DynamicExecutables: []string{"custom-runtime"},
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
	if parent.span != control.TaskSpanExecute || parent.request.Registry != factory.registry || !parent.request.Policy.AllowDynamicCommands {
		t.Fatalf("task runtime request lost span, isolated registry, or policy: %+v", parent.request)
	}
	if len(parent.request.Policy.DynamicExecutables) != 1 || parent.request.Policy.DynamicExecutables[0] != "custom-runtime" {
		t.Fatalf("task runtime request lost selected executable facts: %+v", parent.request.Policy)
	}
}

func TestReasonixWorkerRejectsMissingParentRuntimeBeforeControllerBuild(t *testing.T) {
	factory := &parentExecutionFactory{registry: tool.NewRegistry()}
	worker := &ReasonixWorker{Options: ReasonixOptions{Factory: factory}}
	_, err := worker.Execute(context.Background(), aipruntime.WorkerRequest{
		Program: contract.Program{Capabilities: []contract.Capability{{
			ID: "write", ReadPaths: []string{"app.go"}, WritePaths: []string{"app.go"},
		}}},
		WorkspaceRoot: t.TempDir(),
		Attempt:       1,
	})
	if err == nil || !strings.Contains(err.Error(), "parent task runtime is required") {
		t.Fatalf("missing parent runtime error = %v", err)
	}
	if factory.controllerCalls != 0 {
		t.Fatalf("missing parent runtime created %d child controller(s)", factory.controllerCalls)
	}
}

type parentL1Port struct {
	understandCalls int
	deliverCalls    int
	lastRequest     control.TaskSpanRequest
}

func (p *parentL1Port) SessionID() string { return "parent-l1-session" }

func (p *parentL1Port) RunConversation(context.Context, control.ConversationRequest) (control.ConversationResult, error) {
	return control.ConversationResult{}, errors.New("L1 adapter test must not run a conversation turn")
}

func (p *parentL1Port) RunTaskSpan(_ context.Context, span control.TaskSpan, request control.TaskSpanRequest) (control.TaskSpanResult, error) {
	p.lastRequest = request
	switch span {
	case control.TaskSpanUnderstand:
		p.understandCalls++
		return control.TaskSpanResult{
			SessionID:  "parent-l1-session",
			Response:   `{"intent_summary":"fix parser","requirements":["preserve suffix support"],"non_goals":[],"unknowns":[],"evidence_refs":["source:user-request"]}`,
			Transcript: `{"kind":"message"}`,
		}, nil
	case control.TaskSpanDeliver:
		p.deliverCalls++
		return control.TaskSpanResult{SessionID: "parent-l1-session", Response: `{"summary":"delivery"}`, Transcript: `{"kind":"message"}`}, nil
	default:
		return control.TaskSpanResult{}, errors.New("L1 must not execute implementation work")
	}
}

func TestParentL1DeliveryUsesParentSessionAndReadOnlyProjection(t *testing.T) {
	factory := &parentExecutionFactory{registry: tool.NewRegistry()}
	parent := &parentL1Port{}
	result, err := (ReasonixOptions{Factory: factory, Runtime: parent}).parentL1Result(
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
		Factory: factory, Runtime: parent,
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
