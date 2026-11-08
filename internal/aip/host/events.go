package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	lowevent "reasonix/internal/event"
	"reasonix/internal/fileutil"
	"reasonix/internal/secrets"
)

type EventKind string

const (
	EventExecutionStarted          EventKind = "execution_started"
	EventExecutionNotice           EventKind = "execution_notice"
	EventToolStarted               EventKind = "tool_started"
	EventToolProgress              EventKind = "tool_progress"
	EventToolFinished              EventKind = "tool_finished"
	EventWorkerReported            EventKind = "worker_reported"
	EventUsageUpdated              EventKind = "usage_updated"
	EventApprovalRequested         EventKind = "approval_requested"
	EventApprovalResolved          EventKind = "approval_resolved"
	EventApprovalCancelled         EventKind = "approval_cancelled"
	EventExecutionCallbackFinished EventKind = "execution_callback_finished"
	EventDeliveryApplying          EventKind = "delivery_applying"
	EventDeliveryConflict          EventKind = "delivery_conflict"
	EventDeliveryInterrupted       EventKind = "delivery_interrupted"
	EventDeliveryDelivered         EventKind = "delivery_delivered"
)

// Event is a public product projection. It carries correlation and concise
// progress only; raw tool output and private model reasoning never enter it.
type Event struct {
	ConversationID string        `json:"conversation_id"`
	RequestID      string        `json:"request_id,omitempty"`
	TurnID         string        `json:"turn_id,omitempty"`
	RunID          string        `json:"run_id,omitempty"`
	AttemptID      string        `json:"attempt_id,omitempty"`
	DeliveryID     string        `json:"delivery_id,omitempty"`
	ApprovalID     string        `json:"approval_id,omitempty"`
	Sequence       uint64        `json:"sequence"`
	Kind           EventKind     `json:"kind"`
	Public         string        `json:"public"`
	Detail         string        `json:"detail,omitempty"`
	Approval       *ApprovalView `json:"approval,omitempty"`
}

// ApprovalView is the user-visible description of one exact proposed action.
// It carries no authority and cannot broaden the immutable Grant.
type ApprovalView struct {
	ToolName             string                 `json:"tool_name"`
	Path                 string                 `json:"path,omitempty"`
	RequiredCapabilities []authority.Capability `json:"required_capabilities,omitempty"`
	ActionPreview        string                 `json:"action_preview,omitempty"`
}

type EventJournal struct {
	root string
}

func NewEventJournal(root string) (*EventJournal, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, fmt.Errorf("event journal root is required")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve event journal root: %w", err)
	}
	return &EventJournal{root: filepath.Clean(absolute)}, nil
}

func (journal *EventJournal) append(item Event) error {
	if err := validateEvent(item); err != nil {
		return err
	}
	if item.Approval != nil {
		approval := *item.Approval
		approval.Path = ""
		approval.ActionPreview = ""
		item.Approval = &approval
	}
	data, err := json.Marshal(item)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := filepath.Join(journal.conversationDirectory(item.ConversationID), fmt.Sprintf("%020d.json", item.Sequence))
	return fileutil.AtomicCreateFile(path, data, 0o600)
}

func (journal *EventJournal) load(conversationID string, after uint64) ([]Event, uint64, error) {
	directory := journal.conversationDirectory(conversationID)
	entries, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	capacity := 0
	if after < uint64(len(entries)) {
		capacity = len(entries) - int(after)
	}
	items := make([]Event, 0, capacity)
	var latest uint64
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			return nil, 0, fmt.Errorf("event journal contains invalid entry %q", entry.Name())
		}
		sequence, err := strconv.ParseUint(strings.TrimSuffix(entry.Name(), ".json"), 10, 64)
		if err != nil || sequence != latest+1 {
			return nil, 0, fmt.Errorf("event journal sequence is not contiguous")
		}
		data, err := os.ReadFile(filepath.Join(directory, entry.Name()))
		if err != nil {
			return nil, 0, err
		}
		var item Event
		if err := json.Unmarshal(data, &item); err != nil {
			return nil, 0, err
		}
		if err := validateEvent(item); err != nil || item.ConversationID != conversationID || item.Sequence != sequence {
			return nil, 0, fmt.Errorf("event journal record %d is invalid", sequence)
		}
		// The cursor limits retention, never validation of earlier records.
		latest = sequence
		if sequence > after {
			items = append(items, item)
		}
	}
	return items, latest, nil
}

func (journal *EventJournal) conversationDirectory(conversationID string) string {
	digest := sha256.Sum256([]byte(conversationID))
	return filepath.Join(journal.root, hex.EncodeToString(digest[:]))
}

type eventBus struct {
	mu          sync.Mutex
	journal     *EventJournal
	next        map[string]uint64
	memory      map[string][]Event
	subscribers map[string]map[uint64]chan Event
	nextSub     uint64
}

func newEventBus(journal *EventJournal) *eventBus {
	return &eventBus{
		journal: journal, next: map[string]uint64{}, memory: map[string][]Event{},
		subscribers: map[string]map[uint64]chan Event{},
	}
}

// Callers hold bus.mu until the returned in-memory view has been consumed.
func (bus *eventBus) history(conversationID string, after uint64) ([]Event, uint64, error) {
	if bus.journal != nil {
		return bus.journal.load(conversationID, after)
	}
	history := bus.memory[conversationID]
	var latest uint64
	if len(history) != 0 {
		latest = history[len(history)-1].Sequence
	}
	for len(history) != 0 && history[0].Sequence <= after {
		history = history[1:]
	}
	return history, latest, nil
}

func (bus *eventBus) subscribe(ctx context.Context, conversationID string, after uint64) (<-chan Event, func(), error) {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return nil, nil, fmt.Errorf("conversation ID is required")
	}
	bus.mu.Lock()
	history, latest, err := bus.history(conversationID, after)
	if err != nil {
		bus.mu.Unlock()
		return nil, nil, err
	}
	if bus.next[conversationID] < latest {
		bus.next[conversationID] = latest
	}
	channel := make(chan Event, len(history)+64)
	for _, item := range history {
		channel <- item
	}
	bus.nextSub++
	id := bus.nextSub
	if bus.subscribers[conversationID] == nil {
		bus.subscribers[conversationID] = map[uint64]chan Event{}
	}
	bus.subscribers[conversationID][id] = channel
	bus.mu.Unlock()

	cancel := func() {
		bus.mu.Lock()
		defer bus.mu.Unlock()
		if current, ok := bus.subscribers[conversationID][id]; ok {
			delete(bus.subscribers[conversationID], id)
			close(current)
			if len(bus.subscribers[conversationID]) == 0 {
				delete(bus.subscribers, conversationID)
			}
		}
	}
	if ctx != nil && ctx.Done() != nil {
		stop := context.AfterFunc(ctx, cancel)
		return channel, func() {
			stop()
			cancel()
		}, nil
	}
	return channel, cancel, nil
}

func (bus *eventBus) publish(item Event) error {
	bus.mu.Lock()
	defer bus.mu.Unlock()
	if bus.next[item.ConversationID] == 0 {
		if _, latest, err := bus.history(item.ConversationID, ^uint64(0)); err != nil {
			return err
		} else {
			bus.next[item.ConversationID] = latest
		}
	}
	item.Sequence = bus.next[item.ConversationID] + 1
	if err := validateEvent(item); err != nil {
		return err
	}
	if bus.journal != nil {
		if err := bus.journal.append(item); err != nil {
			return err
		}
	} else {
		bus.memory[item.ConversationID] = append(bus.memory[item.ConversationID], item)
	}
	bus.next[item.ConversationID] = item.Sequence
	for _, channel := range bus.subscribers[item.ConversationID] {
		select {
		case channel <- item:
		default:
		}
	}
	return nil
}

type eventIdentity struct {
	conversationID string
	requestID      string
	requestHash    string
	turnID         string
	runID          string
	attemptID      string
}

func (bus *eventBus) executionSink(identity eventIdentity) lowevent.Sink {
	return lowevent.FuncSink(func(source lowevent.Event) {
		item, ok := projectExecutionEvent(identity, source)
		if ok {
			_ = bus.publish(item)
		}
	})
}

func projectExecutionEvent(identity eventIdentity, source lowevent.Event) (Event, bool) {
	item := Event{
		ConversationID: identity.conversationID, RequestID: identity.requestID, TurnID: identity.turnID,
		RunID: identity.runID, AttemptID: identity.attemptID,
	}
	switch source.Kind {
	case lowevent.Notice:
		if source.Code != execution.NoticeRepairCoverage {
			return Event{}, false
		}
		item.Kind, item.Public = EventExecutionNotice, "Repeated-repair checks have incomplete coverage for this work. Normal tools remain available."
	case lowevent.TurnStarted:
		item.Kind, item.Public = EventExecutionStarted, "Work started."
	case lowevent.ToolDispatch:
		if source.Tool.Partial || source.Tool.Refreshed {
			return Event{}, false
		}
		item.Kind, item.Public = EventToolStarted, source.Tool.Name+" started."
	case lowevent.ToolProgress:
		item.Kind, item.Public = EventToolProgress, source.Tool.Name+" is running."
	case lowevent.ToolResult:
		item.Kind, item.Public = EventToolFinished, source.Tool.Name+" finished."
		if strings.TrimSpace(source.Tool.Err) != "" {
			item.Public = source.Tool.Name + " failed."
		}
	case lowevent.Message:
		if strings.TrimSpace(source.Text) == "" {
			return Event{}, false
		}
		item.Kind, item.Public = EventWorkerReported, "Model report (not verification):\n"+secrets.Redact(source.Text)
	case lowevent.Usage:
		item.Kind, item.Public = EventUsageUpdated, "Usage updated."
	case lowevent.ApprovalRequest:
		// Authority's approval broker owns the user decision and publishes the
		// correlated action facts. A low-level worker signal is not a second
		// product approval path.
		return Event{}, false
	case lowevent.TurnDone:
		item.Kind, item.Public = EventExecutionCallbackFinished, "The execution callback finished."
	default:
		return Event{}, false
	}
	return item, true
}

func validateEvent(item Event) error {
	if strings.TrimSpace(item.ConversationID) == "" || item.Sequence == 0 || item.Kind == "" || strings.TrimSpace(item.Public) == "" {
		return fmt.Errorf("invalid AIP product event")
	}
	if (item.Kind == EventApprovalRequested || item.Kind == EventApprovalResolved || item.Kind == EventApprovalCancelled) && strings.TrimSpace(item.ApprovalID) == "" {
		return fmt.Errorf("approval event requires an approval ID")
	}
	if item.Kind == EventApprovalRequested && (item.Approval == nil || strings.TrimSpace(item.Approval.ToolName) == "") {
		return fmt.Errorf("approval request event requires action facts")
	}
	switch item.Kind {
	case EventDeliveryApplying, EventDeliveryConflict, EventDeliveryInterrupted, EventDeliveryDelivered:
		if strings.TrimSpace(item.RunID) == "" || strings.TrimSpace(item.DeliveryID) == "" {
			return fmt.Errorf("Delivery event requires Run and Delivery IDs")
		}
	}
	return nil
}
