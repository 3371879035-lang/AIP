package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strings"
	"sync"

	"reasonix/internal/agent"
	"reasonix/internal/aip/contract"
	"reasonix/internal/event"
	"reasonix/internal/jobs"
)

// controllerRuntimePort is the narrow model-runtime bridge for one AIP task.
// It shares the parent session with the user-facing conversation, but receives
// an AIP-owned workspace, tool registry and policy for every bounded span. The
// AIP Host, not the model runtime, owns readiness and verification.
type controllerRuntimePort struct{ controller *Controller }

func (p controllerRuntimePort) SessionID() string {
	if p.controller == nil {
		return ""
	}
	return p.controller.SessionPath()
}

const aipConversationPolicy = `<aip-turn-policy>
You are the AIP parent conversation. Stay read-only during this phase.
- Answer normally when the user wants information or discussion.
- Use available read-only tools when inspecting evidence would improve the answer.
- Call aip_save_interaction_preference when the user explicitly states a stable project preference about future questions or result presentation. A current-turn style request should be honored without saving it.
- Call aip_enter_task when the work needs cross-step execution, durable progress, risk governance, or verifiable delivery and the requested outcome is sufficiently clear to begin AIP authority and acceptance checks. A sustained read-only audit or analysis may require a Run; a normal answer or brief exploration does not.
- If a value, scope, authority, prerequisite, or acceptance decision is genuinely unresolved, ask one useful question instead of entering the task.
- The admission request describes WHAT and observable outcomes only. Report state_change_required independently from the need for a Run. Do not prescribe a programming language, algorithm, framework, file list, command list, or claim completion.
</aip-turn-policy>`

func (p controllerRuntimePort) RunConversation(ctx context.Context, request ConversationRequest) (result ConversationResult, runErr error) {
	c := p.controller
	if c == nil || c.executor == nil {
		return result, errors.New("AIP parent conversation runtime is unavailable")
	}
	if strings.TrimSpace(request.Prompt) == "" {
		return result, errors.New("AIP parent conversation requires a prompt")
	}
	root := strings.TrimSpace(request.WorkspaceRoot)
	if root == "" {
		root = c.workspaceRoot
	}
	admission := &aipTaskAdmissionTool{rawRequest: request.RawUserInput}
	preference := &aipInteractionPreferenceTool{save: c.saveInteractionPreference}
	registry := agent.ReadOnlySubagentToolRegistry(c.mcp.reg, nil)
	// The generic read-only subagent profile excludes interactive workflow
	// tools. AIP's parent is user-facing, so restore only ask under the stricter
	// one-question adapter below.
	registry.Add(agent.NewAskTool())
	registry.Add(admission)
	registry.Add(preference)
	authority := contract.NormalizeAuthorityEnvelope(request.Authority)
	gate := NewAIPPermissionGate(root, AIPPolicySpec{
		Authority: authority, ReadRoots: authority.ReadRoots, DeniedRoots: authority.DeniedRoots,
		ReadOnly:           true,
		AllowResearch:      contract.HasAuthorityCapability(authority.Capabilities, contract.AuthoritySendNetwork),
		AllowUserQuestions: true,
	})
	capture := &aipConversationSink{target: c.sink}
	executor := c.executor.NewTaskSpanAgent(registry, gate, capture, false)
	if executor == nil {
		return result, errors.New("AIP parent conversation could not create a read-only model surface")
	}
	executor.SetAsker(&aipSingleQuestionAsker{target: c})
	executor.SetPlanMode(request.PlanMode)

	raw := request.RawUserInput
	c.maybeSessionStart(ctx)
	c.EnsureSessionPath()
	parentSession := c.parentSessionID()
	ctx = agent.WithParentSession(ctx, parentSession)
	ctx = jobs.WithSession(ctx, parentSession)
	ctx = agent.WithUserImages(ctx, c.inputImages(raw))
	ctx = agent.WithRawUserInput(ctx, raw)
	startMessages := c.messageCount()
	defer c.snapshotActivityIfChanged(startMessages)
	defer c.recordDisplayForNewUser(startMessages, request.Display)
	c.beginCheckpoint(raw)
	if c.guardianSess != nil {
		c.guardianSess.ResetTurn()
	}
	if c.hooks.Enabled() {
		c.mu.Lock()
		c.turn++
		turn := c.turn
		c.mu.Unlock()
		if block, _ := c.hooks.PromptSubmit(ctx, raw, turn); block {
			return result, nil
		}
		defer func() { c.hooks.StopResult(context.Background(), lastAssistantText(c.History()), turn, runErr) }()
	}
	c.markInFlightTurn(startMessages, true)
	defer c.clearInFlightTurn()

	prompt := aipConversationPolicy
	if inputs := aipAuthorizedInputBlock(authority); inputs != "" {
		prompt += "\n\n" + inputs
	}
	prompt += "\n\n" + c.Compose(request.Prompt)
	runErr = executor.Run(ctx, prompt)
	result = ConversationResult{Response: capture.Response(), Explored: capture.Explored(), Admission: admission.Brief()}
	return result, runErr
}

func aipAuthorizedInputBlock(authority contract.AuthorityEnvelope) string {
	if !contract.HasAuthorityCapability(authority.Capabilities, contract.AuthorityDiscloseModel) {
		return ""
	}
	var b strings.Builder
	for _, input := range authority.Inputs {
		if !authorityInputHasCapability(input, contract.AuthorityDiscloseModel) {
			continue
		}
		location := ""
		switch input.Kind {
		case contract.AuthorityInputResource:
			if contract.HasAuthorityCapability(authority.Capabilities, contract.AuthoritySendNetwork) && authorityInputHasCapability(input, contract.AuthoritySendNetwork) {
				location = input.ResourceURI
			}
		default:
			if contract.HasAuthorityCapability(authority.Capabilities, contract.AuthorityReadLocal) && authorityInputHasCapability(input, contract.AuthorityReadLocal) {
				location = input.LocalPath
			}
		}
		if strings.TrimSpace(location) == "" {
			continue
		}
		attributes := fmt.Sprintf("id=\"%s\" kind=\"%s\" name=\"%s\" location=\"%s\"",
			html.EscapeString(input.ID), html.EscapeString(string(input.Kind)),
			html.EscapeString(input.DisplayName), html.EscapeString(location))
		body := "[authorized input registered with AIP]"
		if input.Kind != contract.AuthorityInputResource {
			if content, _, readErr := readFileRef(location, ""); readErr == nil {
				body = content
			} else {
				body = "[authorized input could not be read: " + readErr.Error() + "]"
			}
		}
		appendRefBlock(&b, "aip-authorized-input", attributes, body)
	}
	if b.Len() == 0 {
		return ""
	}
	return "<aip-authorized-inputs>\n" + b.String() + "</aip-authorized-inputs>"
}

// aipSingleQuestionAsker enforces the public L1 contract at the runtime edge.
// The general ask tool may batch questions for other products, while one AIP
// parent turn exposes only the most useful unresolved decision to the user.
type aipSingleQuestionAsker struct {
	target agent.Asker
	mu     sync.Mutex
	asked  bool
}

func (a *aipSingleQuestionAsker) Ask(ctx context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
	if a == nil || a.target == nil {
		return nil, errors.New("AIP parent question channel is unavailable")
	}
	if len(questions) == 0 {
		return nil, errors.New("AIP parent question is empty")
	}
	a.mu.Lock()
	if a.asked {
		a.mu.Unlock()
		return nil, errors.New("AIP parent already asked one question in this turn")
	}
	a.asked = true
	a.mu.Unlock()
	return a.target.Ask(ctx, questions[:1])
}

func (p controllerRuntimePort) RunTaskSpan(ctx context.Context, span TaskSpan, request TaskSpanRequest) (TaskSpanResult, error) {
	source := "aip-agent-execution"
	switch span {
	case TaskSpanUnderstand:
		source = "aip-l1-understanding"
	case TaskSpanDeliver:
		source = "aip-l1-delivery"
	case TaskSpanExecute:
		// Keep the continuous Agent Loop label for public receipts.
	default:
		return TaskSpanResult{}, fmt.Errorf("unknown AIP task span %q", span)
	}
	c := p.controller
	if c == nil || c.executor == nil {
		return TaskSpanResult{}, errors.New("AIP task runtime is unavailable")
	}
	if c.canEnterAIPHost() && !c.hasActiveAIPExecutionClaim() {
		return TaskSpanResult{}, errors.New("AIP task runtime ownership is no longer active")
	}
	if request.Registry == nil {
		return TaskSpanResult{}, errors.New("AIP task runtime requires an isolated tool registry")
	}
	if strings.TrimSpace(request.WorkspaceRoot) == "" {
		return TaskSpanResult{}, errors.New("AIP task runtime requires an isolated workspace")
	}
	if strings.TrimSpace(request.Prompt) == "" {
		return TaskSpanResult{}, errors.New("AIP task runtime requires an execution prompt")
	}

	// The surrounding native AIP turn is serialized. Do not compose the
	// ordinary Reasonix gate here: its workspace subjects refer to the parent
	// repository, while this call acts in a Host-created isolated workspace.
	// The AIP gate remains mandatory in Ask, Auto, and YOLO modes.
	aipGate := NewAIPPermissionGate(request.WorkspaceRoot, request.Policy)
	capture := &aipExecutionSink{target: c.sink, source: source}
	executor := c.executor.NewTaskSpanAgent(request.Registry, aipGate, capture, false)
	if executor == nil {
		return TaskSpanResult{}, errors.New("AIP task runtime could not create an isolated task span")
	}

	// Follow-up L1 calls share the parent conversation. Only replace the raw user
	// input when this invocation actually carries a new top-level user message.
	callCtx := ctx
	if strings.TrimSpace(request.RawUserInput) != "" {
		callCtx = agent.WithRawUserInput(ctx, request.RawUserInput)
	}
	err := executor.Run(callCtx, request.Prompt)
	result := TaskSpanResult{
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

type aipConversationSink struct {
	target   event.Sink
	response string
	explored bool
}

func (s *aipConversationSink) Emit(value event.Event) {
	if s == nil {
		return
	}
	if value.Kind == event.Message && strings.TrimSpace(value.Text) != "" {
		s.response = value.Text
	}
	if value.Tool.Name == aipTaskAdmissionToolName || value.Tool.Name == aipInteractionPreferenceToolName {
		return
	}
	if value.Kind == event.ToolDispatch || value.Kind == event.ToolResult || value.Kind == event.ToolProgress {
		s.explored = true
	}
	if s.target != nil {
		value.Source = "aip-parent-conversation"
		s.target.Emit(value)
	}
}

func (s *aipConversationSink) Response() string {
	if s == nil {
		return ""
	}
	return s.response
}

func (s *aipConversationSink) Explored() bool { return s != nil && s.explored }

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

var _ RuntimePort = controllerRuntimePort{}
