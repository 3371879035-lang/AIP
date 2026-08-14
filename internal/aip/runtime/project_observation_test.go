package runtime

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/scope"
)

func TestLoadProjectObservationConfigIsStrictAndUTF8Safe(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".aip"), 0o755); err != nil {
		t.Fatal(err)
	}
	content := `version: aip.project-observation/v1
observation_starts:
  - id: serve-中文
    target: web
    executable: node
    args: [server.mjs]
    evidence_paths: [index.html]
    working_directory: 测试项目
    base_url: http://127.0.0.1:4312
    ready_timeout_millis: 5000
`
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("<button>Sign in</button>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".aip", "project.yaml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	config, starts, err := LoadProjectObservationConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if config.Version != ProjectObservationVersion || starts["serve-中文"].WorkingDirectory != "测试项目" || len(starts["serve-中文"].EvidencePaths) != 1 || starts["serve-中文"].EvidencePaths[0] != "index.html" {
		t.Fatalf("config did not round-trip UTF-8: %+v %+v", config, starts)
	}
}

func TestLoadProjectObservationConfigRejectsExternalURLAndSecrets(t *testing.T) {
	for name, body := range map[string]string{
		"external": "version: aip.project-observation/v1\nobservation_starts:\n  - id: serve\n    target: web\n    executable: node\n    base_url: https://example.com\n",
		"secret":   "version: aip.project-observation/v1\nobservation_starts:\n  - id: serve\n    target: web\n    executable: node\n    base_url: http://127.0.0.1:1\n    env:\n      API_KEY: no\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, ".aip"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".aip", "project.yaml"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, _, err := LoadProjectObservationConfig(root); err == nil {
				t.Fatal("unsafe observation config was accepted")
			}
		})
	}
}

func TestAttachObservationCommandsCannotReplaceTrustedVerification(t *testing.T) {
	discovery := Discovery{
		Snapshot:  ProjectSnapshot{Files: []FileSnapshot{{Path: "index.html"}}},
		Trusted:   scope.TrustedContract{ReadPaths: []string{"app.js"}},
		Candidate: scope.Candidate{ReadPaths: []string{"app.js"}},
	}
	if err := AttachObservationCommands(&discovery, map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "node", EvidencePaths: []string{"index.html"}}}); err != nil {
		t.Fatal(err)
	}
	if len(discovery.Trusted.Commands) != 1 || discovery.Candidate.CommandIDs[0] != "serve" || !strings.Contains(strings.Join(discovery.Candidate.EvidenceRefs, ","), "project.yaml") {
		t.Fatalf("observation command was not attached as runtime evidence: %+v", discovery)
	}
	if !slices.Contains(discovery.Trusted.ReadPaths, "index.html") || !slices.Contains(discovery.Candidate.ReadPaths, "index.html") {
		t.Fatalf("trusted observation evidence was not added to read scope: %+v", discovery)
	}
}

func TestRequestNeedsRuntimeObservationUsesVisibleBehaviorTerms(t *testing.T) {
	if !RequestNeedsRuntimeObservation("给页面加一个登录按钮") || !RequestNeedsRuntimeObservation("fix the WinForms window") {
		t.Fatal("UI request was not classified for runtime observation")
	}
	if RequestNeedsRuntimeObservation("重构 parseDuration 但保持行为") {
		t.Fatal("non-UI code request was forced into runtime observation")
	}
}

func TestRequestNeedsRuntimeObservationDoesNotTreatBuildAsUIToken(t *testing.T) {
	for _, request := range []string{
		"Build me a standard-library-only file advice tool",
		"Return deterministic age and unused information",
		"Train against the existing Windows gamecore from WSL; do not build a UI.",
		"Only an in-memory record; no real files, recursive scan, UI, watcher, deletion, or movement.",
		"只返回建议，不做界面，也不要点击任何按钮。",
	} {
		if RequestNeedsRuntimeObservation(request) {
			t.Fatalf("ordinary request %q was mistaken for UI work", request)
		}
	}
	if !RequestNeedsRuntimeObservation("No UI exists today; add a login button to the page.") {
		t.Fatal("a separate positive UI behavior was hidden by an earlier negative clause")
	}
	if !RequestNeedsRuntimeObservation("Make the counter window increment once and do not add dependencies.") {
		t.Fatal("an unrelated negative constraint hid a positive window behavior")
	}
	if RequestNeedsRuntimeObservation("Do not add a UI, window, or button to this utility.") {
		t.Fatal("explicitly rejected UI work was classified for runtime observation")
	}
}
