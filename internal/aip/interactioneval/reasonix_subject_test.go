package interactioneval

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReasonixCommandUsesOnlyCallerSuppliedIsolatedInputs(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "reasonix.exe")
	workspace := filepath.Join(t.TempDir(), "workspace")
	metrics := filepath.Join(t.TempDir(), "metrics.json")
	command, args, err := buildReasonixCommand(ReasonixRunSpec{
		Binary: binary, Workspace: workspace, Model: "deepseek-v4-flash",
		MetricsPath: metrics, MaxSteps: 12, Prompt: "fix the parser",
	})
	if err != nil {
		t.Fatal(err)
	}
	if command != binary {
		t.Fatalf("command = %q", command)
	}
	want := []string{
		"run", "--dir", workspace, "--model", "deepseek-v4-flash",
		"--permission-mode", "yolo", "--events-jsonl", "--metrics", metrics, "--max-steps", "12",
		"fix the parser",
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
}

func TestCredentialValuesIncludesOnlyCredentialLikeVariables(t *testing.T) {
	home := t.TempDir()
	contents := "DEEPSEEK_API_KEY=sk-secret-value-123\nAPI_BASE_URL=https://example.invalid/v1\nMODEL_NAME=deepseek-v4-flash\n"
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	values := credentialValues(home)
	if !reflect.DeepEqual(values, []string{"sk-secret-value-123"}) {
		t.Fatalf("credential values = %#v", values)
	}
}

func TestReasonixSubjectRejectsAIPSpecificScenarios(t *testing.T) {
	_, err := selectedScenarios(RunOptions{
		Suite: SuiteProfessional, Subject: SubjectReasonix,
		ScenarioIDs: []ScenarioID{ScenarioAlignmentCorrection},
	})
	if err == nil {
		t.Fatal("Reasonix baseline accepted an AIP-specific interaction scenario")
	}
}

func TestReasonixCommandRejectsMissingOrRelativeBinary(t *testing.T) {
	_, _, err := buildReasonixCommand(ReasonixRunSpec{Binary: "reasonix.exe", Workspace: t.TempDir(), Model: "model", MetricsPath: filepath.Join(t.TempDir(), "metrics.json"), Prompt: "task"})
	if err == nil {
		t.Fatal("relative Reasonix binary was accepted")
	}
}
