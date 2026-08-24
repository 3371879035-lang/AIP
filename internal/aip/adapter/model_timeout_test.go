package adapter

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestModelCallTimeoutStopsTheRoleInsteadOfWaitingIndefinitely(t *testing.T) {
	options := ReasonixOptions{ModelCallTimeout: 20 * time.Millisecond}
	started := time.Now()
	err := options.runModelCall(context.Background(), time.Minute, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !strings.Contains(err.Error(), "model-call-timeout after 20ms") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("model call timeout was not bounded: %s", elapsed)
	}
}

func TestModelCallTimeoutDoesNotTrustDownstreamCancellation(t *testing.T) {
	options := ReasonixOptions{ModelCallTimeout: 20 * time.Millisecond}
	block := make(chan struct{})
	finished := make(chan struct{})
	defer func() {
		close(block)
		select {
		case <-finished:
		case <-time.After(time.Second):
			t.Fatal("blocked downstream call did not finish after test release")
		}
	}()

	started := time.Now()
	err := options.runModelCall(context.Background(), time.Minute, func(context.Context) error {
		defer close(finished)
		<-block // Simulate a provider or proxy layer that ignores ctx cancellation.
		return nil
	})
	if !strings.Contains(err.Error(), "model-call-timeout after 20ms") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("host timeout trusted a non-cooperative downstream call: %s", elapsed)
	}
}

func TestDefaultBuilderTimeoutAllowsBoundedImplementationWork(t *testing.T) {
	if defaultAIPBuilderCallTimeout != 30*time.Minute {
		t.Fatalf("builder timeout = %s, want 30m", defaultAIPBuilderCallTimeout)
	}
	if defaultAIPBuilderCallTimeout <= defaultAIPReadOnlyCallTimeout {
		t.Fatalf("builder timeout = %s must exceed read-only timeout %s", defaultAIPBuilderCallTimeout, defaultAIPReadOnlyCallTimeout)
	}
}

func TestDefaultMethodWorkTimeoutAllowsBoundedRepositoryResearch(t *testing.T) {
	if defaultAIPMethodWorkCallTimeout != 5*time.Minute {
		t.Fatalf("method work timeout = %s, want 5m", defaultAIPMethodWorkCallTimeout)
	}
	if defaultAIPMethodWorkCallTimeout <= defaultAIPReadOnlyCallTimeout || defaultAIPMethodWorkCallTimeout >= defaultAIPBuilderCallTimeout {
		t.Fatalf("method work timeout %s must sit between read-only %s and Builder %s", defaultAIPMethodWorkCallTimeout, defaultAIPReadOnlyCallTimeout, defaultAIPBuilderCallTimeout)
	}
}

func TestModelCallPreservesParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := (ReasonixOptions{}).runModelCall(ctx, time.Minute, func(callCtx context.Context) error {
		<-callCtx.Done()
		return callCtx.Err()
	})
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "model-call-timeout") {
		t.Fatalf("parent cancellation = %v", err)
	}
}
