package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/agent"
	"reasonix/internal/aip/contract"
	"reasonix/internal/event"
)

// parentTaskAgentPort is deliberately a narrow bridge. It shares the parent
// model session with L1 but temporarily replaces its action surface with the
// AIP-owned isolated workspace and policy. The AIP Host, not the parent agent,
// still owns readiness and verification.
type parentTaskAgentPort struct{ controller *Controller }

func (p parentTaskAgentPort) SessionID() string {
	if p.controller == nil {
		return ""
	}
	return p.controller.SessionPath()
}

func (p parentTaskAgentPort) Understand(ctx context.Context, request ParentTaskAgentRequest) (ParentTaskAgentResult, error) {
	return p.run(ctx, request, "aip-l1-understanding")
}

func (p parentTaskAgentPort) Execute(ctx context.Context, request ParentTaskAgentRequest) (ParentTaskAgentResult, error) {
	return p.run(ctx, request, "aip-parent-execution")
}

func (p parentTaskAgentPort) Deliver(ctx context.Context, request ParentTaskAgentRequest) (ParentTaskAgentResult, error) {
	return p.run(ctx, request, "aip-l1-delivery")
}

func (p parentTaskAgentPort) run(ctx context.Context, request ParentTaskAgentRequest, source string) (ParentTaskAgentResult, error) {
	c := p.controller
	if c == nil || c.executor == nil {
		return ParentTaskAgentResult{}, errors.New("parent AIP task agent is unavailable")
	}
	if request.Registry == nil {
		return ParentTaskAgentResult{}, errors.New("parent AIP task agent requires an isolated tool registry")
	}
	if strings.TrimSpace(request.WorkspaceRoot) == "" {
		return ParentTaskAgentResult{}, errors.New("parent AIP task agent requires an isolated workspace")
	}
	if strings.TrimSpace(request.Prompt) == "" {
		return ParentTaskAgentResult{}, errors.New("parent AIP task agent requires an execution prompt")
	}

	// The surrounding native AIP turn is serialized. Do not compose the
	// ordinary Reasonix gate here: its workspace subjects refer to the parent
	// repository, while this call acts in a Host-created isolated workspace.
	// The AIP gate remains mandatory in Ask, Auto, and YOLO modes.
	aipGate := NewAIPPermissionGate(request.WorkspaceRoot, request.Policy)
	capture := &aipExecutionSink{target: c.sink, source: source}
	executor := c.executor
	previousGate := executor.SwapGate(aipGate)
	previousTools := executor.SwapTools(request.Registry)
	previousSink := executor.SwapSink(capture)
	previousDeliveryProfile := executor.SwapDeliveryProfile(false)
	defer executor.SwapDeliveryProfile(previousDeliveryProfile)
	defer executor.SwapSink(previousSink)
	defer executor.SwapTools(previousTools)
	defer executor.SwapGate(previousGate)

	// Follow-up L1 calls share the parent conversation. Only replace the raw user
	// input when this invocation actually carries a new top-level user message.
	callCtx := ctx
	if strings.TrimSpace(request.RawUserInput) != "" {
		callCtx = agent.WithRawUserInput(ctx, request.RawUserInput)
	}
	err := executor.Run(callCtx, request.Prompt)
	result := ParentTaskAgentResult{
		SessionID:  c.SessionPath(),
		Response:   capture.Response(),
		Transcript: capture.Transcript(),
		Cost:       capture.Cost(),
	}
	if err != nil {
		return result, err
	}
	return result, nil
}

type aipExecutionSink struct {
	target     event.Sink
	source     string
	response   string
	transcript bytes.Buffer
	cost       contract.Money
}

type aipExecutionEvent struct {
	Kind   string          `json:"kind"`
	Text   string          `json:"text,omitempty"`
	Detail string          `json:"detail,omitempty"`
	Source string          `json:"source,omitempty"`
	Tool   *event.Tool     `json:"tool,omitempty"`
	Cost   *contract.Money `json:"cost,omitempty"`
	Error  string          `json:"error,omitempty"`
}

func (s *aipExecutionSink) Emit(value event.Event) {
	if s == nil {
		return
	}
	if value.Kind == event.Message && strings.TrimSpace(value.Text) != "" {
		s.response = value.Text
	}
	if value.Kind == event.Usage && value.Usage != nil && value.Pricing != nil {
		next := contract.Money{Amount: value.Pricing.Cost(value.Usage), Currency: strings.TrimSpace(value.Pricing.Symbol())}
		if s.cost.Amount == 0 || strings.EqualFold(s.cost.Currency, next.Currency) {
			s.cost.Amount += next.Amount
			s.cost.Currency = next.Currency
		}
	}
	if s.shouldRecord(value) {
		record := aipExecutionEvent{Kind: fmt.Sprint(value.Kind), Text: value.Text, Detail: value.Detail, Source: s.eventSource()}
		if value.Tool.ID != "" || value.Tool.Name != "" {
			copy := value.Tool
			record.Tool = &copy
		}
		if value.Kind == event.Usage && value.Usage != nil && value.Pricing != nil {
			cost := contract.Money{Amount: value.Pricing.Cost(value.Usage), Currency: strings.TrimSpace(value.Pricing.Symbol())}
			record.Cost = &cost
		}
		if value.Err != nil {
			record.Error = value.Err.Error()
		}
		data, err := json.Marshal(record)
		if err == nil {
			s.transcript.Write(data)
			s.transcript.WriteByte('\n')
		}
	}
	// Execution preserves live tool progress and any unavoidable ordinary
	// approval request, but never streams model reasoning or its raw final
	// answer as a second user-facing response.
	switch value.Kind {
	case event.ToolDispatch, event.ToolProgress, event.ToolResult, event.Usage, event.Notice, event.ApprovalRequest, event.AskRequest:
		if s.target != nil {
			value.Source = s.eventSource()
			s.target.Emit(value)
		}
	}
}

func (s *aipExecutionSink) eventSource() string {
	if s == nil || strings.TrimSpace(s.source) == "" {
		return "aip-parent-execution"
	}
	return s.source
}

func (s *aipExecutionSink) shouldRecord(value event.Event) bool {
	switch value.Kind {
	case event.ToolDispatch, event.ToolProgress, event.ToolResult, event.Usage, event.Notice, event.TurnDone:
		return true
	default:
		return false
	}
}

func (s *aipExecutionSink) Response() string {
	if s == nil {
		return ""
	}
	return s.response
}

func (s *aipExecutionSink) Transcript() string {
	if s == nil {
		return ""
	}
	return s.transcript.String()
}

func (s *aipExecutionSink) Cost() contract.Money {
	if s == nil {
		return contract.Money{}
	}
	return s.cost
}

var _ ParentTaskAgentPort = parentTaskAgentPort{}
