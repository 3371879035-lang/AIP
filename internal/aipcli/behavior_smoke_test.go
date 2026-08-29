//go:build aipdev

package aipcli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/behaviorfixture"
	"reasonix/internal/config"
)

func TestBehaviorSmokeResolvesFrozenModelIdentityFromReasonixConfig(t *testing.T) {
	cfg := &config.Config{Providers: []config.ProviderEntry{{
		Name: "deepseek-flash", ChatURL: "https://api.deepseek.example/chat", Model: "deepseek-v4-flash",
	}}}
	identity, err := behaviorModelIdentityFromConfig(cfg, behaviorSmokeOptions{worker: "reasonix", model: "deepseek-v4-flash"})
	if err != nil {
		t.Fatal(err)
	}
	if identity.Provider != "deepseek-flash" || identity.Model != "deepseek-v4-flash" || identity.Endpoint != "https://api.deepseek.example/chat" {
		t.Fatalf("identity = %#v", identity)
	}
	if mock, err := behaviorModelIdentityFromConfig(nil, behaviorSmokeOptions{worker: "mock", model: "deepseek-v4-flash"}); err != nil || mock.Model != "deepseek-v4-flash" || mock.Provider != "" {
		t.Fatalf("mock identity = %#v err=%v", mock, err)
	}
}

func TestParseBehaviorSmokeOptionsAcceptsControlledCases(t *testing.T) {
	var stderr bytes.Buffer
	options, code := parseBehaviorSmokeOptions([]string{"web", "--worker", "mock", "--budget-cny", "0.50"}, &stderr)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if options.kind != behaviorfixture.Web || options.worker != "mock" || options.model != "deepseek-v4-flash" || options.budget.Amount != 0.50 || options.budget.Currency != "CNY" {
		t.Fatalf("options = %+v", options)
	}
}

func TestListEvidenceFilesExcludesInternalGitState(t *testing.T) {
	root := t.TempDir()
	for path, content := range map[string]string{
		"receipt.json":                 "{}",
		"validation/.git/HEAD":         "ref: refs/heads/main",
		"validation/.git/objects/a/01": "object",
		"validation/result.json":       "{}",
	} {
		target := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"receipt.json", "validation/result.json"}
	if got := listEvidenceFiles(root); !reflect.DeepEqual(got, want) {
		t.Fatalf("evidence files = %v, want %v", got, want)
	}
}

func TestBehaviorExperimentPathLeavesRoomForWindowsGitInternals(t *testing.T) {
	home := filepath.Join(`C:\Users\student\AppData\Roaming`, strings.Repeat("a", 48))
	root := behaviorExperimentRoot(
		home,
		time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC),
		behaviorfixture.Windows,
		"reasonix",
		strings.Repeat("f", 32),
	)
	deepest := filepath.Join(root, "s", "aip", "p", "aip-sessions", "20260716T120000.000Z-12345678", "workspace", ".git", "hooks", "applypatch-msg.sample")
	if len(deepest) >= 240 {
		t.Fatalf("behavior experiment path leaves too little Windows path headroom: %d %s", len(deepest), deepest)
	}
}

func TestParseBehaviorSmokeOptionsRejectsUnknownCaseAndWorker(t *testing.T) {
	for _, args := range [][]string{
		{"desktop", "--worker", "mock"},
		{"web", "--worker", "uncontrolled"},
	} {
		var stderr bytes.Buffer
		if _, code := parseBehaviorSmokeOptions(args, &stderr); code == 0 {
			t.Fatalf("args %v unexpectedly accepted", args)
		}
	}
}

func TestBehaviorExperimentSourceIntegrityRejectsWriteback(t *testing.T) {
	if err := requireUnchangedSource("before", "after"); err == nil {
		t.Fatal("source hash change was not rejected")
	}
	if err := requireUnchangedSource("same", "same"); err != nil {
		t.Fatalf("equal source hashes rejected: %v", err)
	}
}
