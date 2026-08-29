//go:build aipdev

package aipcli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/config"
)

func TestDevelopmentSmokeUsesIsolatedArtifactHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AIP_REASONIX_HOME", home)
	configured, err := aipruntime.ConfigureProcessHome()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(configured) != filepath.Clean(home) {
		t.Fatalf("development home = %q, want %q", configured, home)
	}
}

func TestDevelopmentSmokeResolvesFrozenModelIdentity(t *testing.T) {
	cfg := &config.Config{Providers: []config.ProviderEntry{{
		Name: "deepseek-flash", ChatURL: "https://api.deepseek.example/chat", Model: "deepseek-v4-flash",
	}}}
	identity, err := smokeModelIdentityFromConfig(cfg, runOptions{worker: "reasonix", model: "deepseek-v4-flash"})
	if err != nil {
		t.Fatal(err)
	}
	if identity.Provider != "deepseek-flash" || identity.Model != "deepseek-v4-flash" || identity.Endpoint != "https://api.deepseek.example/chat" {
		t.Fatalf("identity = %#v", identity)
	}
	if mock, err := smokeModelIdentityFromConfig(nil, runOptions{worker: "mock", model: "fixture-model"}); err != nil || mock.Model != "fixture-model" || mock.Provider != "" {
		t.Fatalf("mock identity = %#v err=%v", mock, err)
	}
}

func TestDevelopmentSmokeMockRunsNativePipelineWithoutWritingSource(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AIP_REASONIX_HOME", home)
	var stdout, stderr bytes.Buffer
	code := RunDevelopment([]string{"smoke", "004", "--worker", "mock", "--checker", "mechanical", "--yes", "--sandbox=false"}, "test", IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr})
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	id, err := aipruntime.LatestSessionID(home)
	if err != nil {
		t.Fatal(err)
	}
	store, err := aipruntime.OpenSessionStore(home, id)
	if err != nil {
		t.Fatal(err)
	}
	if store.Status.State != contract.StateReady || store.Status.PatchSHA256 == "" {
		t.Fatalf("status = %+v", store.Status)
	}
	if _, err := os.Stat(filepath.Join(store.Dir, "graph-state.json")); err != nil {
		t.Fatalf("smoke did not persist GraphRunner state: %v", err)
	}
	if manifest := readModelCallManifest(store.Dir); len(manifest.Calls) == 0 || !manifest.Synthetic {
		t.Fatalf("smoke model manifest = %+v", manifest)
	}
	if !strings.Contains(stdout.String(), "Source project modified: no") {
		t.Fatalf("missing safety statement: %s", stdout.String())
	}
}

func TestDevelopmentSmokeUsesWindowsIsolatedFallbackByDefault(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows isolated workspace fallback is Windows-specific")
	}
	configureSandboxPython(t)
	home := t.TempDir()
	t.Setenv("AIP_REASONIX_HOME", home)
	t.Setenv("AIP_WINDOWS_ISOLATED_FALLBACK", "")
	var stdout, stderr bytes.Buffer
	code := RunDevelopment([]string{"smoke", "004", "--worker", "mock", "--checker", "mechanical", "--yes"}, "test", IO{
		In: strings.NewReader(""), Out: &stdout, Err: &stderr,
	})
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	id, err := aipruntime.LatestSessionID(home)
	if err != nil {
		t.Fatal(err)
	}
	store, err := aipruntime.OpenSessionStore(home, id)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(store.Dir, "windows-isolated-preflight.json"))
	if err != nil {
		t.Fatalf("smoke did not use the Windows isolated workspace fallback: %v", err)
	}
	if !bytes.Contains(data, []byte(`"mode": "windows-restricted-workspace-fallback"`)) {
		t.Fatalf("unexpected Windows fallback receipt: %s", data)
	}
}

func TestDevelopmentSmokeAcceptAndRollbackWriteOnlyAfterExplicitAcceptance(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AIP_REASONIX_HOME", home)
	t.Setenv("REASONIX_HOME", t.TempDir())
	streams := IO{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	if code := RunDevelopment([]string{"smoke", "004", "--worker", "mock", "--checker", "mechanical", "--yes", "--sandbox=false"}, "test", streams); code != 0 {
		t.Fatalf("smoke code=%d", code)
	}
	id, err := aipruntime.LatestSessionID(home)
	if err != nil {
		t.Fatal(err)
	}
	store, err := aipruntime.OpenSessionStore(home, id)
	if err != nil {
		t.Fatal(err)
	}
	sourceFile := filepath.Join(store.Status.ProjectRoot, "string_tools.py")
	before, err := os.ReadFile(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(before), "import re") {
		t.Fatal("isolated smoke modified source before acceptance")
	}
	if code := Run([]string{"accept", id}, "test", streams); code != 0 {
		t.Fatalf("accept code=%d", code)
	}
	after, err := os.ReadFile(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "import re") {
		t.Fatalf("accepted source does not contain delivery: %s", after)
	}
	if code := Run([]string{"rollback", id}, "test", streams); code != 0 {
		t.Fatalf("rollback code=%d", code)
	}
	restored, err := os.ReadFile(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != string(before) {
		t.Fatalf("rollback mismatch\nbefore=%q\nafter=%q", before, restored)
	}
	store, err = aipruntime.OpenSessionStore(home, id)
	if err != nil {
		t.Fatal(err)
	}
	if store.Status.State != contract.StateRolledBack {
		t.Fatalf("state = %s", store.Status.State)
	}
}
