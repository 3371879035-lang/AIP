package corpusfixture_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/corpusfixture"
	"reasonix/internal/provider"
)

func TestVendoredCorpusHashesAndDeterministicRefactor(t *testing.T) {
	for _, id := range []corpusfixture.CaseID{corpusfixture.CSRF, corpusfixture.Quiver} {
		one, err := corpusfixture.Definition(id)
		if err != nil {
			t.Fatal(err)
		}
		two, err := corpusfixture.Definition(id)
		if err != nil {
			t.Fatal(err)
		}
		if one.UpstreamCommit != corpusfixture.UpstreamCommit || one.SourceSHA256 == "" || one.UpstreamTestSHA256 == "" {
			t.Fatalf("%s lost provenance: %#v", id, one)
		}
		if one.CorrectedSource != two.CorrectedSource || one.PublicTestPatch != two.PublicTestPatch || one.HiddenTestPatch != two.HiddenTestPatch {
			t.Fatalf("%s fixture generation is not deterministic", id)
		}
		if strings.Contains(one.CorrectedSource, "self."+one.MethodName+"(") || !strings.Contains(one.CorrectedSource, "def "+one.MethodName+"(") {
			t.Fatalf("%s deterministic golden did not complete the refactor", id)
		}
		if _, ok := one.Files["test_refactor_oracle.py"]; !ok {
			t.Fatalf("%s did not expose the trusted refactor oracle as adjacent test evidence", id)
		}
		if !strings.Contains(one.Files["test_refactor_oracle.py"], "def verify_expected_refactor(path, strict)") {
			t.Fatalf("%s trusted refactor oracle did not bind the fixture expectations", id)
		}
		if !strings.Contains(one.Files["test_refactor.py"], "from test_refactor_oracle import verify_expected_refactor") {
			t.Fatalf("%s baseline did not declare its trusted refactor oracle", id)
		}
		if !strings.Contains(one.PublicTestPatch, "verify_expected_refactor(SOURCE, strict=False)") {
			t.Fatalf("%s public acceptance did not reuse the trusted refactor oracle", id)
		}
		if strings.Contains(one.PublicTestPatch, "method_children=") || strings.Contains(one.PublicTestPatch, "class_children=") {
			t.Fatalf("%s model-visible acceptance controls trusted oracle thresholds", id)
		}
	}
}

func TestScriptedProviderSupportsFrozenMethodGraph(t *testing.T) {
	descriptor, err := corpusfixture.Definition(corpusfixture.CSRF)
	if err != nil {
		t.Fatal(err)
	}
	_, scripted := corpusfixture.NewScriptedFactory(descriptor)
	stream, err := scripted.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: provider.RoleUser, Content: "You are the AIP L2 method planner."}}})
	if err != nil {
		t.Fatalf("method graph prompt was rejected: %v", err)
	}
	var response string
	for chunk := range stream {
		response += chunk.Text
	}
	if !strings.Contains(response, `"assurance":"A4"`) || !strings.Contains(response, `"reason":`) {
		t.Fatalf("method graph response = %q", response)
	}
}

func TestScriptedProviderSupportsVerifierRepairWithFrozenRequirementIDs(t *testing.T) {
	descriptor, err := corpusfixture.Definition(corpusfixture.CSRF)
	if err != nil {
		t.Fatal(err)
	}
	_, scripted := corpusfixture.NewScriptedFactory(descriptor)
	stream, err := scripted.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: provider.RoleUser, Content: "You are performing one constrained AIP Verifier contract/format repair."}}})
	if err != nil {
		t.Fatalf("verifier repair prompt was rejected: %v", err)
	}
	var response string
	for chunk := range stream {
		response += chunk.Text
	}
	if !strings.Contains(response, `"requirement_ids":["req-001"]`) || strings.Contains(response, "req-002") {
		t.Fatalf("verifier repair response = %q", response)
	}
}

func TestExternalRefactorPublicAndHiddenEvidence(t *testing.T) {
	for _, id := range []corpusfixture.CaseID{corpusfixture.CSRF, corpusfixture.Quiver} {
		t.Run(string(id), func(t *testing.T) {
			root := t.TempDir()
			item, err := corpusfixture.Write(root, id)
			if err != nil {
				t.Fatal(err)
			}
			if result := runAcceptance(t, root); result.exitCode != 0 || !strings.Contains(result.output, "Ran 1 test") {
				t.Fatalf("baseline did not prove one parse test: exit=%d\n%s", result.exitCode, result.output)
			}
			applyPatch(t, root, item.PublicTestPatch)
			if result := runAcceptance(t, root); result.exitCode == 0 {
				t.Fatalf("public refactor acceptance did not fail on original source:\n%s", result.output)
			}
			if err := os.WriteFile(filepath.Join(root, item.SourcePath), []byte(item.IncorrectSource), 0o600); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(item.IncorrectSource, "self."+item.MethodName+"(") {
				t.Fatalf("incorrect golden did not restore a stale self call for %s", item.MethodName)
			}
			if result := runAcceptance(t, root); result.exitCode != 0 {
				t.Fatalf("public oracle should expose a hidden call-site gap only:\n%s", result.output)
			}
			applyPatch(t, root, item.HiddenTestPatch)
			if result := runAcceptance(t, root); result.exitCode == 0 {
				t.Fatalf("hidden oracle did not catch stale self call:\n%s", result.output)
			}
			if err := os.WriteFile(filepath.Join(root, item.SourcePath), []byte(item.CorrectedSource), 0o600); err != nil {
				t.Fatal(err)
			}
			if result := runAcceptance(t, root); result.exitCode != 0 {
				t.Fatalf("complete refactor failed public and hidden evidence:\n%s", result.output)
			}
		})
	}
}

type commandResult struct {
	exitCode int
	output   string
}

func runAcceptance(t *testing.T, root string) commandResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "python", "-m", "unittest", "discover", "-s", root, "-p", "test_*.py", "-q")
	command.Dir = root
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("unittest timed out: %v", ctx.Err())
	}
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("unittest could not start: %v\n%s", err, output)
		}
		exitCode = exitErr.ExitCode()
	}
	return commandResult{exitCode: exitCode, output: string(output)}
}

func applyPatch(t *testing.T, root, patch string) {
	t.Helper()
	command := exec.Command("git", "apply", "--whitespace=nowarn", "-")
	command.Dir = root
	command.Stdin = bytes.NewBufferString(patch)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git apply failed: %v\n%s", err, output)
	}
}
