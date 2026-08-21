package aipcli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/experience"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/native"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/smokefixture"
	"reasonix/internal/control"
	"reasonix/internal/event"
)

func TestNativeGraphSmoke004005006(t *testing.T) {
	configureSandboxPython(t)
	for _, caseID := range []string{"004", "005", "006"} {
		t.Run(caseID, func(t *testing.T) {
			runRoot, err := os.MkdirTemp("", "ag-"+caseID+"-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("preserved failed native smoke at %s", runRoot)
					return
				}
				_ = os.RemoveAll(runRoot)
			})
			sourceRoot := filepath.Join(runRoot, "src")
			descriptor, err := smokefixture.Write(sourceRoot, caseID)
			if err != nil {
				t.Fatal(err)
			}
			before, err := aipruntime.SnapshotProject(sourceRoot, nil)
			if err != nil {
				t.Fatal(err)
			}
			factory, scripted := smokefixture.NewScriptedFactory(descriptor)
			coordinator := &native.Coordinator{
				Factory: factory, ProjectRoot: sourceRoot, SessionDir: filepath.Join(runRoot, "s"),
				Budget: contract.Money{Amount: 1, Currency: "CNY"}, MaxModelCalls: 8, MaxSteps: 16,
				Model: "deepseek-v4-flash", WorkerKind: "reasonix", SyntheticProvider: scripted.Name(),
				// Match the host-owned production CLI policy on Windows: commands run
				// only in an AIP source snapshot when the native AppContainer path is
				// not the selected confinement mechanism.
				WindowsIsolatedFallback: runtime.GOOS == "windows",
			}
			parent := filepath.Join(runRoot, "p.jsonl")
			runErr := coordinator.Run(context.Background(), control.AIPRunRequest{
				RawInput: descriptor.Request, WorkspaceRoot: sourceRoot, SessionPath: parent, Interactive: false,
			})
			if runErr != nil {
				t.Fatalf("native graph smoke stopped: %v (status=%+v)", runErr, coordinator.Status())
			}
			status := coordinator.Status()
			if status.State != contract.StateReady {
				t.Fatalf("state=%s stage=%s stop=%s", status.State, status.Stage, status.StopReason)
			}
			after, err := aipruntime.SnapshotProject(sourceRoot, nil)
			if err != nil {
				t.Fatal(err)
			}
			if before.SHA256 != after.SHA256 {
				t.Fatal("native graph smoke modified the source fixture before user acceptance")
			}
			sessionDir := findSessionDir(runRoot, status.RunID)
			if sessionDir == "" {
				t.Fatalf("session %s was not persisted", status.RunID)
			}
			data, err := os.ReadFile(filepath.Join(sessionDir, "graph-state.json"))
			if err != nil {
				t.Fatal(err)
			}
			var instance graph.GraphInstance
			if err := json.Unmarshal(data, &instance); err != nil {
				t.Fatal(err)
			}
			for _, nodeID := range []string{"inspect", "understand", "guidance", "freeze-task", "scope", "reflection", "baseline", "verifier", "acceptance-critic", "freeze-acceptance", "memory-recall", "plan", "precheck", "builder", "harness", "checker", "l1-delivery-report", "deliver"} {
				state := instance.State[nodeID]
				if state.Status != graph.Passed && state.Status != graph.Skipped {
					t.Fatalf("node %s ended as %s: %s", nodeID, state.Status, state.Reason)
				}
			}
			for _, nodeID := range []string{"outcome-critic", "l1-arbitrate", "l2-replan", "outcome-inspect", "outcome-research", "ask-user-recovery"} {
				if _, exists := instance.State[nodeID]; exists {
					t.Fatalf("successful low-risk task precompiled dormant recovery node %s", nodeID)
				}
			}
			if reflection := instance.State["reflection"]; reflection.Status != graph.Skipped || reflection.Reason != "assurance-below-a3" {
				t.Fatalf("low-risk smoke task unexpectedly ran reflection: %#v", reflection)
			}
			if memory := instance.State["memory-recall"]; memory.Status != graph.Skipped || memory.Reason != "historical-experience-requires-explicit-user-request" {
				t.Fatalf("ordinary low-risk task unexpectedly reconstructed project experience: %#v", memory)
			}
			if _, err := os.Stat(filepath.Join(sessionDir, "memory-context.json")); !os.IsNotExist(err) {
				t.Fatalf("ordinary low-risk task persisted an unexpected historical memory context: %v", err)
			}
			manifest := readModelCallManifest(sessionDir)
			if len(manifest.Calls) == 0 {
				t.Fatal("zero model-role calls were recorded as a native experiment")
			}
			for _, call := range manifest.Calls {
				if call.Role == "pre-reflector" || call.Role == "post-reflector" {
					t.Fatalf("low-risk smoke task spent a reflection call: %#v", call)
				}
			}
		})
	}
}

func TestNativeGraphSmokeKeepsExplicitHistoryAsL1OnlyAdvice(t *testing.T) {
	configureSandboxPython(t)
	runRoot, err := os.MkdirTemp("", "ag-memory-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("preserved failed explicit-history smoke at %s", runRoot)
			return
		}
		_ = os.RemoveAll(runRoot)
	})
	sourceRoot := filepath.Join(runRoot, "src")
	descriptor, err := smokefixture.Write(sourceRoot, "004")
	if err != nil {
		t.Fatal(err)
	}
	run := func(parent, rawInput string, interactive bool) (*native.Coordinator, *smokefixture.ScriptedProvider) {
		factory, scripted := smokefixture.NewScriptedFactory(descriptor)
		coordinator := &native.Coordinator{
			Factory: factory, ProjectRoot: sourceRoot, SessionDir: filepath.Join(runRoot, "s"),
			Budget: contract.Money{Amount: 1, Currency: "CNY"}, MaxModelCalls: 8, MaxSteps: 16,
			Model: "deepseek-v4-flash", WorkerKind: "reasonix", SyntheticProvider: scripted.Name(),
		}
		if err := coordinator.Run(context.Background(), control.AIPRunRequest{
			RawInput: rawInput, WorkspaceRoot: sourceRoot, SessionPath: parent, Interactive: interactive,
			Ask: acceptHistoricalExperienceAsk(t),
		}); err != nil {
			t.Fatalf("native graph smoke stopped: %v (status=%+v)", err, coordinator.Status())
		}
		if status := coordinator.Status(); status.State != contract.StateReady {
			t.Fatalf("state=%s stage=%s stop=%s", status.State, status.Stage, status.StopReason)
		}
		return coordinator, scripted
	}
	first, _ := run(filepath.Join(runRoot, "first.jsonl"), descriptor.Request, false)
	second, scripted := run(filepath.Join(runRoot, "second.jsonl"), descriptor.Request+"\n参考以前的经验", true)
	sessionDir := findSessionDir(runRoot, second.Status().RunID)
	if sessionDir == "" {
		t.Fatal("second memory run did not persist a session directory")
	}
	var suggestions []graph.HistoricalExperienceSuggestion
	readJSONFile(t, filepath.Join(sessionDir, "historical-experience-suggestions.json"), &suggestions)
	if len(suggestions) != 1 || suggestions[0].EpisodeID == "" {
		t.Fatalf("explicit history request did not produce L1 advice: %#v", suggestions)
	}
	var l1, l2, l3 graph.ContextArbitrationView
	readJSONFile(t, filepath.Join(sessionDir, "context-l1.json"), &l1)
	readJSONFile(t, filepath.Join(sessionDir, "context-l2.json"), &l2)
	readJSONFile(t, filepath.Join(sessionDir, "context-l3.json"), &l3)
	if !contextViewContainsItem(l1, "context-explicit-history-01") {
		t.Fatalf("L1 did not receive the requested historical advice: %#v", l1)
	}
	if contextViewContainsItem(l2, "context-explicit-history-01") || contextViewContainsItem(l3, "context-explicit-history-01") {
		t.Fatalf("historical advice leaked beyond L1: l2=%#v l3=%#v", l2, l3)
	}
	for _, prompt := range scripted.Prompts() {
		if strings.Contains(prompt, "Relevant project experience (advisory only") {
			t.Fatalf("legacy Builder experience prompt survived the L1-only policy: %q", prompt)
		}
	}
	if first.Status().State != contract.StateReady {
		t.Fatal("first run did not produce a verified episode")
	}
}

func contextViewContainsItem(view graph.ContextArbitrationView, id string) bool {
	for _, item := range append(append([]graph.ContextItem(nil), view.Focal...), view.Ambient...) {
		if item.ID == id {
			return true
		}
	}
	return false
}

func TestNativeGraphSmokeRejectsInvalidatedProjectExperience(t *testing.T) {
	configureSandboxPython(t)
	runRoot, err := os.MkdirTemp("", "ag-memory-reject-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runRoot) })
	sourceRoot := filepath.Join(runRoot, "src")
	descriptor, err := smokefixture.Write(sourceRoot, "004")
	if err != nil {
		t.Fatal(err)
	}
	run := func(parent, rawInput string, interactive bool) (*native.Coordinator, *smokefixture.ScriptedProvider) {
		factory, scripted := smokefixture.NewScriptedFactory(descriptor)
		coordinator := &native.Coordinator{
			Factory: factory, ProjectRoot: sourceRoot, SessionDir: filepath.Join(runRoot, "s"),
			Budget: contract.Money{Amount: 1, Currency: "CNY"}, MaxModelCalls: 8, MaxSteps: 16,
			Model: "deepseek-v4-flash", WorkerKind: "reasonix", SyntheticProvider: scripted.Name(),
		}
		if err := coordinator.Run(context.Background(), control.AIPRunRequest{
			RawInput: rawInput, WorkspaceRoot: sourceRoot, SessionPath: parent, Interactive: interactive,
			Ask: acceptHistoricalExperienceAsk(t),
		}); err != nil {
			t.Fatalf("native graph smoke stopped: %v (status=%+v)", err, coordinator.Status())
		}
		return coordinator, scripted
	}
	first, _ := run(filepath.Join(runRoot, "first.jsonl"), descriptor.Request, false)
	projectKey, err := contract.SHA256(struct {
		ProjectRoot string `json:"project_root"`
	}{ProjectRoot: filepath.Clean(sourceRoot)})
	if err != nil {
		t.Fatal(err)
	}
	memoryStore := experience.NewStore(filepath.Join(runRoot, "s", "aip-experience", projectKey[:16]))
	episodes, err := memoryStore.Episodes()
	if err != nil || len(episodes) != 1 {
		t.Fatalf("first run episodes=%#v err=%v", episodes, err)
	}
	if _, err := memoryStore.AppendInvalidation(experience.Invalidation{
		ID: "stale-after-policy-change", EpisodeID: episodes[0].ID,
		Reason:      "the project policy changed and the old procedure is no longer applicable",
		EvidenceIDs: []string{"policy-change-revision"},
	}); err != nil {
		t.Fatal(err)
	}
	second, scripted := run(filepath.Join(runRoot, "second.jsonl"), descriptor.Request+"\n参考以前的经验", true)
	sessionDir := findSessionDir(runRoot, second.Status().RunID)
	data, err := os.ReadFile(filepath.Join(sessionDir, "memory-context.json"))
	if err != nil {
		t.Fatal(err)
	}
	var projection experience.ContextProjection
	if err := json.Unmarshal(data, &projection); err != nil {
		t.Fatal(err)
	}
	if len(projection.Records) != 0 {
		t.Fatalf("invalidated experience reached Builder context after an explicit request: %#v", projection)
	}
	for _, prompt := range scripted.Prompts() {
		if strings.Contains(prompt, episodes[0].ID) || strings.Contains(prompt, "Relevant project experience (advisory only") {
			t.Fatalf("invalidated experience leaked into a model prompt: %q", prompt)
		}
	}
	if first.Status().State != contract.StateReady || second.Status().State != contract.StateReady {
		t.Fatalf("paired invalidation runs did not stay technically independent: first=%s second=%s", first.Status().State, second.Status().State)
	}
}

func acceptHistoricalExperienceAsk(t *testing.T) func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error) {
	t.Helper()
	return func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		if len(questions) != 1 || len(questions[0].Options) < 1 {
			return nil, fmt.Errorf("unexpected interactive question while confirming historical experience: %#v", questions)
		}
		question := questions[0]
		if !strings.HasPrefix(question.ID, "aip-history-reuse-") && question.ID != "aip-result" {
			return nil, fmt.Errorf("unexpected interactive authority request while confirming historical experience: %#v", questions)
		}
		return []event.AskAnswer{{
			QuestionID: question.ID,
			Selected:   []string{question.Options[0].Label},
		}}, nil
	}
}

func readJSONFile(t *testing.T, path string, target any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatal(err)
	}
}

func configureSandboxPython(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		return
	}
	candidates := []string{
		os.Getenv("AIP_PYTHON"),
		`C:\Program Files (x86)\Microsoft Visual Studio\Shared\Python39_64\python.exe`,
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			t.Setenv("AIP_PYTHON", candidate)
			return
		}
	}
	t.Skip("no AppContainer-compatible Python interpreter is available")
}
