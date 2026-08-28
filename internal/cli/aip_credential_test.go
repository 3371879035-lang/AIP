package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/config"
)

func TestEnsureAIPInteractiveCredentialStoresMissingDefaultKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AIP_HOME", home)
	t.Setenv("AIP_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("DEEPSEEK_API_KEY", "")

	var out, errOut bytes.Buffer
	readCredential := func(_ io.Reader, _ io.Writer) (string, error) { return "sk-test-aip", nil }
	if rc := ensureAIPInteractiveCredentialWithReader(strings.NewReader(""), &out, &errOut, readCredential); rc != 0 {
		t.Fatalf("ensureAIPInteractiveCredential rc = %d, stderr = %q", rc, errOut.String())
	}
	data, err := os.ReadFile(config.UserCredentialsPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "DEEPSEEK_API_KEY=sk-test-aip") {
		t.Fatalf("credential file did not contain the configured key: %q", data)
	}
	if strings.Contains(out.String(), "sk-test-aip") {
		t.Fatalf("credential was echoed to output: %q", out.String())
	}
}

func TestEnsureAIPInteractiveCredentialSkipsExistingKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AIP_HOME", home)
	t.Setenv("AIP_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("DEEPSEEK_API_KEY", "")
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte("DEEPSEEK_API_KEY=sk-existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	readCalls := 0
	readCredential := func(_ io.Reader, _ io.Writer) (string, error) {
		readCalls++
		return "", nil
	}

	var out, errOut bytes.Buffer
	if rc := ensureAIPInteractiveCredentialWithReader(strings.NewReader(""), &out, &errOut, readCredential); rc != 0 {
		t.Fatalf("ensureAIPInteractiveCredential rc = %d, stderr = %q", rc, errOut.String())
	}
	if readCalls != 0 {
		t.Fatalf("credential prompt calls = %d, want 0", readCalls)
	}
}

func TestRunAIPInteractivePromptsBeforeStartingSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AIP_HOME", home)
	t.Setenv("AIP_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("AIP_PRODUCT_SURFACE", "1")
	t.Setenv("DEEPSEEK_API_KEY", "")

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeEnd.WriteString("sk-run-test\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeEnd.Close(); err != nil {
		t.Fatal(err)
	}
	oldStdin := os.Stdin
	oldInteractive := cliIsInteractive
	oldRunSession := runInteractiveSession
	os.Stdin = readEnd
	cliIsInteractive = func() bool { return true }
	runInteractiveSession = func(_ []string, _ string) int {
		if os.Getenv("DEEPSEEK_API_KEY") != "sk-run-test" {
			t.Fatal("interactive session started before the credential was configured")
		}
		return 23
	}
	t.Cleanup(func() {
		os.Stdin = oldStdin
		cliIsInteractive = oldInteractive
		runInteractiveSession = oldRunSession
		_ = readEnd.Close()
	})

	if rc := Run(nil, "test-version"); rc != 23 {
		t.Fatalf("Run(nil) rc = %d, want 23", rc)
	}
	if !config.CredentialStored("DEEPSEEK_API_KEY") {
		t.Fatal("Run(nil) did not persist the prompted credential")
	}
}
