package fileadvisorfixture_test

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

	"reasonix/internal/aip/fileadvisorfixture"
	"reasonix/internal/provider"
)

func TestProfilesUseDifferentSourceLanguageForTheSameControlledFixture(t *testing.T) {
	seen := map[string]bool{}
	for _, profile := range []fileadvisorfixture.Profile{
		fileadvisorfixture.Expert, fileadvisorfixture.Guided, fileadvisorfixture.Foundational,
	} {
		descriptor, err := fileadvisorfixture.Definition(profile)
		if err != nil {
			t.Fatal(err)
		}
		if descriptor.Request == "" || seen[descriptor.Request] {
			t.Fatalf("profile %q did not retain a distinct source record", profile)
		}
		seen[descriptor.Request] = true
		if descriptor.OriginalSource == descriptor.CorrectedSource || descriptor.PublicTestPatch == "" || descriptor.HiddenTestPatch == "" {
			t.Fatalf("profile %q has an incomplete controlled fixture", profile)
		}
	}
}

func TestScriptedProviderCoversGraphMethodAndDeliveryRoles(t *testing.T) {
	descriptor, err := fileadvisorfixture.Definition(fileadvisorfixture.Expert)
	if err != nil {
		t.Fatal(err)
	}
	_, scripted := fileadvisorfixture.NewScriptedFactory(descriptor)
	for prompt, want := range map[string]string{
		"You are the AIP L2 method planner.": `"assurance":"A3"`,
		"You are AIP L1 delivery reporter.":  `"status":"verified"`,
	} {
		stream, err := scripted.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: provider.RoleUser, Content: prompt}}})
		if err != nil {
			t.Fatalf("role prompt %q: %v", prompt, err)
		}
		var text strings.Builder
		for chunk := range stream {
			text.WriteString(chunk.Text)
		}
		if !strings.Contains(text.String(), want) {
			t.Fatalf("role prompt %q returned %q, want %q", prompt, text.String(), want)
		}
	}
}

func TestPublicAndHiddenOraclesRejectFalseGreenAndAcceptCorrectImplementation(t *testing.T) {
	descriptor, err := fileadvisorfixture.Definition(fileadvisorfixture.Expert)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if _, err := fileadvisorfixture.Write(root, fileadvisorfixture.Expert); err != nil {
		t.Fatal(err)
	}

	if result := runAcceptanceTests(t, root); result.exitCode != 0 {
		t.Fatalf("baseline must be green before verifier patch:\n%s", result.output)
	} else if !strings.Contains(result.output, "Ran 1 test") {
		t.Fatalf("baseline command passed without discovering its frozen test:\n%s", result.output)
	}
	applyPatch(t, root, descriptor.PublicTestPatch)
	if result := runAcceptanceTests(t, root); result.exitCode == 0 {
		t.Fatalf("public acceptance did not fail on the old implementation:\n%s", result.output)
	}

	if err := os.WriteFile(filepath.Join(root, fileadvisorfixture.ImplementationPath), []byte(descriptor.IncorrectSource), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := runAcceptanceTests(t, root); result.exitCode != 0 {
		t.Fatalf("the intentionally public-test-shaped implementation should expose a hidden gap:\n%s", result.output)
	}
	applyPatch(t, root, descriptor.HiddenTestPatch)
	if result := runAcceptanceTests(t, root); result.exitCode == 0 {
		t.Fatalf("hidden overlay failed to catch the important/missing-date boundary:\n%s", result.output)
	}

	if err := os.WriteFile(filepath.Join(root, fileadvisorfixture.ImplementationPath), []byte(descriptor.CorrectedSource), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := runAcceptanceTests(t, root); result.exitCode != 0 {
		t.Fatalf("correct implementation failed frozen public and hidden evidence:\n%s", result.output)
	}
}

type commandResult struct {
	exitCode int
	output   string
}

func runAcceptanceTests(t *testing.T, root string) commandResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "python", "-m", "unittest", "discover", "-s", ".", "-p", "test_*.py", "-q")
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
		t.Fatalf("git apply failed: %v\n%s\nPatch:\n%s", err, output, patch)
	}
}
