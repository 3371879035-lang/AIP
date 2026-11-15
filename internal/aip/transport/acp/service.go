// Package acp maps the Agent Client Protocol onto the AIP product boundary.
// It owns wire correlation only; Run, Authority, Verification, and Delivery
// remain behind product.Session and TurnHost.
package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"sync"

	"reasonix/internal/aip/host"
	"reasonix/internal/aip/product"
	"reasonix/internal/aip/work"
)

type Session interface {
	ConversationID() string
	Submit(context.Context, product.Turn) (host.Receipt, error)
	Continue(context.Context, string, string) (host.Receipt, error)
	Verify(context.Context, string, string) (host.Receipt, error)
	Subscribe(context.Context, uint64) (<-chan host.Event, func(), error)
	AnswerApproval(string, bool) error
	Stop(context.Context, string) error
	Inspect(string) (host.Receipt, error)
	ApplyDelivery(context.Context, string, string) (host.Receipt, error)
}

type SessionRequest struct {
	Workspace      string
	ConversationID string
}

type Options struct {
	Version string
	Factory func(context.Context, SessionRequest) (Session, error)
}

type service struct {
	conn     *connection
	options  Options
	mu       sync.RWMutex
	sessions map[string]*sessionState
}

type sessionState struct {
	session      Session
	workspace    string
	mu           sync.Mutex
	activeCancel context.CancelFunc
	activeRunID  string
	cursor       uint64
}

type contentBlock struct {
	Type     string           `json:"type"`
	Text     string           `json:"text,omitempty"`
	Resource *resourceContent `json:"resource,omitempty"`
}

type resourceContent struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
}

func Serve(ctx context.Context, reader io.Reader, writer io.Writer, options Options) error {
	if options.Factory == nil {
		return fmt.Errorf("AIP ACP session factory is required")
	}
	conn := newConnection(reader, writer)
	server := &service{conn: conn, options: options, sessions: map[string]*sessionState{}}
	conn.handle("initialize", server.initialize)
	conn.handle("authenticate", server.authenticate)
	conn.handle("session/new", server.newSession)
	conn.handle("session/load", server.loadSession)
	conn.handle("session/prompt", server.prompt)
	conn.handle("session/list", server.listSessions)
	conn.handle("session/close", server.closeSession)
	conn.handle("_aip/session/continue", server.continueRun)
	conn.handle("_aip/session/inspect", server.inspectRun)
	conn.handle("_aip/session/apply_delivery", server.applyDelivery)
	conn.handleNotification("session/cancel", server.cancel)
	return conn.serve(ctx)
}

func (server *service) initialize(context.Context, json.RawMessage) (any, error) {
	return map[string]any{
		"protocolVersion": 1,
		"agentInfo":       map[string]any{"name": "AIP", "title": "AIP", "version": server.options.Version},
		"agentCapabilities": map[string]any{
			"loadSession":         true,
			"sessionCapabilities": map[string]any{"list": map[string]any{}, "resume": map[string]any{}, "close": map[string]any{}},
			"promptCapabilities":  map[string]any{"image": false, "audio": false, "embeddedContext": true},
			"mcpCapabilities":     map[string]any{"http": false, "sse": false},
		},
		"authMethods": []any{},
	}, nil
}

func (server *service) authenticate(context.Context, json.RawMessage) (any, error) {
	return map[string]any{}, nil
}

func (server *service) newSession(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		Cwd string `json:"cwd"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, fmt.Errorf("invalid session/new parameters")
	}
	session, err := server.options.Factory(ctx, SessionRequest{Workspace: params.Cwd})
	if err != nil {
		return nil, err
	}
	id := session.ConversationID()
	server.mu.Lock()
	server.sessions[id] = &sessionState{session: session, workspace: params.Cwd}
	server.mu.Unlock()
	return map[string]any{"sessionId": id}, nil
}

func (server *service) loadSession(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || strings.TrimSpace(params.SessionID) == "" {
		return nil, fmt.Errorf("invalid session/load parameters")
	}
	session, err := server.options.Factory(ctx, SessionRequest{Workspace: params.Cwd, ConversationID: params.SessionID})
	if err != nil {
		return nil, err
	}
	server.mu.Lock()
	server.sessions[params.SessionID] = &sessionState{session: session, workspace: params.Cwd}
	server.mu.Unlock()
	return map[string]any{}, nil
}

func (server *service) prompt(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string         `json:"sessionId"`
		Prompt    []contentBlock `json:"prompt"`
		Meta      struct {
			AIP struct {
				RequestID              string `json:"requestId"`
				ReplyToTurnID          string `json:"replyToTurnId"`
				ConfirmUnderstandingID string `json:"confirmUnderstandingId"`
			} `json:"aip"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, fmt.Errorf("invalid session/prompt parameters")
	}
	state, err := server.session(params.SessionID)
	if err != nil {
		return nil, err
	}
	text, inputs := flattenPrompt(params.Prompt)
	if text == "" && len(inputs) == 0 {
		return nil, fmt.Errorf("prompt is empty")
	}
	state.mu.Lock()
	if state.activeCancel != nil {
		state.mu.Unlock()
		return nil, fmt.Errorf("session already has active work")
	}
	actionCtx, cancel := context.WithCancel(ctx)
	state.activeCancel = cancel
	state.mu.Unlock()
	defer func() {
		cancel()
		state.mu.Lock()
		state.activeCancel = nil
		state.activeRunID = ""
		state.mu.Unlock()
	}()

	events, unsubscribe, err := state.session.Subscribe(actionCtx, state.cursor)
	if err != nil {
		return nil, err
	}
	defer unsubscribe()
	eventsDone := make(chan struct{})
	go server.forwardEvents(actionCtx, params.SessionID, state, events, eventsDone)
	receipt, actionErr := state.session.Submit(actionCtx, product.Turn{
		RequestID: params.Meta.AIP.RequestID, Text: text, ReplyToTurnID: params.Meta.AIP.ReplyToTurnID,
		ConfirmUnderstandingID: params.Meta.AIP.ConfirmUnderstandingID, Inputs: inputs,
	})
	cancel()
	<-eventsDone
	if actionErr != nil {
		return map[string]any{"stopReason": "error"}, actionErr
	}
	message := strings.TrimSpace(receipt.Message)
	if receipt.View != nil && strings.TrimSpace(receipt.View.Summary) != "" {
		message = strings.TrimSpace(receipt.View.Summary)
		if next := strings.TrimSpace(receipt.View.RequiredNext); next != "" {
			message += "\n" + next
		}
	}
	if message != "" {
		_ = server.message(params.SessionID, message)
	}
	return map[string]any{"stopReason": "end_turn", "_meta": map[string]any{"aipReceipt": receipt}}, nil
}

func (server *service) continueRun(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID        string `json:"sessionId"`
		RequestID        string `json:"requestId"`
		RunID            string `json:"runId"`
		VerificationOnly bool   `json:"verificationOnly,omitempty"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || strings.TrimSpace(params.RunID) == "" {
		return nil, fmt.Errorf("invalid AIP continue parameters")
	}
	state, err := server.session(params.SessionID)
	if err != nil {
		return nil, err
	}
	action := state.session.Continue
	if params.VerificationOnly {
		action = state.session.Verify
	}
	receipt, err := action(ctx, params.RequestID, params.RunID)
	if err != nil {
		return nil, err
	}
	return aipActionResult(receipt), nil
}

func (server *service) inspectRun(_ context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"sessionId"`
		RunID     string `json:"runId"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || strings.TrimSpace(params.RunID) == "" {
		return nil, fmt.Errorf("invalid AIP inspect parameters")
	}
	state, err := server.session(params.SessionID)
	if err != nil {
		return nil, err
	}
	receipt, err := state.session.Inspect(params.RunID)
	if err != nil {
		return nil, err
	}
	return aipActionResult(receipt), nil
}

func (server *service) applyDelivery(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID  string `json:"sessionId"`
		RunID      string `json:"runId"`
		DeliveryID string `json:"deliveryId"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || strings.TrimSpace(params.RunID) == "" || strings.TrimSpace(params.DeliveryID) == "" {
		return nil, fmt.Errorf("invalid AIP delivery parameters")
	}
	state, err := server.session(params.SessionID)
	if err != nil {
		return nil, err
	}
	receipt, err := state.session.ApplyDelivery(ctx, params.RunID, params.DeliveryID)
	if err != nil {
		return nil, err
	}
	return aipActionResult(receipt), nil
}

func aipActionResult(receipt host.Receipt) map[string]any {
	return map[string]any{"_meta": map[string]any{"aipReceipt": receipt}}
}

func (server *service) forwardEvents(ctx context.Context, sessionID string, state *sessionState, events <-chan host.Event, done chan<- struct{}) {
	defer close(done)
	for event := range events {
		state.mu.Lock()
		if event.Sequence > state.cursor {
			state.cursor = event.Sequence
		}
		if event.RunID != "" {
			state.activeRunID = event.RunID
		}
		state.mu.Unlock()
		if event.Kind == host.EventApprovalRequested && event.ApprovalID != "" {
			allow := server.requestPermission(ctx, sessionID, event)
			_ = state.session.AnswerApproval(event.ApprovalID, allow)
			continue
		}
		if text := strings.TrimSpace(event.Public); text != "" {
			_ = server.message(sessionID, text)
		}
	}
}

func (server *service) requestPermission(ctx context.Context, sessionID string, event host.Event) bool {
	result, err := server.conn.sendRequest(ctx, "session/request_permission", map[string]any{
		"sessionId": sessionID,
		"toolCall":  map[string]any{"toolCallId": event.ApprovalID, "title": event.Public, "status": "pending"},
		"options": []map[string]any{
			{"optionId": "allow", "name": "Allow once", "kind": "allow_once"},
			{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
		},
	})
	if err != nil {
		return false
	}
	var response struct {
		Outcome struct {
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	return json.Unmarshal(result, &response) == nil && response.Outcome.OptionID == "allow"
}

func (server *service) message(sessionID, text string) error {
	return server.conn.sendNotification("session/update", map[string]any{
		"sessionId": sessionID,
		"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}},
	})
}

func (server *service) cancel(ctx context.Context, raw json.RawMessage) {
	var params struct {
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(raw, &params) != nil {
		return
	}
	state, err := server.session(params.SessionID)
	if err != nil {
		return
	}
	state.mu.Lock()
	cancel, runID := state.activeCancel, state.activeRunID
	state.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if runID != "" {
		_ = state.session.Stop(ctx, runID)
	}
}

func (server *service) listSessions(context.Context, json.RawMessage) (any, error) {
	server.mu.RLock()
	defer server.mu.RUnlock()
	items := make([]map[string]any, 0, len(server.sessions))
	for id, state := range server.sessions {
		items = append(items, map[string]any{"sessionId": id, "cwd": state.workspace, "title": "AIP task"})
	}
	return map[string]any{"sessions": items}, nil
}

func (server *service) closeSession(_ context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	server.mu.Lock()
	state := server.sessions[params.SessionID]
	delete(server.sessions, params.SessionID)
	server.mu.Unlock()
	if state != nil {
		state.mu.Lock()
		if state.activeCancel != nil {
			state.activeCancel()
		}
		state.mu.Unlock()
	}
	return map[string]any{}, nil
}

func (server *service) session(id string) (*sessionState, error) {
	server.mu.RLock()
	state := server.sessions[strings.TrimSpace(id)]
	server.mu.RUnlock()
	if state == nil {
		return nil, fmt.Errorf("AIP session %q is unavailable", id)
	}
	return state, nil
}

func flattenPrompt(blocks []contentBlock) (string, []work.InputSpec) {
	var text []string
	var inputs []work.InputSpec
	for _, block := range blocks {
		switch block.Type {
		case "text":
			if value := strings.TrimSpace(block.Text); value != "" {
				text = append(text, value)
			}
		case "resource":
			if block.Resource == nil {
				continue
			}
			if value := strings.TrimSpace(block.Resource.Text); value != "" {
				text = append(text, value)
			}
			if path := localResourcePath(block.Resource.URI); path != "" {
				inputs = append(inputs, work.InputSpec{Path: path, DisplayName: filepath.Base(path), MediaType: block.Resource.MimeType})
			}
		}
	}
	return strings.TrimSpace(strings.Join(text, "\n\n")), inputs
}

func localResourcePath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err == nil && parsed.Scheme == "file" {
		path, err := url.PathUnescape(parsed.Path)
		if err != nil {
			return ""
		}
		if parsed.Host != "" {
			if len(parsed.Host) == 2 && parsed.Host[1] == ':' {
				path = "/" + parsed.Host + path
			} else {
				path = "//" + parsed.Host + path
			}
		}
		if len(path) >= 3 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
		return filepath.FromSlash(path)
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	return ""
}
