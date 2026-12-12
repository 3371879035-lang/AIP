// Package product exposes the thin, transport-neutral AIP product session.
// It correlates shell input with a TurnHost but owns no Run, Attempt,
// Authority Grant, verification, Delivery, or recovery state.
package product

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/work"
)

// Endpoint is the typed product boundary used by a Session.
// The concrete implementation is *host.TurnHost.
type Endpoint interface {
	HandleTurn(context.Context, host.TurnRequest) (host.Receipt, error)
	SubscribeEvents(context.Context, string, uint64) (<-chan host.Event, func(), error)
	ConversationHistory(string) ([]interaction.HistoryItem, error)
	InspectRun(string, string) (host.Receipt, error)
	PendingApprovals(string) ([]host.PendingApproval, error)
	AnswerApproval(string, string, bool) error
	StopExecution(context.Context, string, string) error
	CancelRun(context.Context, string, string, string) (host.Receipt, error)
	ApplyDelivery(context.Context, string, string, string) (host.Receipt, error)
	ExportBackups(string, string, string, string) (string, error)
}

type SessionOptions struct {
	Host           Endpoint
	ConversationID string
	Workspace      string
	Authority      authority.Selection
}

// Session stores only shell-level identity and user-selected configuration.
// Authoritative work state remains behind the TurnHost.
type Session struct {
	endpoint       Endpoint
	conversationID string
	workspace      string
	authority      authority.Selection
}

type Turn struct {
	RequestID              string
	Text                   string
	ReplyToTurnID          string
	ConfirmUnderstandingID string
	Inputs                 []work.InputSpec
	Authority              *authority.Selection
}

func NewSession(options SessionOptions) (*Session, error) {
	if options.Host == nil {
		return nil, fmt.Errorf("AIP TurnHost is required")
	}
	conversationID := strings.TrimSpace(options.ConversationID)
	if conversationID == "" {
		var err error
		conversationID, err = randomIdentity("conversation")
		if err != nil {
			return nil, err
		}
	}
	workspace := strings.TrimSpace(options.Workspace)
	if workspace != "" {
		absolute, err := filepath.Abs(workspace)
		if err != nil {
			return nil, fmt.Errorf("resolve AIP workspace: %w", err)
		}
		workspace = filepath.Clean(absolute)
	}
	return &Session{
		endpoint: options.Host, conversationID: conversationID, workspace: workspace,
		authority: cloneSelection(options.Authority),
	}, nil
}

func (session *Session) ConversationID() string {
	if session == nil {
		return ""
	}
	return session.conversationID
}

func (session *Session) Workspace() string {
	if session == nil {
		return ""
	}
	return session.workspace
}

func (session *Session) Authority() authority.Selection {
	if session == nil {
		return authority.Selection{}
	}
	return cloneSelection(session.authority)
}

func (session *Session) Submit(ctx context.Context, turn Turn) (host.Receipt, error) {
	if session == nil || session.endpoint == nil {
		return host.Receipt{}, fmt.Errorf("AIP product Session is unavailable")
	}
	selection := cloneSelection(session.authority)
	if turn.Authority != nil {
		selection = cloneSelection(*turn.Authority)
	}
	inputs, err := session.resolveInputs(turn.Inputs)
	if err != nil {
		return host.Receipt{}, err
	}
	return session.endpoint.HandleTurn(ctx, host.TurnRequest{
		ConversationID:         session.conversationID,
		RequestID:              strings.TrimSpace(turn.RequestID),
		UserInput:              turn.Text,
		InReplyToTurnID:        strings.TrimSpace(turn.ReplyToTurnID),
		ConfirmUnderstandingID: strings.TrimSpace(turn.ConfirmUnderstandingID),
		Workspace:              session.workspace,
		Inputs:                 inputs,
		Authority:              selection,
	})
}

func (session *Session) QueueInput(ctx context.Context, runID, requestID, text string, inputs ...work.InputSpec) error {
	if session == nil {
		return fmt.Errorf("AIP product Session is unavailable")
	}
	endpoint, ok := session.endpoint.(interface {
		QueueInput(context.Context, string, string, string, string, ...work.InputSpec) error
	})
	if !ok {
		return fmt.Errorf("AIP work input is unavailable")
	}
	resolved, err := session.resolveInputs(inputs)
	if err != nil {
		return err
	}
	return endpoint.QueueInput(ctx, session.conversationID, runID, requestID, text, resolved...)
}

func (session *Session) resolveInputs(inputs []work.InputSpec) ([]work.InputSpec, error) {
	resolved := append([]work.InputSpec(nil), inputs...)
	for index := range resolved {
		path := strings.TrimSpace(resolved[index].Path)
		if path == "" {
			return nil, fmt.Errorf("AIP input %d path is required", index+1)
		}
		if !filepath.IsAbs(path) {
			if session.workspace != "" {
				path = filepath.Join(session.workspace, path)
			} else {
				absolute, err := filepath.Abs(path)
				if err != nil {
					return nil, fmt.Errorf("resolve AIP input %d: %w", index+1, err)
				}
				path = absolute
			}
		}
		resolved[index].Path = filepath.Clean(path)
	}
	return resolved, nil
}

// Continue asks the Host to resume one persisted Run. It deliberately omits
// workspace, inputs, and Authority because those belong to the existing Run.
func (session *Session) Continue(ctx context.Context, requestID, runID string) (host.Receipt, error) {
	if session == nil || session.endpoint == nil {
		return host.Receipt{}, fmt.Errorf("AIP product Session is unavailable")
	}
	return session.endpoint.HandleTurn(ctx, host.TurnRequest{
		ConversationID: session.conversationID,
		RequestID:      strings.TrimSpace(requestID),
		ContinueRunID:  strings.TrimSpace(runID),
	})
}

// Verify reuses the current Run and sealed Attempt; it cannot execute the worker.
func (session *Session) Verify(ctx context.Context, requestID, runID string) (host.Receipt, error) {
	return session.endpoint.HandleTurn(ctx, host.TurnRequest{
		ConversationID: session.conversationID, RequestID: strings.TrimSpace(requestID),
		ContinueRunID: strings.TrimSpace(runID), VerificationOnly: true,
	})
}

func (session *Session) Subscribe(ctx context.Context, after uint64) (<-chan host.Event, func(), error) {
	if session == nil || session.endpoint == nil {
		return nil, nil, fmt.Errorf("AIP product Session is unavailable")
	}
	return session.endpoint.SubscribeEvents(ctx, session.conversationID, after)
}

func (session *Session) History() ([]interaction.HistoryItem, error) {
	if session == nil || session.endpoint == nil {
		return nil, fmt.Errorf("AIP product Session is unavailable")
	}
	return session.endpoint.ConversationHistory(session.conversationID)
}

func (session *Session) Inspect(runID string) (host.Receipt, error) {
	if session == nil || session.endpoint == nil {
		return host.Receipt{}, fmt.Errorf("AIP product Session is unavailable")
	}
	return session.endpoint.InspectRun(session.conversationID, strings.TrimSpace(runID))
}

func (session *Session) ExportBackups(runID, deliveryID, parent string) (string, error) {
	return session.endpoint.ExportBackups(session.conversationID, runID, deliveryID, parent)
}

func (session *Session) PendingApprovals() ([]host.PendingApproval, error) {
	if session == nil || session.endpoint == nil {
		return nil, fmt.Errorf("AIP product Session is unavailable")
	}
	return session.endpoint.PendingApprovals(session.conversationID)
}

func (session *Session) AnswerApproval(approvalID string, allow bool) error {
	if session == nil || session.endpoint == nil {
		return fmt.Errorf("AIP product Session is unavailable")
	}
	return session.endpoint.AnswerApproval(session.conversationID, strings.TrimSpace(approvalID), allow)
}

func (session *Session) Stop(ctx context.Context, runID string) error {
	if session == nil || session.endpoint == nil {
		return fmt.Errorf("AIP product Session is unavailable")
	}
	return session.endpoint.StopExecution(ctx, session.conversationID, strings.TrimSpace(runID))
}

func (session *Session) Cancel(ctx context.Context, runID, reason string) (host.Receipt, error) {
	if session == nil || session.endpoint == nil {
		return host.Receipt{}, fmt.Errorf("AIP product Session is unavailable")
	}
	return session.endpoint.CancelRun(ctx, session.conversationID, strings.TrimSpace(runID), reason)
}

func (session *Session) ApplyDelivery(ctx context.Context, runID, deliveryID string) (host.Receipt, error) {
	if session == nil || session.endpoint == nil {
		return host.Receipt{}, fmt.Errorf("AIP product Session is unavailable")
	}
	return session.endpoint.ApplyDelivery(ctx, session.conversationID, strings.TrimSpace(runID), strings.TrimSpace(deliveryID))
}

func randomIdentity(kind string) (string, error) {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", fmt.Errorf("create AIP %s identity: %w", kind, err)
	}
	return kind + "-" + hex.EncodeToString(data[:]), nil
}

func cloneSelection(selection authority.Selection) authority.Selection {
	copy := selection
	copy.AccessRoots = append([]string(nil), selection.AccessRoots...)
	if selection.Options != nil {
		options := *selection.Options
		copy.Options = &options
	}
	if selection.Custom != nil {
		scope := *selection.Custom
		scope.Capabilities = append([]authority.Capability(nil), selection.Custom.Capabilities...)
		scope.ReadRoots = append([]string(nil), selection.Custom.ReadRoots...)
		scope.ReadFiles = append([]string(nil), selection.Custom.ReadFiles...)
		scope.DisclosureRoots = append([]string(nil), selection.Custom.DisclosureRoots...)
		scope.DisclosureFiles = append([]string(nil), selection.Custom.DisclosureFiles...)
		scope.WriteRoots = append([]string(nil), selection.Custom.WriteRoots...)
		scope.ToolPolicy = selection.Custom.ToolPolicy.Clone()
		copy.Custom = &scope
	}
	return copy
}
