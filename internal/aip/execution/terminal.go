package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"reasonix/internal/tool"
)

// observedProcessTool preserves the mature shell implementation while moving
// process evidence to the actual execution boundary, after Authority allows
// the call. A dispatched-but-denied request therefore cannot look like a
// process that started.
type observedProcessTool struct {
	tool.Tool
	snip  tool.SnipHint
	facts *eventFacts
}

func observeProcessExecution(candidate tool.Tool, facts *eventFacts) (tool.Tool, error) {
	hinter, ok := candidate.(tool.SnipHinter)
	if !ok {
		return nil, fmt.Errorf("AIP process capability does not expose output retention metadata")
	}
	return observedProcessTool{Tool: candidate, snip: hinter.SnipHint(), facts: facts}, nil
}

func (t observedProcessTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var call struct {
		Command    string `json:"command"`
		Background bool   `json:"run_in_background"`
	}
	if json.Unmarshal(args, &call) != nil || strings.TrimSpace(call.Command) == "" {
		return t.Tool.Execute(ctx, args)
	}
	t.facts.recordProcessBoundary(strings.TrimSpace(call.Command))
	output, err := t.Tool.Execute(ctx, args)
	if err == nil && !call.Background {
		t.facts.foregroundSucceeded = true
	}
	return output, err
}

func (t observedProcessTool) SnipHint() tool.SnipHint { return t.snip }

var _ tool.Tool = observedProcessTool{}
var _ tool.SnipHinter = observedProcessTool{}
