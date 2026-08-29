package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAIPHomesTakePriorityOverLegacyReasonixHomes(t *testing.T) {
	aipHome := filepath.Join(t.TempDir(), "aip-home")
	aipState := filepath.Join(t.TempDir(), "aip-state")
	legacyHome := filepath.Join(t.TempDir(), "legacy-home")
	legacyState := filepath.Join(t.TempDir(), "legacy-state")

	t.Setenv("AIP_HOME", aipHome)
	t.Setenv("AIP_STATE_HOME", aipState)
	t.Setenv("REASONIX_HOME", legacyHome)
	t.Setenv("REASONIX_STATE_HOME", legacyState)

	if got := ReasonixHomeDir(); got != aipHome {
		t.Fatalf("ReasonixHomeDir() = %q, want AIP home %q", got, aipHome)
	}
	if got := SessionDir(); got != filepath.Join(aipState, "sessions") {
		t.Fatalf("SessionDir() = %q, want AIP state session directory", got)
	}
	if got := DeliveryWorktreeDir(); got != filepath.Join(aipState, "worktrees") {
		t.Fatalf("DeliveryWorktreeDir() = %q, want AIP state worktree directory", got)
	}
	if got := IsolatedHomeDir(); got != aipHome {
		t.Fatalf("IsolatedHomeDir() = %q, want AIP home %q", got, aipHome)
	}
}

func TestAIPHomePrecedesLegacyStateWhenAIPStateIsUnset(t *testing.T) {
	aipHome := filepath.Join(t.TempDir(), "aip-home")
	legacyState := filepath.Join(t.TempDir(), "legacy-state")
	t.Setenv("AIP_HOME", aipHome)
	t.Setenv("AIP_STATE_HOME", "")
	t.Setenv("REASONIX_STATE_HOME", legacyState)

	if got := SessionDir(); got != filepath.Join(aipHome, "sessions") {
		t.Fatalf("SessionDir() = %q, want AIP home state instead of legacy state", got)
	}
	if got := DeliveryWorktreeDir(); got != filepath.Join(aipHome, "worktrees") {
		t.Fatalf("DeliveryWorktreeDir() = %q, want AIP home worktree directory", got)
	}
}

func TestConfigureAIPProcessDefaultsUsesIndependentWindowsRoots(t *testing.T) {
	local := filepath.Join(t.TempDir(), "LocalAppData")
	originalGOOS := runtimeGOOS
	originalCacheDir := osUserCacheDir
	runtimeGOOS = "windows"
	osUserCacheDir = func() string { return local }
	t.Cleanup(func() {
		runtimeGOOS = originalGOOS
		osUserCacheDir = originalCacheDir
	})
	t.Setenv("AIP_HOME", "")
	t.Setenv("AIP_STATE_HOME", "")
	t.Setenv("REASONIX_HOME", filepath.Join(t.TempDir(), "legacy-home"))
	t.Setenv("REASONIX_STATE_HOME", filepath.Join(t.TempDir(), "legacy-state"))

	if err := ConfigureAIPProcessDefaults(); err != nil {
		t.Fatal(err)
	}
	wantRoot := filepath.Join(local, "AIP")
	if got := os.Getenv("AIP_HOME"); got != filepath.Join(wantRoot, "home") {
		t.Fatalf("AIP_HOME = %q, want independent AIP home", got)
	}
	if got := os.Getenv("AIP_STATE_HOME"); got != filepath.Join(wantRoot, "state") {
		t.Fatalf("AIP_STATE_HOME = %q, want independent AIP state", got)
	}
	if got := ReasonixHomeDir(); got != filepath.Join(wantRoot, "home") {
		t.Fatalf("resolved home = %q, want AIP home", got)
	}
}

func TestConfigureAIPProcessDefaultsPreservesExplicitAIPHome(t *testing.T) {
	explicit := filepath.Join(t.TempDir(), "portable-home")
	t.Setenv("AIP_HOME", explicit)
	t.Setenv("AIP_STATE_HOME", "")

	if err := ConfigureAIPProcessDefaults(); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("AIP_HOME"); got != explicit {
		t.Fatalf("AIP_HOME = %q, want explicit value %q", got, explicit)
	}
	if got := os.Getenv("AIP_STATE_HOME"); got != "" {
		t.Fatalf("AIP_STATE_HOME = %q, want state to continue following explicit AIP_HOME", got)
	}
}

func TestAIPProjectConfigPrefersAIPTomlAndReadsLegacyOnlyAsFallback(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AIP_HOME", filepath.Join(t.TempDir(), "aip-home"))

	primary := filepath.Join(root, "aip.toml")
	legacy := filepath.Join(root, "reasonix.toml")
	if got := ProjectConfigPathForRoot(root); got != primary {
		t.Fatalf("ProjectConfigPathForRoot() = %q, want %q", got, primary)
	}
	if err := os.WriteFile(legacy, []byte("[agent]\noutput_style = \"compact\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ProjectConfigLoadPathForRoot(root); got != legacy {
		t.Fatalf("legacy-only ProjectConfigLoadPathForRoot() = %q, want %q", got, legacy)
	}
	if err := os.WriteFile(primary, []byte("[agent]\noutput_style = \"detailed\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ProjectConfigLoadPathForRoot(root); got != primary {
		t.Fatalf("AIP ProjectConfigLoadPathForRoot() = %q, want %q", got, primary)
	}
}

func TestAIPSaveDoesNotRewriteLegacyProjectConfig(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("AIP_HOME", filepath.Join(t.TempDir(), "aip-home"))
	legacy := filepath.Join(root, "reasonix.toml")
	legacyBody := []byte("[agent]\noutput_style = \"compact\"\n")
	if err := os.WriteFile(legacy, legacyBody, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Default().Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if got, err := os.ReadFile(legacy); err != nil || string(got) != string(legacyBody) {
		t.Fatalf("legacy config changed: %q, err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "aip.toml")); err != nil {
		t.Fatalf("AIP Save did not create aip.toml: %v", err)
	}
}

func TestAIPProjectConfigPromotionPreservesLegacyFile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AIP_HOME", filepath.Join(t.TempDir(), "aip-home"))
	legacy := filepath.Join(root, "reasonix.toml")
	legacyBody := []byte("[agent]\noutput_style = \"compact\"\n")
	if err := os.WriteFile(legacy, legacyBody, 0o600); err != nil {
		t.Fatal(err)
	}

	path, err := ensureProjectConfigForWrite(root)
	if err != nil {
		t.Fatalf("ensureProjectConfigForWrite: %v", err)
	}
	if want := filepath.Join(root, "aip.toml"); path != want {
		t.Fatalf("write path = %q, want %q", path, want)
	}
	if got, err := os.ReadFile(legacy); err != nil || string(got) != string(legacyBody) {
		t.Fatalf("legacy config changed: %q, err=%v", got, err)
	}
	primary, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read promoted config: %v", err)
	}
	if len(primary) == 0 {
		t.Fatal("promoted AIP config is empty")
	}
}

func TestAIPProjectMCPUpdatePromotesLegacyConfigBeforeWriting(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AIP_HOME", filepath.Join(t.TempDir(), "aip-home"))
	legacy := filepath.Join(root, "reasonix.toml")
	legacyBody := []byte("[[plugins]]\nname = \"legacy-mcp\"\ncommand = \"legacy-server\"\n")
	if err := os.WriteFile(legacy, legacyBody, 0o600); err != nil {
		t.Fatal(err)
	}

	path, err := UpsertPluginInSourceForRoot(root, PluginEntry{
		Name: "legacy-mcp", Command: "updated-server", Source: MCPSourceProjectConfig,
	})
	if err != nil {
		t.Fatalf("UpsertPluginInSourceForRoot: %v", err)
	}
	if want := filepath.Join(root, "aip.toml"); path != want {
		t.Fatalf("write path = %q, want %q", path, want)
	}
	if got, err := os.ReadFile(legacy); err != nil || string(got) != string(legacyBody) {
		t.Fatalf("legacy config changed: %q, err=%v", got, err)
	}
	primary := LoadForEditWithoutCredentials(path)
	entry, found := pluginEntryByName(primary.Plugins, "legacy-mcp")
	if !found || entry.Command != "updated-server" {
		t.Fatalf("promoted plugin = %+v, found=%v", entry, found)
	}
}
