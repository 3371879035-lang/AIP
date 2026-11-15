package work_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/work"
)

func TestBaselineDecodingPreservesSealedCandidateRecovery(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "result.txt"), []byte("original result"), 0o600); err != nil {
		t.Fatal(err)
	}
	governor, run, attempt := newRunningAttempt(t, "baseline-decode")
	factory := work.NewCandidateFactory()
	candidate, err := factory.Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := governor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(run.CandidateWorkspaceRoot(), "candidates", run.ID(), "baseline.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var extended map[string]json.RawMessage
	if err := json.Unmarshal(data, &extended); err != nil {
		t.Fatal(err)
	}
	extended["unexpected"] = json.RawMessage(`true`)
	unknown, err := json.Marshal(extended)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, content string
		valid         bool
	}{
		{"original", string(data), true},
		{"whitespace", " \n" + string(data) + "\t\r\n", true},
		{"unknown field", string(unknown), false},
		{"second object", string(data) + `{}`, false},
		{"second null", string(data) + `null`, false},
		{"trailing garbage", string(data) + `!`, false},
		{"truncated", strings.TrimSuffix(strings.TrimSpace(string(data)), "}"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(manifestPath, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			restored, err := factory.RestoreSealed(run, sealed)
			if tc.valid {
				if err != nil || restored.ID() != candidate.ID() || restored.SourceHash() != candidate.SourceHash() || restored.WorkspacePath() != candidate.WorkspacePath() {
					t.Fatalf("sealed candidate did not survive recovery: %+v, %v", restored, err)
				}
			} else if err == nil {
				t.Fatal("invalid baseline was accepted")
			}
			stored, err := os.ReadFile(manifestPath)
			if err != nil || string(stored) != tc.content {
				t.Fatalf("recovery overwrote baseline identity: %v", err)
			}
			for _, path := range []string{filepath.Join(source, "result.txt"), filepath.Join(candidate.WorkspacePath(), "result.txt")} {
				stored, err := os.ReadFile(path)
				if err != nil || string(stored) != "original result" {
					t.Fatalf("recovery changed work at %s: %v", path, err)
				}
			}
		})
	}
}
