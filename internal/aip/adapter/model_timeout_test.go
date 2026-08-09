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

func TestDefaultBuilderTimeoutAllowsBoundedImplementationWork(t *testing.T) {
	if defaultAIPBuilderCallTimeout != 15*time.Minute {
		t.Fatalf("builder timeout = %s, want 15m", defaultAIPBuilderCallTimeout)
	}
	if defaultAIPBuilderCallTimeout <= defaultAIPReadOnlyCallTimeout {
		t.Fatalf("builder timeout = %s must exceed read-only timeout %s", defaultAIPBuilderCallTimeout, defaultAIPReadOnlyCallTimeout)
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
