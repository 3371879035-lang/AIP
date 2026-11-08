package interaction

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestQueuedAttachmentIdentitySurvivesConsumptionAndRestart(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("preserve existing behavior"), 0600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: path, DisplayName: "Notes"}})
	if err != nil {
		t.Fatal(err)
	}
	newOwner := func() *ProviderDecider {
		d, err := NewPersistentProviderDecider(testutil.NewMock("unused"), root)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := newOwner()
	queue, ok := any(d).(interface {
		QueueInput(string, string, string, string, ...work.InputArtifact) error
	})
	if !ok {
		t.Fatal("work input cannot carry attachment identity")
	}
	if err := queue.QueueInput("c", "r", "i", "", inputs...); err != nil {
		t.Fatal(err)
	}
	if err := queue.QueueInput("c", "r", "i", "", inputs...); err != nil {
		t.Fatal(err)
	}
	changed := append([]work.InputArtifact(nil), inputs...)
	changed[0].DisplayName = "Changed"
	if err := queue.QueueInput("c", "r", "i", "", changed...); err == nil {
		t.Fatal("changed attachment retry accepted")
	}
	inputs[0].DisplayName = "caller mutation"
	d = newOwner()
	items, err := d.History("c")
	if err != nil || len(items) != 1 || len(items[0].Inputs) != 1 || items[0].Inputs[0].DisplayName != "Notes" {
		t.Fatalf("history=%+v err=%v", items, err)
	}
	var messages []provider.Message
	err = d.WithSession("c", func(session *agent.Session, _ func([]provider.Message) error) error {
		var err error
		messages, err = d.ReceiveInput(context.Background(), "c", "r", session.Snapshot())
		return err
	})
	encodedPath, _ := json.Marshal(path)
	if err != nil || len(messages) != 1 || !strings.Contains(messages[0].Content, string(encodedPath)) {
		t.Fatalf("messages=%+v err=%v", messages, err)
	}
	d = newOwner()
	owner, ok := any(d).(interface {
		WorkInputArtifacts(string, string) ([]work.InputArtifact, error)
	})
	if !ok {
		t.Fatal("no persisted attachment source")
	}
	got, err := owner.WorkInputArtifacts("c", "r")
	if err != nil || len(got) != 1 || got[0].SHA256 != inputs[0].SHA256 {
		t.Fatalf("inputs=%+v err=%v", got, err)
	}
	other, err := owner.WorkInputArtifacts("c", "other")
	if err != nil || len(other) != 0 {
		t.Fatalf("cross-run inputs=%+v err=%v", other, err)
	}
	transcript, _ := d.store.paths("c")
	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}
	d = newOwner()
	err = d.WithSession("c", func(session *agent.Session, _ func([]provider.Message) error) error {
		for _, message := range session.Snapshot() {
			if strings.Contains(message.Content, string(encodedPath)) {
				return nil
			}
		}
		t.Fatal("metadata recovery dropped consumed attachment identity")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
