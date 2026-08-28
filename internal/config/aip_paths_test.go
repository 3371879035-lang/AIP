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
