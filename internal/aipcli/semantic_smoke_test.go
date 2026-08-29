//go:build aipdev

package aipcli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/fileadvisorfixture"
	"reasonix/internal/config"
	"reasonix/internal/event"
)

func TestSemanticSmokeResolvesFrozenModelIdentityFromReasonixConfig(t *testing.T) {
	cfg := &config.Config{Providers: []config.ProviderEntry{{
		Name: "deepseek-flash", BaseURL: "https://api.deepseek.example", Model: "deepseek-v4-flash",
	}}}
	identity, err := semanticModelIdentityFromConfig(cfg, "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	if identity.Provider != "deepseek-flash" || identity.Model != "deepseek-v4-flash" || identity.Endpoint != "https://api.deepseek.example" {
		t.Fatalf("identity = %#v", identity)
	}
}

func TestParseSemanticSmokeOptions(t *testing.T) {
	var stderr bytes.Buffer
	options, code := parseSemanticSmokeOptions([]string{
		"file-advisor", "--profile", "foundational", "--worker", "aider", "--budget-cny", "2.00",
	}, &stderr)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if options.profile != fileadvisorfixture.Foundational || options.worker != "aider" || options.budget.Amount != 2 || options.budget.Currency != "CNY" {
		t.Fatalf("options = %+v", options)
	}
}

func TestReadSemanticGraphInstanceLoadsFrozenTaskIdentity(t *testing.T) {
	dir := t.TempDir()
	data := []byte(`{"frozen_task_hash":"frozen-task","execution_hash":"execution"}`)
	if err := os.WriteFile(filepath.Join(dir, "graph-state.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	got := readSemanticGraphInstance(dir)
	if got.FrozenTaskHash != "frozen-task" || got.ExecutionHash != "execution" {
		t.Fatalf("graph instance = %#v", got)
	}
	if empty := readSemanticGraphInstance(filepath.Join(dir, "missing")); empty.FrozenTaskHash != "" || empty.ExecutionHash != "" {
		t.Fatalf("missing graph state = %#v", empty)
	}
}

func TestSemanticExperimentPathLeavesRoomForWindowsGitInternals(t *testing.T) {
	home := filepath.Join(`C:\Users\student\AppData\Roaming`, strings.Repeat("a", 48))
	root := semanticExperimentRoot(home, time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC), fileadvisorfixture.Foundational, "reasonix", strings.Repeat("f", 32))
	deepest := filepath.Join(root, "s", "aip", "p", "aip-sessions", "20260716T120000.000Z-12345678", "workspace", ".git", "hooks", "applypatch-msg.sample")
	if len(deepest) >= 240 {
		t.Fatalf("semantic experiment path leaves too little Windows path headroom: %d %s", len(deepest), deepest)
	}
}

func TestSemanticSmokeRejectsUnknownCaseProfileAndWorker(t *testing.T) {
	for _, args := range [][]string{
		{"memory-cleaner"},
		{"file-advisor", "--profile", "magical"},
		{"file-advisor", "--worker", "uncontrolled"},
	} {
		var stderr bytes.Buffer
		if _, code := parseSemanticSmokeOptions(args, &stderr); code == 0 {
			t.Fatalf("args %v unexpectedly accepted", args)
		}
	}
}

func TestSemanticExperimentAnswersValueQuestionsAndUsesFirstControlChoice(t *testing.T) {
	questions := []event.AskQuestion{
		{ID: "unknown-visible-outcome"},
		{ID: "unknown-boundary"},
		{ID: "unknown-privacy"},
		{ID: "unknown-acceptance"},
		{ID: "aip-result", Options: []event.AskOption{{Label: "keep isolated"}, {Label: "write back"}}},
	}
	answers, err := semanticExperimentAsk(context.Background(), questions)
	if err != nil {
		t.Fatal(err)
	}
	if len(answers) != len(questions) || answers[0].Selected[0] == "" || answers[1].Selected[0] == "" || answers[2].Selected[0] == "" || answers[3].Selected[0] == "" || answers[4].Selected[0] != "keep isolated" {
		t.Fatalf("answers = %#v", answers)
	}
	for _, expected := range []string{"age_days", "365 days", "manual review", "old important file kept"} {
		found := false
		for _, answer := range answers[:4] {
			if strings.Contains(answer.Selected[0], expected) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("guided fixture omitted frozen behavior %q: %#v", expected, answers)
		}
	}
}
