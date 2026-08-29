//go:build aipdev

package aipcli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/native"
	"reasonix/internal/boot"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/tool"
)

type diagnosticAIPFactory struct{}

func (diagnosticAIPFactory) NewAIPController(ctx context.Context, root string, options adapter.ReasonixOptions, role control.AIPRole, policy control.AIPPolicySpec, sink event.Sink) (*control.Controller, error) {
	ctrl, err := boot.Build(ctx, boot.Options{
		Model: options.Model, MaxSteps: native.RoleMaxSteps(role, options.MaxSteps, 0), RequireKey: true, Sink: sink,
		WorkspaceRoot: root, SessionDir: options.SessionDir, AIPRole: role, AutoPricingCurrency: "CNY",
	})
	if err != nil {
		return nil, err
	}
	ctrl.SetAIPPolicy(policy)
	ctrl.EnsureSessionPath()
	return ctrl, nil
}

func (diagnosticAIPFactory) NewAIPExecutionRegistry(context.Context, string, control.AIPPolicySpec) (*tool.Registry, error) {
	return tool.NewRegistry(), nil
}

func (diagnosticAIPFactory) NewAIPParentRegistry(context.Context, string, control.AIPRole, control.AIPPolicySpec) (*tool.Registry, error) {
	return tool.NewRegistry(), nil
}

// diagnosticRuntimePort preserves deterministic legacy fixtures after the
// production Worker stopped creating child Builder sessions. It is compiled
// only with aipdev; production task spans always use the real parent session.
type diagnosticRuntimePort struct {
	factory   adapter.ControllerFactory
	options   adapter.ReasonixOptions
	sessionID string
}

func newDiagnosticRuntimePort(factory adapter.ControllerFactory, model, sessionID string, maxSteps int) control.RuntimePort {
	return &diagnosticRuntimePort{
		factory: factory, sessionID: sessionID,
		options: adapter.ReasonixOptions{Model: model, MaxSteps: maxSteps, SessionDir: sessionID + ".roles"},
	}
}

func (p *diagnosticRuntimePort) SessionID() string { return p.sessionID }

func (p *diagnosticRuntimePort) RunConversation(context.Context, control.ConversationRequest) (control.ConversationResult, error) {
	return control.ConversationResult{}, errors.New("development task runtime does not run top-level conversations")
}

func (p *diagnosticRuntimePort) RunTaskSpan(ctx context.Context, span control.TaskSpan, request control.TaskSpanRequest) (control.TaskSpanResult, error) {
	role := control.AIPRoleAligner
	readOnly := true
	if span == control.TaskSpanExecute {
		role = control.AIPRoleBuilder
		readOnly = false
	} else if span != control.TaskSpanUnderstand && span != control.TaskSpanDeliver {
		return control.TaskSpanResult{}, errors.New("development task runtime received an unknown span")
	}
	sink := &diagnosticTaskSink{}
	ctrl, err := p.factory.NewAIPController(ctx, request.WorkspaceRoot, p.options, role, request.Policy, sink)
	if err != nil {
		return control.TaskSpanResult{}, err
	}
	defer ctrl.Close()
	if readOnly {
		err = ctrl.RunAIPReadOnlyTurn(ctx, request.Prompt)
	} else {
		err = ctrl.RunTurn(ctx, request.Prompt)
	}
	return control.TaskSpanResult{
		SessionID: ctrl.SessionPath(), Response: sink.LastMessage(), Transcript: sink.JSONL(), Cost: contract.Money{Currency: "CNY"},
	}, err
}

type diagnosticTaskSink struct {
	mu     sync.Mutex
	last   string
	events []string
}

func (s *diagnosticTaskSink) Emit(item event.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if item.Kind == event.Message && strings.TrimSpace(item.Text) != "" {
		s.last = item.Text
	}
	payload, _ := json.Marshal(struct {
		Kind   event.Kind `json:"kind"`
		Text   string     `json:"text,omitempty"`
		Source string     `json:"source,omitempty"`
	}{Kind: item.Kind, Text: item.Text, Source: item.Source})
	s.events = append(s.events, string(payload))
}

func (s *diagnosticTaskSink) LastMessage() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

func (s *diagnosticTaskSink) JSONL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.events, "\n")
}
