package native

import (
	"context"
	"encoding/json"
	"fmt"

	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/tool"
)

// wslPythonBashTool lets the continuous parent Agent use the same host-owned
// WSL Python contract as AIP preflight. It is intentionally a decorator over
// the ordinary bash tool: permission checks see the model's constrained
// python3.x request first, while the tool expands it only after approval.
type wslPythonBashTool struct {
	base          tool.Tool
	workspaceRoot string
}

func (t wslPythonBashTool) Name() string            { return t.base.Name() }
func (t wslPythonBashTool) Description() string     { return t.base.Description() }
func (t wslPythonBashTool) Schema() json.RawMessage { return t.base.Schema() }
func (t wslPythonBashTool) ReadOnly() bool          { return t.base.ReadOnly() }

func (t wslPythonBashTool) SnipHint() tool.SnipHint {
	if hint, ok := t.base.(tool.SnipHinter); ok {
		return hint.SnipHint()
	}
	return tool.SnipHint{Head: 40, Tail: 40, HeadChars: 8000, TailChars: 8000}
}

func (t wslPythonBashTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(args, &payload); err != nil {
		return t.base.Execute(ctx, args)
	}
	commandRaw, ok := payload["command"]
	if !ok {
		return t.base.Execute(ctx, args)
	}
	var command string
	if err := json.Unmarshal(commandRaw, &command); err != nil {
		return t.base.Execute(ctx, args)
	}
	wrapped, changed, err := aipruntime.WrapVersionedPythonCommandForWSL(command, t.workspaceRoot)
	if err != nil {
		return "", fmt.Errorf("AIP WSL Python bridge: %w", err)
	}
	if !changed {
		return t.base.Execute(ctx, args)
	}
	payload["command"], err = json.Marshal(wrapped)
	if err != nil {
		return "", fmt.Errorf("AIP WSL Python bridge: encode command: %w", err)
	}
	rewritten, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("AIP WSL Python bridge: encode arguments: %w", err)
	}
	return t.base.Execute(ctx, rewritten)
}
