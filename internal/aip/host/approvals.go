package host

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"reasonix/internal/aip/authority"
	"reasonix/internal/secrets"
	"reasonix/internal/tool"
)

type approvalReply struct {
	allow  bool
	reason string
}

type pendingApproval struct {
	request authority.Request
	view    ApprovalView
	reply   chan approvalReply
}

type PendingApproval struct {
	ApprovalID string       `json:"approval_id"`
	RunID      string       `json:"run_id,omitempty"`
	TurnID     string       `json:"turn_id,omitempty"`
	Action     ApprovalView `json:"action"`
}

// approvalBroker is interaction bookkeeping for permission.Policy Ask
// decisions. The Grant remains immutable and the decision is consumed once.
type approvalBroker struct {
	mu      sync.Mutex
	pending map[string]pendingApproval
	nextID  func(string) (string, error)
	events  *eventBus
}

type boundActionApprover struct {
	mu       sync.Mutex
	broker   *approvalBroker
	identity eventIdentity
}

func newApprovalBroker(nextID func(string) (string, error), events *eventBus) *approvalBroker {
	return &approvalBroker{
		pending: map[string]pendingApproval{},
		nextID:  nextID, events: events,
	}
}

func (broker *approvalBroker) bind(identity eventIdentity) authority.ActionApprover {
	return &boundActionApprover{broker: broker, identity: identity}
}

func (approver *boundActionApprover) ApproveAction(ctx context.Context, request authority.Request, args json.RawMessage) (bool, string, error) {
	// Host leases already prevent overlapping executions of the same Run.
	approver.mu.Lock()
	defer approver.mu.Unlock()
	request.ConversationID = approver.identity.conversationID
	request.TurnID = approver.identity.turnID
	broker := approver.broker
	if broker == nil || broker.nextID == nil {
		return false, "", fmt.Errorf("AIP approval interaction is unavailable")
	}

	id, err := broker.nextID("approval")
	if err != nil {
		return false, "", err
	}
	view, complete := buildApprovalView(request, args)
	if !complete {
		return false, "", fmt.Errorf("approval action cannot be represented completely")
	}
	if strings.TrimSpace(view.Path) == "" && strings.TrimSpace(view.ActionPreview) == "" {
		return false, "", fmt.Errorf("approval action has no visible target")
	}
	entry := pendingApproval{request: request, view: view, reply: make(chan approvalReply, 1)}
	broker.mu.Lock()
	broker.pending[id] = entry
	broker.mu.Unlock()
	if err := broker.publish(request, id, EventApprovalRequested, "Review the proposed action.", &entry.view); err != nil {
		broker.mu.Lock()
		delete(broker.pending, id)
		broker.mu.Unlock()
		return false, "", fmt.Errorf("publish approval request: %w", err)
	}

	select {
	case reply := <-entry.reply:
		return reply.allow, reply.reason, nil
	case <-ctx.Done():
		broker.mu.Lock()
		if current, ok := broker.pending[id]; ok && current.reply == entry.reply {
			delete(broker.pending, id)
		}
		broker.mu.Unlock()
		_ = broker.publish(request, id, EventApprovalCancelled, "The approval request was cancelled.", nil)
		return false, "", ctx.Err()
	}
}

func (broker *approvalBroker) resolve(conversationID, id string, allow bool) error {
	conversationID = strings.TrimSpace(conversationID)
	id = strings.TrimSpace(id)
	broker.mu.Lock()
	entry, ok := broker.pending[id]
	if !ok || strings.TrimSpace(entry.request.ConversationID) != conversationID {
		broker.mu.Unlock()
		return fmt.Errorf("approval %q is stale or belongs to another conversation", id)
	}
	reason := "The action was not approved."
	public := "The action was declined."
	if allow {
		reason = ""
		public = "The action was approved."
	}
	if err := broker.publish(entry.request, id, EventApprovalResolved, public, nil); err != nil {
		broker.mu.Unlock()
		return fmt.Errorf("publish approval decision: %w", err)
	}
	delete(broker.pending, id)
	broker.mu.Unlock()
	entry.reply <- approvalReply{allow: allow, reason: reason}
	return nil
}

func (broker *approvalBroker) publish(request authority.Request, id string, kind EventKind, public string, view *ApprovalView) error {
	if broker.events == nil || strings.TrimSpace(request.ConversationID) == "" {
		return fmt.Errorf("AIP approval event stream is unavailable")
	}
	return broker.events.publish(Event{
		ConversationID: request.ConversationID, TurnID: request.TurnID, RunID: request.RunID,
		ApprovalID: id, Kind: kind, Public: public, Approval: view,
	})
}

func buildApprovalView(request authority.Request, args json.RawMessage) (ApprovalView, bool) {
	view := ApprovalView{
		ToolName: request.ToolName, Path: request.Path,
		RequiredCapabilities: append([]authority.Capability(nil), request.RequiredCapabilities...),
	}
	payload, err := tool.DecodeArguments(args)
	if err != nil {
		return view, false
	}
	if request.ToolName == "bash" {
		if command, ok := payload["command"].(string); ok {
			view.ActionPreview, ok = completeApprovalPreview(command)
			return view, ok
		} else if command, ok := payload["cmd"].(string); ok {
			view.ActionPreview, ok = completeApprovalPreview(command)
			return view, ok
		}
		return view, false
	}
	if strings.TrimSpace(view.Path) != "" {
		view.ActionPreview, _ = completeStructuredApprovalPreview(secrets.RedactCredentials(fmt.Sprintf("path=%q", view.Path)))
		return view, view.ActionPreview != ""
	}
	encoded, err := json.Marshal(sanitizeApprovalPayload("", payload))
	if err != nil {
		return view, false
	}
	var ok bool
	view.ActionPreview, ok = completeStructuredApprovalPreview(string(encoded))
	if view.ActionPreview == "{}" || view.ActionPreview == "[]" || view.ActionPreview == "null" {
		view.ActionPreview = ""
	}
	return view, ok
}

// The decoded preview payload is private; never pass shared execution objects.
func sanitizeApprovalPayload(key string, value any) any {
	if secrets.CredentialFieldSensitive(key) {
		return "[redacted]"
	}
	switch typed := value.(type) {
	case map[string]any:
		for childKey, child := range typed {
			typed[childKey] = sanitizeApprovalPayload(childKey, child)
		}
		return typed
	case []any:
		for index, child := range typed {
			typed[index] = sanitizeApprovalPayload(key, child)
		}
		return typed
	case string:
		return secrets.Redact(typed)
	default:
		return value
	}
}

func completeApprovalPreview(value string) (string, bool) {
	value, ok := secrets.ReviewCommand(strings.TrimSpace(value))
	if !ok {
		return "", false
	}
	if len([]rune(value)) > 64*1024 {
		return "", false
	}
	return value, true
}

func completeStructuredApprovalPreview(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if len([]rune(value)) > 64*1024 {
		return "", false
	}
	return value, true
}

func (broker *approvalBroker) list(conversationID string) []PendingApproval {
	conversationID = strings.TrimSpace(conversationID)
	broker.mu.Lock()
	defer broker.mu.Unlock()
	items := make([]PendingApproval, 0)
	for id, entry := range broker.pending {
		if entry.request.ConversationID == conversationID {
			items = append(items, PendingApproval{ApprovalID: id, RunID: entry.request.RunID, TurnID: entry.request.TurnID, Action: entry.view})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ApprovalID < items[j].ApprovalID })
	return items
}

func (h *TurnHost) AnswerApproval(conversationID, approvalID string, allow bool) error {
	if h == nil || h.approvals == nil {
		return fmt.Errorf("AIP TurnHost approval interaction is unavailable")
	}
	return h.approvals.resolve(conversationID, approvalID, allow)
}

func (h *TurnHost) PendingApprovals(conversationID string) ([]PendingApproval, error) {
	if h == nil || h.approvals == nil || strings.TrimSpace(conversationID) == "" {
		return nil, fmt.Errorf("conversation ID is required")
	}
	return h.approvals.list(conversationID), nil
}

var _ authority.ActionApprover = (*boundActionApprover)(nil)
