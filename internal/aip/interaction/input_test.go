package interaction

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

type inputOwner interface {
	QueueInput(string, string, string, string, ...work.InputArtifact) error
	ReceiveInput(context.Context, string, string, []provider.Message) ([]provider.Message, error)
	HasPendingInput(string, string) (bool, error)
}

func TestWorkInputIdlePollDoesNotCopyHistory(t *testing.T) {
	for _, consumed := range []bool{false, true} {
		name := "pending-other-run"
		runID := "other"
		if consumed {
			name = "already-consumed"
			runID = "current"
		}
		t.Run(name, func(t *testing.T) {
			runtime := &conversationRuntime{}
			runtime.state.WorkInputs = make([]workInput, 1024)
			for i := range runtime.state.WorkInputs {
				runtime.state.WorkInputs[i] = workInput{RunID: runID, Text: "preserved", Consumed: consumed}
			}
			d := &ProviderDecider{}
			allocs := testing.AllocsPerRun(100, func() {
				messages, err := d.receiveInput(runtime, "current", nil)
				if err != nil || messages != nil {
					t.Fatalf("idle poll returned input: %v %v", messages, err)
				}
			})
			if allocs != 0 {
				t.Fatalf("idle poll allocated %.0f times without consuming input", allocs)
			}
			for _, input := range runtime.state.WorkInputs {
				if input.RunID != runID || input.Text != "preserved" || input.Consumed != consumed {
					t.Fatalf("idle poll changed input: %+v", input)
				}
			}
		})
	}
}

func TestQueueInputRejectsStaleTranscriptAndReloads(t *testing.T) {
	root := t.TempDir()
	owner := func() *ProviderDecider {
		d, err := NewPersistentProviderDecider(testutil.NewMock("unused"), root)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	stale := owner()
	if err := stale.QueueInput("c", "r", "seed", "first guidance"); err != nil {
		t.Fatal(err)
	}
	first := owner()
	if err := first.WithSession("c", func(session *agent.Session, _ func([]provider.Message) error) error {
		_, err := first.ReceiveInput(context.Background(), "c", "r", session.Snapshot())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := stale.QueueInput("c", "r", "next", "second guidance"); !errors.Is(err, agent.ErrSessionSnapshotConflict) {
		t.Fatalf("queue did not reject stale transcript: %v", err)
	}
	if err := stale.QueueInput("c", "r", "next", "second guidance"); err != nil {
		t.Fatalf("queue did not reload after stale save: %v", err)
	}
	reloaded := owner()
	if err := reloaded.WithSession("c", func(session *agent.Session, _ func([]provider.Message) error) error {
		history := session.Snapshot()
		if len(history) == 0 || history[len(history)-1].Content != "first guidance" {
			t.Fatalf("consumed input lost: %+v", history)
		}
		messages, err := reloaded.ReceiveInput(context.Background(), "c", "r", history)
		if err != nil || len(messages) != 1 || messages[0].Content != "second guidance" {
			t.Fatalf("retry lost or duplicated input: %+v %v", messages, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestReceiveInputDoesNotBuildIntermediateTranscript(t *testing.T) {
	history := make([]provider.Message, 512, 513)
	history[0] = provider.Message{Role: provider.RoleUser, Content: "original"}
	history[:cap(history)][512] = provider.Message{Role: provider.RoleAssistant, Content: "reserved"}
	runtime := &conversationRuntime{session: agent.NewSession("system")}
	runtime.state.WorkInputs = []workInput{{RunID: "r", Text: "guidance"}}
	d := &ProviderDecider{}
	allocs := testing.AllocsPerRun(100, func() {
		runtime.session.Replace(history)
		runtime.state.WorkInputs[0].Consumed = false
		messages, err := d.receiveInput(runtime, "r", history)
		if err != nil || len(messages) != 1 || messages[0].Content != "guidance" {
			t.Fatalf("consume input: %+v %v", messages, err)
		}
	})
	t.Logf("receive input allocations: %.0f", allocs)
	if allocs > 5 {
		t.Fatalf("consumption allocated an intermediate transcript: %.0f", allocs)
	}
	if history[:cap(history)][512].Content != "reserved" {
		t.Fatal("consumption overwrote caller's backing array")
	}
	history[0].Content = "caller changed"
	saved := runtime.session.Snapshot()
	if len(saved) != 513 || saved[0].Content != "original" || saved[512].Content != "guidance" {
		t.Fatal("consumed transcript lost history or shared caller's slice")
	}
}

func TestWorkInputConsumptionFailureDoesNotAcknowledgeOrDuplicate(t *testing.T) {
	root := t.TempDir()
	d, err := NewPersistentProviderDecider(testutil.NewMock("unused"), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.QueueInput("c", "r", "input", "preserve-this"); err != nil {
		t.Fatal(err)
	}
	err = d.WithSession("c", func(session *agent.Session, _ func([]provider.Message) error) error {
		_, metadata := d.store.paths("c")
		data, err := os.ReadFile(metadata)
		if err != nil {
			return err
		}
		if err := os.Remove(metadata); err != nil {
			return err
		}
		if err := os.Mkdir(metadata, 0700); err != nil {
			return err
		}
		inputs, saveErr := d.ReceiveInput(context.Background(), "c", "r", session.Snapshot())
		if saveErr == nil || len(inputs) != 0 {
			t.Fatalf("failed commit acknowledged: %v %v", inputs, saveErr)
		}
		runtime := d.conversation("c")
		runtime.mu.Lock()
		pending := len(runtime.state.WorkInputs) == 1 && !runtime.state.WorkInputs[0].Consumed
		runtime.mu.Unlock()
		if !pending {
			t.Fatal("failed commit consumed live input")
		}
		if err := os.Remove(metadata); err != nil {
			return err
		}
		return os.WriteFile(metadata, data, 0600)
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err = NewPersistentProviderDecider(testutil.NewMock("unused"), root)
	if err != nil {
		t.Fatal(err)
	}
	if pending, err := d.HasPendingInput("c", "r"); err != nil || !pending {
		t.Fatalf("lost uncommitted input: %v %v", pending, err)
	}
	err = d.WithSession("c", func(session *agent.Session, _ func([]provider.Message) error) error {
		for _, m := range session.Snapshot() {
			if m.Content == "preserve-this" {
				t.Fatal("uncommitted transcript tail survived")
			}
		}
		inputs, err := d.ReceiveInput(context.Background(), "c", "r", session.Snapshot())
		if len(inputs) != 1 {
			t.Fatalf("retry input=%v", inputs)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRejectedWorkInputCannotRideOnLaterToolSave(t *testing.T) {
	d, err := NewPersistentProviderDecider(testutil.NewMock("unused"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = d.WithSession("c", func(session *agent.Session, save func([]provider.Message) error) error {
		if err := save(session.Snapshot()); err != nil {
			return err
		}
		_, metadata := d.store.paths("c")
		data, err := os.ReadFile(metadata)
		if err != nil {
			return err
		}
		if err := os.Remove(metadata); err != nil {
			return err
		}
		if err := os.Mkdir(metadata, 0700); err != nil {
			return err
		}
		if err := d.QueueInput("c", "r", "rejected", "must-not-arrive"); err == nil {
			t.Fatal("fault did not reject queue append")
		}
		if err := os.Remove(metadata); err != nil {
			return err
		}
		if err := os.WriteFile(metadata, data, 0600); err != nil {
			return err
		}
		if err := save(append(session.Snapshot(), provider.Message{Role: provider.RoleAssistant, Content: "tool finished"})); err != nil {
			return err
		}
		pending, err := d.HasPendingInput("c", "r")
		if pending {
			t.Fatal("failed queue append became durable through tool save")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWorkInputIsDurableOrderedAndConsumedOnce(t *testing.T) {
	root := t.TempDir()
	newOwner := func() (*ProviderDecider, inputOwner) {
		d, err := NewPersistentProviderDecider(testutil.NewMock("unused"), root)
		if err != nil {
			t.Fatal(err)
		}
		owner, ok := any(d).(inputOwner)
		if !ok {
			t.Fatal("conversation owner has no durable work input path")
		}
		return d, owner
	}
	d, owner := newOwner()
	for _, id := range []string{"one", "two", "one"} {
		if err := owner.QueueInput("conversation", "run", id, "guidance-"+id); err != nil {
			t.Fatal(err)
		}
	}
	if err := owner.QueueInput("conversation", "run", "one", "changed"); err == nil {
		t.Fatal("conflicting retry accepted")
	}
	d, owner = newOwner()
	if pending, err := owner.HasPendingInput("conversation", "run"); err != nil || !pending {
		t.Fatalf("pending=%v err=%v", pending, err)
	}
	err := d.WithSession("conversation", func(session *agent.Session, _ func([]provider.Message) error) error {
		inputs, err := owner.ReceiveInput(context.Background(), "conversation", "other-run", session.Snapshot())
		if err != nil || len(inputs) != 0 {
			t.Fatalf("cross-run input leaked: %v %v", inputs, err)
		}
		inputs, err = owner.ReceiveInput(context.Background(), "conversation", "run", session.Snapshot())
		if err != nil || len(inputs) != 2 || inputs[0].Content != "guidance-one" || inputs[1].Content != "guidance-two" {
			t.Fatalf("inputs=%v err=%v", inputs, err)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	d, owner = newOwner()
	if pending, err := owner.HasPendingInput("conversation", "run"); err != nil || pending {
		t.Fatalf("input replayed: pending=%v err=%v", pending, err)
	}
	if err := owner.QueueInput("conversation", "run", "one", "guidance-one"); err != nil {
		t.Fatal(err)
	}
	err = d.WithSession("conversation", func(session *agent.Session, _ func([]provider.Message) error) error {
		for _, text := range []string{"guidance-one", "guidance-two"} {
			count := 0
			for _, m := range session.Snapshot() {
				if m.Role == provider.RoleUser && m.Content == text {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("%s occurrences=%d", text, count)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	items, err := d.History("conversation")
	if err != nil || len(items) != 2 || !strings.Contains(items[0].UserInput, "guidance-one") {
		t.Fatalf("input missing from public history: %v %v", items, err)
	}
}
