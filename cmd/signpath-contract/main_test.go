package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

// Recreate the inherited repository layout only inside a disposable fixture.
func upstreamReleaseFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	data, err := os.ReadFile(filepath.Join("../..", contractPath))
	if err != nil {
		t.Fatal(err)
	}
	var contract releaseSigningContract
	if err := yaml.Unmarshal(data, &contract); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(root, ".github/workflows"), os.DirFS("../../testdata/upstream-release/workflows")); err != nil {
		t.Fatal(err)
	}
	for _, name := range append([]string{contractPath}, contract.FingerprintFiles...) {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("../..", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestRetainedUpstreamReleaseSigningContract(t *testing.T) {
	root := upstreamReleaseFixture(t)
	contract, err := loadAndValidate(root)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, err := contractFingerprint(root, contract)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", fingerprint); len(got) != 64 {
		t.Fatalf("fingerprint length = %d, want 64", len(got))
	}
}

func TestTopLevelSignPathWorkflowCallGraph(t *testing.T) {
	got, err := discoverTopLevelSigningWorkflows(upstreamReleaseFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		".github/workflows/release-desktop.yml",
		".github/workflows/release-stable.yml",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("top-level workflows that reach SignPath = %v, want %v", got, want)
	}
}

func TestReleaseSigningContractRejectsWildcards(t *testing.T) {
	root := upstreamReleaseFixture(t)
	contract, err := loadAndValidate(root)
	if err != nil {
		t.Fatal(err)
	}
	contract.AllowedBuildDefinitions = []string{".github/workflows/release-*.yml"}
	if err := validateContract(root, contract); err == nil {
		t.Fatal("wildcard build definition unexpectedly passed validation")
	}
}

func TestAIPHasNoActiveUpstreamSigningEntryPoint(t *testing.T) {
	got, err := discoverTopLevelSigningWorkflows("../..")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("AIP still reaches upstream signing: %v", got)
	}
}

func TestWorkflowUsingSignPathTokenIsSigningEntryPoint(t *testing.T) {
	workflow := []byte(`
on: workflow_dispatch
jobs:
  sign:
    runs-on: windows-latest
    steps:
      - shell: pwsh
        env:
          SIGNPATH_API_TOKEN: ${{ secrets.SIGNPATH_API_TOKEN }}
        run: ./submit-signing-request.ps1
`)
	info, err := parseWorkflow(workflow)
	if err != nil {
		t.Fatal(err)
	}
	if !info.externallyTriggered || !info.directSigning {
		t.Fatalf("token-backed workflow was not classified as a signing entry point: %+v", info)
	}
}
