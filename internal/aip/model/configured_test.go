package model

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/config"
	"reasonix/internal/netclient"
	"reasonix/internal/provider"
)

type captureProvider struct{ cfg provider.Config }

func TestConfiguredTransportsExposeContextCapacity(t *testing.T) {
	for _, kind := range []string{"openai", "anthropic", "responses"} {
		t.Run(kind, func(t *testing.T) {
			p, err := newProviderWithCredentials(&config.ProviderEntry{Name: "capacity", Kind: kind, Model: "model", BaseURL: "https://example.invalid/v1", ContextWindow: 16384}, netclient.ProxySpec{Mode: netclient.ModeAuto}, "test-key", "test")
			if err != nil {
				t.Fatal(err)
			}
			capacity, ok := p.(interface{ ContextWindow() int })
			if !ok || capacity.ContextWindow() != 16384 {
				t.Fatal("configured context window is lost before execution")
			}
		})
	}
}

func (p *captureProvider) Name() string { return p.cfg.Name }
func (*captureProvider) Stream(context.Context, provider.Request) (<-chan provider.Chunk, error) {
	panic("transport must not run during composition")
}
func init() {
	provider.Register("aip-composition-capture", func(cfg provider.Config) (provider.Provider, error) { return &captureProvider{cfg: cfg}, nil })
}

func TestProviderMigrationPreservesTransportOptions(t *testing.T) {
	stateful := false
	entry := &config.ProviderEntry{
		Name: "custom", Kind: "aip-composition-capture", Model: "arbitrary-model", BaseURL: "https://example.invalid/v1",
		APIKeyEnv: "AIP_MODEL_TEST_KEY", Thinking: "adaptive", Effort: "high", SupportedEfforts: []string{"low", "high"},
		MaxOutputTokens: 1234, ChatURL: "https://example.invalid/custom", Headers: map[string]string{"X-Example": "value"},
		ExtraBody: map[string]any{"custom-option": true}, AuthHeader: true, Vision: true, VisionDetail: "high",
		WebSearch: true, ResponsesMode: "stateless", ResponsesStateful: &stateful,
	}
	proxy := netclient.ProxySpec{Mode: netclient.ModeAuto}
	p, err := newProviderWithCredentials(entry, proxy, "test-key", "explicit-test")
	if err != nil {
		t.Fatal(err)
	}
	got := p.(*captureProvider).cfg
	if got.APIKey != "test-key" || got.Model != entry.Model || got.Name != entry.Name || got.BaseURL != entry.BaseURL {
		t.Fatal("transport identity changed")
	}
	want := map[string]any{
		"api_key_env": entry.APIKeyEnv, "api_key_source": "explicit-test", "thinking": entry.Thinking,
		"effort": config.EffectiveEffort(entry), "supported_efforts": entry.SupportedEfforts,
		"reasoning_protocol": config.ReasoningProtocolForEntry(entry), "max_output_tokens": entry.MaxOutputTokens,
		"chat_url": entry.ChatURL, "headers": entry.Headers, "extra_body": entry.ExtraBody,
		"auth_header": entry.AuthHeader, "proxy_spec": proxy, "vision": config.EffectiveVision(entry),
		"vision_model_explicit": config.ExplicitModelVision(entry), "vision_detail": entry.VisionDetail,
		"web_search": entry.WebSearch, "mode": entry.ResponsesMode, "stateful": entry.ResponsesStateful,
	}
	if !reflect.DeepEqual(got.Extra, want) {
		t.Fatal("transport options changed during migration")
	}
	entry.ResponsesStateful = nil
	p, err = newProviderWithCredentials(entry, proxy, "", "")
	if err != nil || !reflect.DeepEqual(p.(*captureProvider).cfg.Extra["stateful"], (*bool)(nil)) {
		t.Fatal("nil Responses stateful default was lost")
	}
}

func TestConfiguredRolesPreserveExplicitModelAndEffort(t *testing.T) {
	path := writeModelConfig(t, `default_model = "custom/first"
[[providers]]
name = "custom"
kind = "aip-composition-capture"
base_url = "https://example.invalid/v1"
models = ["first", "second"]
api_key_env = "AIP_MODEL_TEST_KEY"
effort = "low"
`)
	t.Setenv("AIP_MODEL_TEST_KEY", "environment-test-key")
	effort := "high"
	left, right, err := Configured(Options{ConfigPath: path, Execution: provider.Selection{Ref: "custom/second", Effort: &effort}})
	if err != nil {
		t.Fatal(err)
	}
	l, r := left.(*captureProvider).cfg, right.(*captureProvider).cfg
	if l.Model != "first" || r.Model != "second" || l.Extra["effort"] != "low" || r.Extra["effort"] != "high" {
		t.Fatal("roles or effort overrides were conflated")
	}
	if l.APIKey != "environment-test-key" || r.APIKey != l.APIKey || left == right {
		t.Fatal("model connections were not independently configured")
	}
}

func TestConfiguredAcceptsOneLoadedConfigSnapshotWithoutAConfigFile(t *testing.T) {
	cfg := config.Default()
	cfg.DefaultModel = "custom/first"
	cfg.Desktop.ProviderAccess = []string{"deepseek"}
	cfg.Providers = []config.ProviderEntry{{
		Name: "custom", Kind: "aip-composition-capture", BaseURL: "https://example.invalid/v1",
		Models: []string{"first", "second"}, APIKeyEnv: "AIP_MODEL_TEST_KEY", Effort: "low",
	}}
	t.Setenv("AIP_MODEL_TEST_KEY", "environment-test-key")
	effort := "high"
	left, right, err := Configured(Options{
		Config: cfg, Execution: provider.Selection{Ref: "custom/second", Effort: &effort},
	})
	if err != nil {
		t.Fatal(err)
	}
	l, r := left.(*captureProvider).cfg, right.(*captureProvider).cfg
	if l.Model != "first" || r.Model != "second" || l.Extra["effort"] != "low" || r.Extra["effort"] != "high" {
		t.Fatalf("loaded snapshot roles = (%s, %s), efforts = (%v, %v)", l.Model, r.Model, l.Extra["effort"], r.Extra["effort"])
	}
	if !reflect.DeepEqual(cfg.Desktop.ProviderAccess, []string{"deepseek"}) {
		t.Fatal("Configured mutated the caller-owned config snapshot")
	}
}

func TestConfiguredDoesNotUseLegacyCredentialFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("REASONIX_HOME", home)
	t.Setenv("AIP_MODEL_ABSENT_KEY", "")
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte("AIP_MODEL_ABSENT_KEY=legacy-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := writeModelConfig(t, `default_model = "custom"
[[providers]]
name = "custom"
kind = "openai"
base_url = "https://example.invalid/v1"
model = "arbitrary-model"
api_key_env = "AIP_MODEL_ABSENT_KEY"
`)
	_, _, err := Configured(Options{ConfigPath: path})
	if err == nil || !strings.Contains(err.Error(), "credential environment variable") || strings.Contains(err.Error(), "legacy-secret") {
		t.Fatalf("credential source not isolated: %v", err)
	}
}

func TestConfiguredSourcesKeepCredentialAndRoleBoundaries(t *testing.T) {
	const keyName = "AIP_COMPOSITION_SOURCE_TEST_KEY"
	path := writeModelConfig(t, `default_model = "custom/first"
[[providers]]
name = "custom"
kind = "aip-composition-capture"
base_url = "https://example.invalid/v1"
models = ["first", "second"]
api_key_env = "AIP_COMPOSITION_SOURCE_TEST_KEY"
effort = "low"
`)
	cfg := &config.Config{DefaultModel: "custom/first", Providers: []config.ProviderEntry{{
		Name: "custom", Kind: "aip-composition-capture", BaseURL: "https://example.invalid/v1",
		Models: []string{"first", "second"}, APIKeyEnv: keyName, Effort: "low",
	}}}
	// Pin a fixture snapshot, then change the process environment to distinguish sources.
	t.Setenv(keyName, "snapshot-fixture-key")
	cfg.Providers[0].ResolveAPIKeyFromProcessEnvForProbe()
	t.Setenv(keyName, "process-fixture-key")
	effort := "high"
	for _, source := range []struct {
		name, key, label string
		options          Options
	}{
		{"file", "process-fixture-key", "process environment", Options{ConfigPath: path}},
		{"snapshot", "snapshot-fixture-key", cfg.Providers[0].APIKeySourceLabel(), Options{Config: cfg}},
	} {
		t.Run(source.name, func(t *testing.T) {
			options := source.options
			options.Execution = provider.Selection{Ref: "custom/second", Effort: &effort}
			left, right, err := Configured(options)
			if err != nil {
				t.Fatal(err)
			}
			l, r := left.(*captureProvider).cfg, right.(*captureProvider).cfg
			if left == right || l.Model != "first" || r.Model != "second" || l.Extra["effort"] != "low" || r.Extra["effort"] != effort {
				t.Fatal("independent role selection was lost")
			}
			for _, got := range []provider.Config{l, r} {
				if got.APIKey != source.key || got.Extra["api_key_source"] != source.label {
					t.Fatal("credential source crossed configuration boundaries")
				}
			}
			options.Interaction.Ref = "missing-interaction"
			options.Execution.Ref = "missing-execution"
			for _, role := range []string{"interaction", "execution"} {
				left, right, err = Configured(options)
				if left != nil || right != nil || err == nil || !strings.HasPrefix(err.Error(), role+" model:") {
					t.Fatalf("partial result or wrong role error: %v", err)
				}
				options.Interaction.Ref = "custom/first"
			}
		})
	}
	if cfg.Providers[0].Effort != "low" || cfg.Providers[0].APIKey() != "snapshot-fixture-key" {
		t.Fatal("composition mutated the caller's loaded snapshot")
	}
	left, right, err := Configured(Options{Config: cfg, ConfigPath: path})
	if left != nil || right != nil || err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("ambiguous configuration sources accepted: %v", err)
	}
}

func TestConfiguredIgnoresLegacyDesktopModelRetargeting(t *testing.T) {
	path := writeModelConfig(t, `default_model = "deepseek-flash/example"
[[providers]]
name = "deepseek-flash"
kind = "aip-composition-capture"
base_url = "http://localhost/v1"
model = "example"
[desktop]
provider_access = ["deepseek"]
[network]
proxy_mode = "custom"
proxy_url = "${AIP_MODEL_TEST_PROXY}"
`)
	t.Setenv("AIP_MODEL_TEST_PROXY", "http://localhost:4567")
	left, _, err := Configured(Options{ConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	got := left.(*captureProvider).cfg
	proxy := got.Extra["proxy_spec"].(netclient.ProxySpec)
	if got.Name != "deepseek-flash" || got.Model != "example" || proxy.Mode != "custom" || proxy.URL != "http://localhost:4567" {
		t.Fatal("legacy desktop policy retargeted the selection or proxy config was lost")
	}
}

func TestConfiguredRejectsInvalidSourcesWithoutFallback(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "unused-legacy-default-key")
	for _, options := range []Options{
		{}, {ConfigPath: filepath.Join(t.TempDir(), "missing.toml")}, {ConfigPath: t.TempDir()},
		{ConfigPath: writeModelConfig(t, "")},
		{ConfigPath: writeModelConfig(t, "default_model = 'deepseek-flash'\n")},
		{ConfigPath: writeModelConfig(t, "default_model = secret-value-must-not-appear")},
		{ConfigPath: writeModelConfig(t, "default_model = 'nonexistent'\n")},
		{ConfigPath: writeModelConfig(t, "default_model = 'custom'\n[[providers]]\nname = 'custom'\nkind = 'unregistered-aip-model'\nbase_url = 'http://localhost/v1'\nmodel = 'example'\n")},
		{ConfigPath: writeModelConfig(t, "default_model = 'custom'\n[[providers]]\nname = 'custom'\nkind = 'openai'\nbase_url = 'http://localhost/v1'\n")},
	} {
		left, right, err := Configured(options)
		if err == nil || left != nil || right != nil || strings.Contains(err.Error(), "secret-value-must-not-appear") {
			t.Fatalf("invalid model source accepted or disclosed: %v", err)
		}
	}
}

func writeModelConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "aip.toml")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
