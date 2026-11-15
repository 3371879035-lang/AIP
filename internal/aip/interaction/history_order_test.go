package interaction

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestInputPositionsGroupWithoutChangingQueue(t *testing.T) {
	state := conversationState{WorkInputs: []workInput{
		{AfterTurn: 2, Text: "a"}, {AfterTurn: 0, Text: "b"},
		{AfterTurn: 2, Text: "c"}, {AfterTurn: 1, Text: "d", Consumed: true},
	}}
	want := map[uint64][]int{0: {1}, 1: {3}, 2: {0, 2}}
	if got := state.inputPositions(); !reflect.DeepEqual(got, want) {
		t.Fatalf("positions=%v, want=%v", got, want)
	}
}

func TestHistoryAndRebuildPreserveInputPlacement(t *testing.T) {
	state := newConversationState("conversation")
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("turn-%d", i)
		if err := state.commit(Request{RequestID: id, TurnID: id, UserInput: id}, "model-"+id,
			Result{Disposition: Chat, Message: "reply-" + id}); err != nil {
			t.Fatal(err)
		}
	}
	// Persisted metadata permits inputs to be interleaved across positions.
	state.WorkInputs = []workInput{
		{RequestID: "last", RunID: "r", Text: "last", AfterTurn: 3, Consumed: true},
		{RequestID: "first", RunID: "r", Text: "first", AfterTurn: 0, Consumed: true},
		{RequestID: "pending", RunID: "r", Text: "pending", AfterTurn: 1},
		{RequestID: "middle", RunID: "other", Text: "middle", AfterTurn: 1, Consumed: true},
		{RequestID: "middle-again", RunID: "r", Text: "middle-again", AfterTurn: 1, Consumed: true},
	}
	state.WorkInputs[3].Inputs = []work.InputArtifact{{
		ID: "input-0001", Path: filepath.Join(t.TempDir(), "report.docx"),
		DisplayName: "report.docx", SHA256: "sha256:" + strings.Repeat("a", 64),
	}}
	before := append([]workInput(nil), state.WorkInputs...)
	store, err := newConversationStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, restored, err := store.rebuild(nil, state)
	if err != nil {
		t.Fatal(err)
	}
	d := &ProviderDecider{conversations: map[string]*conversationRuntime{
		"conversation": {loaded: true, state: restored, session: session},
	}}
	checkHistory := func() {
		t.Helper()
		history, err := d.History("conversation")
		if err != nil {
			t.Fatal(err)
		}
		var ids, pending []string
		for _, item := range history {
			ids = append(ids, item.RequestID)
			if item.PendingInput {
				pending = append(pending, item.RequestID)
			}
		}
		want := []string{"first", "turn-1", "pending", "middle", "middle-again", "turn-2", "turn-3", "last"}
		if !reflect.DeepEqual(ids, want) || !reflect.DeepEqual(pending, []string{"pending"}) {
			t.Fatalf("history order=%v pending=%v", ids, pending)
		}
		if len(history[3].Inputs) != 1 || history[3].Inputs[0].DisplayName != "report.docx" {
			t.Fatal("history lost or aliased attachment metadata")
		}
		history[3].Inputs[0].DisplayName = "mutated public copy"
	}
	checkHistory()
	checkHistory()
	// Force the normal load path to rebuild an existing truncated transcript.
	session.Rewrite(session.Snapshot()[:1])
	transcriptPath, _ := store.paths("conversation")
	if err := session.SaveSnapshot(transcriptPath); err != nil {
		t.Fatal(err)
	}
	loaded, loadedState, err := store.load("conversation")
	if err != nil {
		t.Fatal(err)
	}
	d.conversations["conversation"] = &conversationRuntime{loaded: true, state: loadedState, session: loaded}
	checkHistory()
	var userMessages []string
	for _, message := range loaded.Snapshot() {
		if message.Role == provider.RoleUser {
			userMessages = append(userMessages, message.Content)
		}
	}
	want := []string{"first", "model-turn-1", state.WorkInputs[3].modelText(), "middle-again", "model-turn-2", "model-turn-3", "last"}
	if !reflect.DeepEqual(userMessages, want) {
		t.Fatalf("rebuilt model inputs=%v", userMessages)
	}
	if !reflect.DeepEqual(state.WorkInputs, before) {
		t.Fatal("projection changed input order or consumption")
	}
}

func BenchmarkHistoryWithInterleavedInputs(b *testing.B) {
	for _, count := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			state := newConversationState("conversation")
			for i := 0; i < count; i++ {
				state.Turns = append(state.Turns, committedTurn{Sequence: uint64(i + 1)})
				state.WorkInputs = append(state.WorkInputs, workInput{AfterTurn: uint64(i), Text: "guidance"})
			}
			d := &ProviderDecider{conversations: map[string]*conversationRuntime{
				"conversation": {loaded: true, state: state},
			}}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, err := d.History("conversation"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
