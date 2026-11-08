package toolset

import (
	"context"

	"reasonix/internal/plugin"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

// Boundary replaces local model-controlled tool I/O. It consumes an already
// assembled catalog and workspace; it cannot grant Authority or own a Run.
type Boundary interface {
	Bind(context.Context, *tool.Registry, builtin.Workspace) (Binding, error)
}

// Binding is one catalog's I/O lifetime, not a product lifecycle or policy.
type Binding struct {
	Close         func()
	ConnectPlugin func(context.Context, plugin.Spec) ([]tool.Tool, error)
}
