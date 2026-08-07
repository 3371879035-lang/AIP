package selfhostfixture_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/selfhostfixture"
	"reasonix/internal/provider"
)

func TestSelfHostFixtureProvesPublicFalseGreenAndHiddenBoundary(t *testing.T) {
	root := t.TempDir()
	descriptor, err := selfhostfixture.Write(root)
	if err != nil {
		t.Fatal(err)
	}
	if !descriptor.DevelopmentOnly {
		t.Fatal("self-host fixture was not marked development-only")
	}
	if result := runTests(t, root); result.exitCode != 0 || !strings.Contains(result.output, "Ran 1 test") {
		t.Fatalf("baseline failed: exit=%d\n%s", result.exitCode, result.output)
	}
	applyPatch(t, root, descriptor.PublicTestPatch)
	if result := runTests(t, root); result.exitCode == 0 {
		t.Fatalf("public alpha-rename test did not fail on frozen v1.2 source:\n%s", result.output)
	}
	if err := os.WriteFile(filepath.Join(root, descriptor.ImplementationPath), []byte(descriptor.IncorrectSource), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := runTests(t, root); result.exitCode != 0 {
		t.Fatalf("requirement-only fix should expose a hidden false-green:\n%s", result.output)
	}
	applyPatch(t, root, descriptor.HiddenTestPatch)
	if result := runTests(t, root); result.exitCode == 0 {
		t.Fatalf("hidden full alpha test did not catch the partial fix:\n%s", result.output)
	}
	if err := os.WriteFile(filepath.Join(root, descriptor.ImplementationPath), []byte(descriptor.CorrectedSource), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := runTests(t, root); result.exitCode != 0 {
		t.Fatalf("complete alpha normalization failed evidence:\n%s", result.output)
	}
}

func TestScriptedProviderSupportsFrozenMethodGraph(t *testing.T) {
	descriptor := selfhostfixture.Definition()
	_, scripted := selfhostfixture.NewScriptedFactory(descriptor)
	stream, err := scripted.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: provider.RoleUser, Content: "You are the AIP L2 method planner."}}})
	if err != nil {
		t.Fatalf("method graph prompt was rejected: %v", err)
	}
	var response string
	for chunk := range stream {
		response += chunk.Text
	}
	if !strings.Contains(response, `"assurance":"A2"`) || !strings.Contains(response, `"reason":`) {
		t.Fatalf("method graph response = %q", response)
	}
}

func TestScriptedProviderSupportsVerifierRepairWithFrozenRequirementIDs(t *testing.T) {
	descriptor := selfhostfixture.Definition()
	_, scripted := selfhostfixture.NewScriptedFactory(descriptor)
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

type commandResult struct {
	exitCode int
	output   string
}

func runTests(t *testing.T, root string) commandResult {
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
	if output, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	patchPath := filepath.Join(t.TempDir(), "change.diff")
	if err := os.WriteFile(patchPath, []byte(patch), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("git", "apply", "--whitespace=nowarn", patchPath)
	command.Dir = root
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v\n%s\n%s", err, output, patch)
	}
}
