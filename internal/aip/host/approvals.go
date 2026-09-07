package host

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"reasonix/internal/aip/authority"
)

type approvalReply struct {
	allow  bool
	reason string
}

type pendingApproval struct {
	request authority.Request
	reply   chan approvalReply
}

// approvalBroker is interaction bookkeeping for permission.Policy Ask
// decisions. The Grant remains immutable and the decision is consumed once.
type approvalBroker struct {
	mu       sync.Mutex
	pending  map[string]pendingApproval
	runLocks map[string]*sync.Mutex
	nextID   func(string) (string, error)
	events   *eventBus
}

type boundActionApprover struct {
	broker   *approvalBroker
	identity eventIdentity
}

func newApprovalBroker(nextID func(string) (string, error), events *eventBus) *approvalBroker {
	return &approvalBroker{
		pending: map[string]pendingApproval{}, runLocks: map[string]*sync.Mutex{},
		nextID: nextID, events: events,
	}
}

func (broker *approvalBroker) bind(identity eventIdentity) authority.ActionApprover {
	return boundActionApprover{broker: broker, identity: identity}
}

func (approver boundActionApprover) ApproveAction(ctx context.Context, request authority.Request, args json.RawMessage) (bool, string, error) {
	request.ConversationID = approver.identity.conversationID
	request.TurnID = approver.identity.turnID
	return approver.broker.ApproveAction(ctx, request, args)
}

func (broker *approvalBroker) ApproveAction(ctx context.Context, request authority.Request, _ json.RawMessage) (bool, string, error) {
	if broker == nil || broker.nextID == nil {
		return false, "", fmt.Errorf("AIP approval interaction is unavailable")
	}
	lock := broker.runLock(request.RunID)
	lock.Lock()
	defer lock.Unlock()

	id, err := broker.nextID("approval")
	if err != nil {
		return false, "", err
	}
	entry := pendingApproval{request: request, reply: make(chan approvalReply, 1)}
	broker.mu.Lock()
	broker.pending[id] = entry
	broker.mu.Unlock()
	broker.publish(request, id, EventApprovalRequested, "An action needs your approval.")

	select {
	case reply := <-entry.reply:
		return reply.allow, reply.reason, nil
	case <-ctx.Done():
		broker.mu.Lock()
		if current, ok := broker.pending[id]; ok && current.reply == entry.reply {
			delete(broker.pending, id)
		}
		broker.mu.Unlock()
		broker.publish(request, id, EventApprovalCancelled, "The approval request was cancelled.")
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
	delete(broker.pending, id)
	broker.mu.Unlock()
	reason := "The action was not approved."
	public := "The action was declined."
	if allow {
		reason = ""
		public = "The action was approved."
	}
	entry.reply <- approvalReply{allow: allow, reason: reason}
	broker.publish(entry.request, id, EventApprovalResolved, public)
	return nil
}

func (broker *approvalBroker) runLock(runID string) *sync.Mutex {
	broker.mu.Lock()
	defer broker.mu.Unlock()
	lock := broker.runLocks[runID]
	if lock == nil {
		lock = &sync.Mutex{}
		broker.runLocks[runID] = lock
	}
	return lock
}

func (broker *approvalBroker) publish(request authority.Request, id string, kind EventKind, public string) {
	if broker.events == nil || strings.TrimSpace(request.ConversationID) == "" {
		return
	}
	broker.events.publish(Event{
		ConversationID: request.ConversationID, TurnID: request.TurnID, RunID: request.RunID,
		ApprovalID: id, Kind: kind, Public: public,
	})
}

func (h *TurnHost) AnswerApproval(conversationID, approvalID string, allow bool) error {
	if h == nil || h.approvals == nil {
		return fmt.Errorf("AIP TurnHost approval interaction is unavailable")
	}
	return h.approvals.resolve(conversationID, approvalID, allow)
}

var _ authority.ActionApprover = boundActionApprover{}
