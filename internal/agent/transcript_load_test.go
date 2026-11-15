package agent

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"reasonix/internal/provider"
)

func TestTranscriptLoadPreservesOffsetsAndSnapshotOwnership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	seed := NewSession("system")
	seed.Add(provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "pending", Name: "read_file", Arguments: `{"path":"input.txt"}`}}})
	seed.Add(provider.Message{Role: provider.RoleUser, Content: "current guidance"})
	if err := seed.SaveSnapshot(path); err != nil {
		t.Fatal(err)
	}
	want := seed.Snapshot()
	raw, err := LoadSessionTranscript(path)
	if err != nil || !reflect.DeepEqual(raw.Snapshot(), want) {
		t.Fatalf("stored offsets changed: %v", err)
	}
	if err := raw.SaveSnapshot(path); err != nil {
		t.Fatal(err)
	}
	stale, err := LoadSessionTranscript(path)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := LoadSession(path)
	if err != nil || legacy.Len() != len(want)+1 {
		t.Fatalf("legacy load no longer repairs incomplete calls: %v", err)
	}
	// Reading the repaired view must not change the stored transcript.
	again, err := LoadSessionTranscript(path)
	if err != nil || !reflect.DeepEqual(again.Snapshot(), want) {
		t.Fatalf("load wrote synthetic history: %v", err)
	}
	raw.Add(provider.Message{Role: provider.RoleAssistant, Content: "new report"})
	if err := raw.SaveSnapshot(path); err != nil {
		t.Fatal(err)
	}
	stale.Rewrite([]provider.Message{{Role: provider.RoleSystem, Content: "system"}, {Role: provider.RoleUser, Content: "stale replacement"}})
	if err := stale.SaveSnapshot(path); !errors.Is(err, ErrSessionSnapshotConflict) {
		t.Fatalf("stale transcript overwrote newer history: %v", err)
	}
	again, err = LoadSessionTranscript(path)
	if err != nil || !reflect.DeepEqual(again.Snapshot(), raw.Snapshot()) {
		t.Fatalf("new report was lost: %v", err)
	}
	if _, err := LoadSessionTranscript(filepath.Join(t.TempDir(), "missing.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("missing transcript error changed: %v", err)
	}
}

func TestTranscriptLoadMigratesLegacyContentWithoutFalseConflict(t *testing.T) {
	for _, change := range []string{"unchanged", "append", "trim"} {
		t.Run(change, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			seed := NewSession("system")
			seed.Add(provider.Message{Role: provider.RoleUser, Content: "display", ProviderContent: "model"})
			seed.Add(provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "pending", Name: "read_file", Arguments: `{}`}}})
			seed.Add(provider.Message{Role: provider.RoleUser, Content: "current guidance"})
			seed.Add(provider.Message{Role: provider.RoleAssistant, Content: "current report"})
			if err := seed.SaveSnapshot(path); err != nil {
				t.Fatal(err)
			}
			session, err := LoadSessionTranscript(path)
			if err != nil {
				t.Fatal(err)
			}
			stale, err := LoadSessionTranscript(path)
			if err != nil {
				t.Fatal(err)
			}
			messages := session.Snapshot()
			if len(messages) != seed.Len() || messages[1].Content != "model" || messages[1].RawContent != "display" || messages[1].ProviderContent != "" {
				t.Fatalf("legacy migration changed positions or lost content: %+v", messages)
			}
			switch change {
			case "append":
				session.Add(provider.Message{Role: provider.RoleUser, Content: "next guidance"})
			case "trim":
				session.Rewrite(messages[:len(messages)-1])
			}
			if err := session.SaveSnapshot(path); err != nil {
				t.Fatalf("owned snapshot falsely rejected: %v", err)
			}
			again, err := LoadSessionTranscript(path)
			if err != nil || !reflect.DeepEqual(again.Snapshot(), session.Snapshot()) {
				t.Fatalf("migrated transcript failed to round trip: %v", err)
			}
			stale.Rewrite([]provider.Message{{Role: provider.RoleSystem, Content: "system"}, {Role: provider.RoleUser, Content: "stale replacement"}})
			if err := stale.SaveSnapshot(path); !errors.Is(err, ErrSessionSnapshotConflict) {
				t.Fatalf("stale writer was not rejected: %v", err)
			}
		})
	}
}
