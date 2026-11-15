// Package toolset assembles workspace-bound capabilities. Availability does
// not grant Authority or assign task state.
package toolset

import (
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

// AddBuiltins replaces boot's registry assembly using the existing workspace
// implementations. Nil enables all built-ins; a non-nil empty slice enables none.
// The caller supplies enforcement facts; this function invents no policy.
func AddBuiltins(registry *tool.Registry, workspace builtin.Workspace, enabled []string) error {
	if registry == nil || strings.TrimSpace(workspace.Dir) == "" {
		return fmt.Errorf("built-in assembly requires a registry and explicit workspace")
	}
	root, err := filepath.Abs(workspace.Dir)
	if err != nil {
		return fmt.Errorf("resolve built-in workspace: %w", err)
	}
	workspace.Dir = root
	for _, name := range enabled {
		if _, ok := tool.LookupBuiltin(name); !ok {
			return fmt.Errorf("unknown built-in tool %q", name)
		}
	}
	if enabled != nil && len(enabled) == 0 {
		return nil
	}
	for _, candidate := range workspace.Tools(enabled...) {
		registry.Add(candidate)
	}
	return nil
}
