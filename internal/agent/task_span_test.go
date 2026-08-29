package agent

import (
	"context"
	"encoding/json"
	"testing"

	"reasonix/internal/event"
	"reasonix/internal/tool"
)

type taskSpanGate struct{}

func (taskSpanGate) Check(context.Context, string, json.RawMessage, bool) (bool, string, error) {
	return true, "", nil
}

func TestNewTaskSpanAgentDoesNotMutateParentAuthority(t *testing.T) {
	parentTools := tool.NewRegistry()
	taskTools := tool.NewRegistry()
	parentGate := taskSpanGate{}
	taskGate := taskSpanGate{}
	parent := New(nil, parentTools, NewSession("parent"), Options{Gate: parentGate, DeliveryProfile: true}, event.Discard)

	span := parent.NewTaskSpanAgent(taskTools, taskGate, event.Discard, false)
	if span == nil {
		t.Fatal("NewTaskSpanAgent() = nil")
	}
	if parent.tools != parentTools || parent.gate != parentGate || !parent.deliveryProfile {
		t.Fatal("parent authority changed while creating a task span")
	}
	if span.tools != taskTools || span.gate != taskGate || span.deliveryProfile {
		t.Fatal("task span did not retain its construction-time authority")
	}
	if span.session != parent.session {
		t.Fatal("task span did not retain the parent conversation session")
	}
}
