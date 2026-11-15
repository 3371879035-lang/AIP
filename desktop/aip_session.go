package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"reasonix/internal/aip/host"
	"reasonix/internal/aip/product"
	"reasonix/internal/event"
)

// desktopAIPProduct is the product boundary consumed by the Desktop shell.
// Authoritative work state remains in the AIP Host behind this interface.
type desktopAIPProduct interface {
	ConversationID() string
	Submit(context.Context, product.Turn) (host.Receipt, error)
	Continue(context.Context, string, string) (host.Receipt, error)
	Subscribe(context.Context, uint64) (<-chan host.Event, func(), error)
	AnswerApproval(string, bool) error
	Stop(context.Context, string) error
	Cancel(context.Context, string, string) (host.Receipt, error)
	ApplyDelivery(context.Context, string, string) (host.Receipt, error)
}

// desktopAIPSession adapts one AIP product Session to the existing Desktop
// event transport. It deliberately owns no Run, Attempt, verification, or
// Delivery state; activeRunID is only transient correlation for Stop.
type desktopAIPSession struct {
	product desktopAIPProduct
	sink    event.Sink

	mu          sync.Mutex
	running     bool
	cancel      context.CancelFunc
	done        chan struct{}
	lastErr     error
	activeRunID string
	eventCursor uint64
}

func newDesktopAIPSession(productSession desktopAIPProduct, sink event.Sink) *desktopAIPSession {
	if sink == nil {
		sink = event.Discard
	}
	return &desktopAIPSession{product: productSession, sink: sink}
}

func (session *desktopAIPSession) ConversationID() string {
	if session == nil || session.product == nil {
		return ""
	}
	return session.product.ConversationID()
}

func (session *desktopAIPSession) Submit(ctx context.Context, turn product.Turn) error {
	return session.start(ctx, func(runCtx context.Context) (host.Receipt, error) {
		return session.product.Submit(runCtx, turn)
	})
}

func (session *desktopAIPSession) Continue(ctx context.Context, requestID, runID string) error {
	return session.start(ctx, func(runCtx context.Context) (host.Receipt, error) {
		return session.product.Continue(runCtx, requestID, runID)
	})
}

func (session *desktopAIPSession) start(ctx context.Context, run func(context.Context) (host.Receipt, error)) error {
	if session == nil || session.product == nil {
		return fmt.Errorf("AIP desktop session is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	session.mu.Lock()
	if session.running {
		session.mu.Unlock()
		return fmt.Errorf("an AIP turn is already running in this conversation")
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	session.running = true
	session.cancel = cancel
	session.done = done
	session.lastErr = nil
	session.activeRunID = ""
	after := session.eventCursor
	session.mu.Unlock()

	session.sink.Emit(event.Event{Kind: event.TurnStarted})
	stream, stopStream, streamErr := session.product.Subscribe(runCtx, after)
	if streamErr != nil {
		session.sink.Emit(event.Event{Kind: event.Notice, Level: event.LevelWarn, Text: "Live progress is unavailable; the work will continue."})
	}
	eventsDone := make(chan struct{})
	if streamErr == nil {
		go func() {
			defer close(eventsDone)
			for item := range stream {
				session.projectEvent(item)
			}
		}()
	} else {
		close(eventsDone)
		stopStream = func() {}
	}

	go func() {
		receipt, err := run(runCtx)
		stopStream()
		<-eventsDone
		message := receiptMessage(receipt)
		if message != "" {
			session.sink.Emit(event.Event{Kind: event.Message, Text: message})
		}
		session.sink.Emit(event.Event{Kind: event.TurnDone, Err: err, Cancelled: errors.Is(err, context.Canceled)})

		session.mu.Lock()
		if receipt.RunID != "" {
			session.activeRunID = receipt.RunID
		}
		session.running = false
		session.cancel = nil
		session.lastErr = err
		close(done)
		session.mu.Unlock()
	}()
	return nil
}

func (session *desktopAIPSession) projectEvent(item host.Event) {
	session.mu.Lock()
	if item.Sequence > session.eventCursor {
		session.eventCursor = item.Sequence
	}
	if item.RunID != "" {
		session.activeRunID = item.RunID
	}
	session.mu.Unlock()

	if item.Kind == host.EventExecutionStarted || item.Kind == host.EventExecutionCallbackFinished || item.Kind == host.EventUsageUpdated {
		return
	}
	if item.Kind == host.EventApprovalRequested && item.Approval != nil {
		subject := strings.TrimSpace(item.Approval.ActionPreview)
		if subject == "" {
			subject = strings.TrimSpace(item.Approval.Path)
		}
		session.sink.Emit(event.Event{
			Kind: event.ApprovalRequest,
			Approval: event.Approval{
				ID: item.ApprovalID, Tool: item.Approval.ToolName,
				Subject: subject, Reason: item.Public, Fresh: true,
			},
		})
		return
	}
	if public := strings.TrimSpace(item.Public); public != "" {
		session.sink.Emit(event.Event{Kind: event.Notice, Level: event.LevelInfo, Text: public})
	}
}

func receiptMessage(receipt host.Receipt) string {
	if text := strings.TrimSpace(receipt.Message); text != "" {
		return text
	}
	if receipt.View == nil {
		return ""
	}
	parts := []string{strings.TrimSpace(receipt.View.Summary), strings.TrimSpace(receipt.View.RequiredNext)}
	return strings.TrimSpace(strings.Join(parts, "\n\n"))
}

func (session *desktopAIPSession) Wait(ctx context.Context) error {
	if session == nil {
		return nil
	}
	session.mu.Lock()
	done, running, lastErr := session.done, session.running, session.lastErr
	session.mu.Unlock()
	if !running || done == nil {
		return lastErr
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-done:
		session.mu.Lock()
		err := session.lastErr
		session.mu.Unlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (session *desktopAIPSession) Running() bool {
	if session == nil {
		return false
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.running
}

func (session *desktopAIPSession) Stop(ctx context.Context) error {
	if session == nil || session.product == nil {
		return nil
	}
	session.mu.Lock()
	cancel, runID := session.cancel, session.activeRunID
	session.mu.Unlock()
	if runID != "" {
		if err := session.product.Stop(ctx, runID); err != nil {
			return err
		}
	}
	if cancel != nil {
		cancel()
	}
	return nil
}

func (session *desktopAIPSession) AnswerApproval(approvalID string, allow bool) error {
	if session == nil || session.product == nil {
		return fmt.Errorf("AIP desktop session is unavailable")
	}
	return session.product.AnswerApproval(approvalID, allow)
}

func (session *desktopAIPSession) CancelRun(ctx context.Context, runID, reason string) (host.Receipt, error) {
	if session == nil || session.product == nil {
		return host.Receipt{}, fmt.Errorf("AIP desktop session is unavailable")
	}
	return session.product.Cancel(ctx, runID, reason)
}

func (session *desktopAIPSession) ApplyDelivery(ctx context.Context, runID, deliveryID string) (host.Receipt, error) {
	if session == nil || session.product == nil {
		return host.Receipt{}, fmt.Errorf("AIP desktop session is unavailable")
	}
	return session.product.ApplyDelivery(ctx, runID, deliveryID)
}
