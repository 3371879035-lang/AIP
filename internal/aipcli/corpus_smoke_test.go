//go:build aipdev

package aipcli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/corpusfixture"
	"reasonix/internal/aip/selfhostfixture"
	"reasonix/internal/config"
)

func TestCorpusSmokeResolvesFrozenModelIdentityFromReasonixConfig(t *testing.T) {
	cfg := &config.Config{Providers: []config.ProviderEntry{{
		Name: "deepseek-flash", BaseURL: "https://api.deepseek.example", Model: "deepseek-v4-flash",
	}}}
	identity, err := corpusModelIdentityFromConfig(cfg, corpusSmokeOptions{worker: "reasonix", model: "deepseek-v4-flash"})
	if err != nil {
		t.Fatal(err)
	}
	if identity.Provider != "deepseek-flash" || identity.Model != "deepseek-v4-flash" || identity.Endpoint != "https://api.deepseek.example" {
		t.Fatalf("identity = %#v", identity)
	}
	if mock, err := corpusModelIdentityFromConfig(nil, corpusSmokeOptions{worker: "mock", model: "deepseek-v4-flash"}); err != nil || mock.Model != "deepseek-v4-flash" || mock.Provider != "" {
		t.Fatalf("mock identity = %#v err=%v", mock, err)
	}
}

func TestParseCorpusSmokeOptions(t *testing.T) {
	var stderr bytes.Buffer
	options, code := parseCorpusSmokeOptions([]string{
		string(corpusfixture.CSRF), "--worker", "aider", "--budget-cny", "0.30", "--aider-bin", `D:\tools\aider.exe`, "--frozen-support",
	}, &stderr)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if options.caseID != string(corpusfixture.CSRF) || options.worker != "aider" || options.budget.Amount != 0.30 || options.budget.Currency != "CNY" || !options.frozenSupport {
		t.Fatalf("options = %+v", options)
	}
}

func TestParseCorpusSmokeAcceptsDevelopmentOnlySelfHostCase(t *testing.T) {
	var stderr bytes.Buffer
	options, code := parseCorpusSmokeOptions([]string{selfhostfixture.CaseID, "--worker", "mock"}, &stderr)
	if code != 0 || options.caseID != selfhostfixture.CaseID {
		t.Fatalf("code=%d options=%+v stderr=%s", code, options, stderr.String())
	}
}

func TestCorpusSmokeRejectsUnknownOrExtraArguments(t *testing.T) {
	for _, args := range [][]string{
		{"unknown-case"},
		{string(corpusfixture.CSRF), "--worker", "uncontrolled"},
		{string(corpusfixture.CSRF), "unexpected"},
	} {
		var stderr bytes.Buffer
		if _, code := parseCorpusSmokeOptions(args, &stderr); code == 0 {
			t.Fatalf("args %v unexpectedly accepted", args)
		}
	}
}

func TestCorpusExperimentPathLeavesRoomForWindowsGitInternals(t *testing.T) {
	home := filepath.Join(`C:\Users\student\AppData\Roaming`, strings.Repeat("a", 48))
	root := corpusExperimentRoot(home, time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC), string(corpusfixture.Quiver), "reasonix", strings.Repeat("f", 32))
	deepest := filepath.Join(root, "s", "aip", "p", "aip-sessions", "20260716T120000.000Z-12345678", "workspace", ".git", "hooks", "applypatch-msg.sample")
	if len(deepest) >= 240 {
		t.Fatalf("corpus experiment path leaves too little Windows path headroom: %d %s", len(deepest), deepest)
	}
}

func TestCorpusExperimentPathUsesSelfHostCode(t *testing.T) {
	root := corpusExperimentRoot(t.TempDir(), time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC), selfhostfixture.CaseID, "mock", "12345678")
	if !strings.Contains(filepath.Base(root), "-sm-") {
		t.Fatalf("self-host experiment path = %s", root)
	}
}
