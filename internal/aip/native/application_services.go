package native

import (
	"context"
	"errors"

	"reasonix/internal/control"
)

// RunSupervisor owns the native AIP application workflow. Coordinator stays
// a Reasonix-facing facade; graph scheduling authority remains in GraphRunner.
// The remaining intake, freezing, compilation and finalization steps are
// extracted from this module incrementally behind typed application services.
type RunSupervisor struct {
	Coordinator *Coordinator
}

func (c *Coordinator) Run(ctx context.Context, request control.AIPRunRequest) error {
	if c == nil || c.Factory == nil {
		return errors.New("native AIP coordinator has no agent factory")
	}
	c.mu.Lock()
	if c.publishL1Delivery != nil {
		c.mu.Unlock()
		return errors.New("native AIP coordinator is already associated with an active parent session")
	}
	c.publishL1Delivery = request.PublishL1Report
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.publishL1Delivery = nil
		c.mu.Unlock()
	}()
	return (RunSupervisor{Coordinator: c}).Run(ctx, request)
}
