package execution

import (
	"context"
	"encoding/json"
	"fmt"

	"reasonix/internal/tool"
)

// observedProcessTool preserves the mature shell implementation while moving
// process evidence to the actual execution boundary, after Authority allows
// the call. A dispatched-but-denied request therefore cannot look like a
// process that started.
type observedProcessTool struct {
	tool.Tool
	snip    tool.SnipHint
	observe func(string)
}

func observeProcessExecution(candidate tool.Tool, observe func(string)) (tool.Tool, error) {
	hinter, ok := candidate.(tool.SnipHinter)
	if !ok {
		return nil, fmt.Errorf("AIP process capability does not expose output retention metadata")
	}
	return observedProcessTool{Tool: candidate, snip: hinter.SnipHint(), observe: observe}, nil
}

func (t observedProcessTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if command := commandFromArgs(string(args)); command != "" && t.observe != nil {
		t.observe(command)
	}
	return t.Tool.Execute(ctx, args)
}

func (t observedProcessTool) SnipHint() tool.SnipHint { return t.snip }

var _ tool.Tool = observedProcessTool{}
var _ tool.SnipHinter = observedProcessTool{}
