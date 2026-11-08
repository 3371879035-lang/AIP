package execution_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/execution"
	"reasonix/internal/event"
	"reasonix/internal/provider"
)

func TestEngineInputHandoffPreservesWorkAndDoesNotReplaySupersededWrites(t *testing.T) {
	request, _ := newRequest(t)
	path := filepath.Join(t.TempDir(), "context.jsonl")
	session := agent.NewSession("AIP work")
	request.Session = session
	request.SaveMessages = func(messages []provider.Message) error {
		session.UpdateMessages(messages)
		return session.SaveSnapshot(path)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, consumed := false, false
	request.Sink = event.FuncSink(func(e event.Event) {
		if e.Kind == event.ToolResult && e.Tool.ID == "first" {
			ready = true
		}
	})
	request.ReceiveInput = func(_ context.Context, history []provider.Message) ([]provider.Message, error) {
		if !ready || consumed {
			return nil, nil
		}
		input := provider.Message{Role: provider.RoleUser, Content: "Leave the draft unchanged; put the report in revised.txt."}
		if err := request.SaveMessages(append(history, input)); err != nil {
			return nil, err
		}
		consumed = true
		cancel()
		return []provider.Message{input}, nil
	}
	model := testutil.NewMock("worker", testutil.Turn{ToolCalls: []provider.ToolCall{
		{ID: "first", Name: "write_file", Arguments: `{"path":"draft.txt","content":"preserve"}`},
		{ID: "obsolete", Name: "write_file", Arguments: `{"path":"draft.txt","content":"overwrite"}`},
	}})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(ctx, request)
	if err != nil || !consumed {
		t.Fatalf("input handoff not reached: %+v %v", result, err)
	}
	if err := execution.ValidateResult(request, result); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(request.Workspace, "draft.txt")); err != nil || string(data) != "preserve" {
		t.Fatalf("superseded write ran: %q %v", data, err)
	}
	actions, outputs := 0, 0
	for _, fact := range result.Facts {
		if fact.ToolAction != nil {
			actions++
		}
		if fact.ToolResult != nil {
			outputs++
		}
	}
	if actions != 1 || outputs != 1 {
		t.Fatalf("actions=%d outputs=%d; want only the first write", actions, outputs)
	}
	restored, err := agent.LoadSessionTranscript(path)
	if err != nil {
		t.Fatal(err)
	}
	request.Session, request.Sink, request.ReceiveInput = restored, nil, nil
	request.SaveMessages = func(messages []provider.Message) error {
		restored.UpdateMessages(messages)
		return restored.SaveSnapshot(path)
	}
	model = testutil.NewMock("resumed",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "revised", Name: "write_file", Arguments: `{"path":"revised.txt","content":"report"}`}}},
		testutil.Turn{Text: "Created revised.txt and preserved the draft."},
	)
	engine, err = execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, message := range model.Requests()[0].Messages {
		if message.Role == provider.RoleUser && strings.Contains(message.Content, "Leave the draft unchanged") {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("recovered input occurrences = %d", seen)
	}
	for file, expected := range map[string]string{"draft.txt": "preserve", "revised.txt": "report"} {
		if data, err := os.ReadFile(filepath.Join(request.Workspace, file)); err != nil || string(data) != expected {
			t.Fatalf("file %s = %q %v", file, data, err)
		}
	}
}
