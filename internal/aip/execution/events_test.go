package execution

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"reasonix/internal/event"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

func newTestEventFacts(t *testing.T) *eventFacts {
	t.Helper()
	root := t.TempDir()
	registry := tool.NewRegistry()
	for _, registered := range (builtin.Workspace{Dir: root}).Tools("write_file", "read_file", "bash") {
		registry.Add(registered)
	}
	return newEventFacts(root, processBoundaryFacts{}, registry)
}

func TestEventFactsReleaseCompletedDispatchesWithoutLosingFacts(t *testing.T) {
	for _, name := range []string{"write_file", "read_file", "bash", "unregistered"} {
		t.Run(name, func(t *testing.T) {
			sink := newTestEventFacts(t)
			var want []Fact
			for i := 0; i < 128; i++ {
				id := fmt.Sprint(i)
				path := filepath.Join(sink.workspace, "result.txt")
				sink.Emit(event.Event{Kind: event.ToolDispatch, Tool: event.Tool{ID: id, Name: name, Args: `{"path":"result.txt"}`}})
				if name != "write_file" && len(sink.dispatch) != 0 {
					t.Fatal("non-file-writer retained unused correlation metadata")
				}
				sink.Emit(event.Event{Kind: event.ToolResult, Tool: event.Tool{ID: id, Name: name, Output: "ok"}})
				result := NewToolResultFact(name, "ok", nil)
				result.ToolResult.Complete = true
				want = append(want, NewToolActionFact(name, path), result)
				if name == "write_file" {
					want = append(want, NewFileChangeFact(path, "write completed"))
				}
			}
			if got := sink.result(sink.workspace); !reflect.DeepEqual(got.Facts, want) {
				t.Fatal("tool history or file-change facts were lost or invented")
			}
			if len(sink.dispatch) != 0 {
				t.Fatalf("retained %d completed dispatches", len(sink.dispatch))
			}
		})
	}
}

func TestEventFactsKeepPendingWritesUntilTheirOwnResult(t *testing.T) {
	sink := newTestEventFacts(t)
	for _, id := range []string{"first", "second"} {
		sink.Emit(event.Event{Kind: event.ToolDispatch, Tool: event.Tool{
			ID: id, Name: "write_file", Args: fmt.Sprintf(`{"path":%q}`, id), FileDiff: event.FileDiff{Diff: "change " + id},
		}})
	}
	for _, update := range []event.Tool{
		{ID: "first", Name: "write_file", Partial: true},
		{ID: "first", Name: "write_file", Refreshed: true},
	} {
		sink.Emit(event.Event{Kind: event.ToolDispatch, Tool: update})
	}
	sink.Emit(event.Event{Kind: event.ToolResult, Tool: event.Tool{ID: "second", Name: "write_file", Err: "denied"}})
	if len(sink.dispatch) != 1 {
		t.Errorf("want only the unfinished dispatch, got %d", len(sink.dispatch))
	}
	sink.Emit(event.Event{Kind: event.ToolResult, Tool: event.Tool{ID: "first", Name: "write_file", Output: "ok"}})
	first := filepath.Join(sink.workspace, "first")
	want := []Fact{
		NewToolActionFact("write_file", first),
		NewToolActionFact("write_file", filepath.Join(sink.workspace, "second")),
		NewToolResultFact("write_file", "", fmt.Errorf("denied")),
		NewToolResultFact("write_file", "ok", nil),
		NewFileChangeFact(first, "change first"),
	}
	want[2].ToolResult.Complete, want[3].ToolResult.Complete = true, true
	if !reflect.DeepEqual(sink.result("").Facts, want) {
		t.Fatal("interleaved results changed the file association or failure evidence")
	}
	if len(sink.dispatch) != 0 {
		t.Fatal("finished or denied write still retained")
	}
}

func TestEventFactsRetainOutputCompletenessAndObservedExit(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		for _, exited := range []bool{false, true} {
			sink := newTestEventFacts(t)
			sink.Emit(event.Event{Kind: event.ToolResult, Tool: event.Tool{Name: "bash", Output: "actual output", Err: "failure", Truncated: truncated, ExitObserved: exited}})
			result := sink.facts[0].ToolResult
			if result.Complete == truncated || result.ExitObserved != exited || result.Error != "failure" {
				t.Fatalf("runtime observation lost: %+v", result)
			}
		}
	}
}
