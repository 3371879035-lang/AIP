package graph

import (
	"context"
	"fmt"
)

// ExecutorRegistry keeps node dispatch out of GraphRunner and replaces the
// growing node-kind switch with independently testable handlers.
type ExecutorRegistry struct {
	byKind   map[NodeKind]NodeExecutor
	fallback NodeExecutor
}

func NewExecutorRegistry() *ExecutorRegistry {
	return &ExecutorRegistry{byKind: make(map[NodeKind]NodeExecutor)}
}

func (r *ExecutorRegistry) Register(kind NodeKind, handler NodeExecutor) error {
	if handler == nil {
		return fmt.Errorf("register %s: nil node handler", kind)
	}
	if _, exists := r.byKind[kind]; exists {
		return fmt.Errorf("node handler for %s is already registered", kind)
	}
	r.byKind[kind] = handler
	return nil
}

func (r *ExecutorRegistry) SetFallback(handler NodeExecutor) {
	r.fallback = handler
}

func (r *ExecutorRegistry) Execute(ctx context.Context, node NodeTemplate, instance GraphInstance) (NodeReceipt, error) {
	if handler := r.byKind[node.Kind]; handler != nil {
		return handler.Execute(ctx, node, instance)
	}
	if r.fallback != nil {
		return r.fallback.Execute(ctx, node, instance)
	}
	return NodeReceipt{NodeID: node.ID, Role: node.Role, Status: Failed}, fmt.Errorf("no node handler registered for %s", node.Kind)
}
