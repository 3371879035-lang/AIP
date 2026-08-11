package aipcli

import (
	"context"
	"encoding/json"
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
			for _, nodeID := range []string{"inspect", "understand", "guidance", "freeze-task", "scope", "reflection", "baseline", "verifier", "acceptance-critic", "freeze-acceptance", "memory-recall", "plan", "precheck", "builder", "harness", "outcome-critic", "l1-arbitrate", "checker", "l1-delivery-report", "deliver"} {
				state := instance.State[nodeID]
				if state.Status != graph.Passed && state.Status != graph.Skipped {
					t.Fatalf("node %s ended as %s: %s", nodeID, state.Status, state.Reason)
				}
			}
			if reflection := instance.State["reflection"]; reflection.Status != graph.Skipped || reflection.Reason != "assurance-below-a3" {
				t.Fatalf("low-risk smoke task unexpectedly ran reflection: %#v", reflection)
			}
			if memory := instance.State["memory-recall"]; memory.Status != graph.Passed || memory.Reason != "experience-reconstructed" {
				t.Fatalf("low-risk smoke task did not reconstruct project experience: %#v", memory)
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

func TestNativeGraphSmokeReusesVerifiedProjectExperienceForLowRiskWork(t *testing.T) {
	configureSandboxPython(t)
	runRoot, err := os.MkdirTemp("", "ag-memory-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runRoot) })
	sourceRoot := filepath.Join(runRoot, "src")
	descriptor, err := smokefixture.Write(sourceRoot, "004")
	if err != nil {
		t.Fatal(err)
	}
	run := func(parent string) (*native.Coordinator, *smokefixture.ScriptedProvider) {
		factory, scripted := smokefixture.NewScriptedFactory(descriptor)
		coordinator := &native.Coordinator{
			Factory: factory, ProjectRoot: sourceRoot, SessionDir: filepath.Join(runRoot, "s"),
			Budget: contract.Money{Amount: 1, Currency: "CNY"}, MaxModelCalls: 8, MaxSteps: 16,
			Model: "deepseek-v4-flash", WorkerKind: "reasonix", SyntheticProvider: scripted.Name(),
		}
		if err := coordinator.Run(context.Background(), control.AIPRunRequest{
			RawInput: descriptor.Request, WorkspaceRoot: sourceRoot, SessionPath: parent, Interactive: false,
		}); err != nil {
			t.Fatalf("native graph smoke stopped: %v (status=%+v)", err, coordinator.Status())
		}
		if status := coordinator.Status(); status.State != contract.StateReady {
			t.Fatalf("state=%s stage=%s stop=%s", status.State, status.Stage, status.StopReason)
		}
		return coordinator, scripted
	}
	first, _ := run(filepath.Join(runRoot, "first.jsonl"))
	second, scripted := run(filepath.Join(runRoot, "second.jsonl"))
	sessionDir := findSessionDir(runRoot, second.Status().RunID)
	if sessionDir == "" {
		t.Fatal("second memory run did not persist a session directory")
	}
	data, err := os.ReadFile(filepath.Join(sessionDir, "memory-context.json"))
	if err != nil {
		t.Fatal(err)
	}
	var projection experience.ContextProjection
	if err := json.Unmarshal(data, &projection); err != nil {
		t.Fatal(err)
	}
	if len(projection.Records) != 1 || projection.Records[0].SuggestedUse != experience.UseAdopt {
		t.Fatalf("second low-risk run did not reconstruct an adoptable episode: %#v", projection)
	}
	projectKey, err := contract.SHA256(struct {
		ProjectRoot string `json:"project_root"`
	}{ProjectRoot: filepath.Clean(sourceRoot)})
	if err != nil {
		t.Fatal(err)
	}
	usesData, err := os.ReadFile(filepath.Join(runRoot, "s", "aip-experience", projectKey[:16], "uses.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var uses []experience.MemoryUseReceipt
	for _, line := range strings.Split(strings.TrimSpace(string(usesData)), "\n") {
		var receipt experience.MemoryUseReceipt
		if err := json.Unmarshal([]byte(line), &receipt); err != nil {
			t.Fatal(err)
		}
		uses = append(uses, receipt)
	}
	if len(uses) != 1 || uses[0].Decision != experience.UseAdopt || uses[0].Helpfulness != experience.Unknown {
		t.Fatalf("memory use receipt did not preserve the advisory, unproven result: %#v", uses)
	}
	foundWorkerMemory := false
	for _, prompt := range scripted.Prompts() {
		if strings.Contains(prompt, "Relevant project experience (advisory only") {
			foundWorkerMemory = true
			break
		}
	}
	if !foundWorkerMemory {
		t.Fatal("reconstructed experience never reached the second Worker context")
	}
	if first.Status().State != contract.StateReady {
		t.Fatal("first run did not produce a verified episode")
	}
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
	run := func(parent string) (*native.Coordinator, *smokefixture.ScriptedProvider) {
		factory, scripted := smokefixture.NewScriptedFactory(descriptor)
		coordinator := &native.Coordinator{
			Factory: factory, ProjectRoot: sourceRoot, SessionDir: filepath.Join(runRoot, "s"),
			Budget: contract.Money{Amount: 1, Currency: "CNY"}, MaxModelCalls: 8, MaxSteps: 16,
			Model: "deepseek-v4-flash", WorkerKind: "reasonix", SyntheticProvider: scripted.Name(),
		}
		if err := coordinator.Run(context.Background(), control.AIPRunRequest{
			RawInput: descriptor.Request, WorkspaceRoot: sourceRoot, SessionPath: parent, Interactive: false,
		}); err != nil {
			t.Fatalf("native graph smoke stopped: %v (status=%+v)", err, coordinator.Status())
		}
		return coordinator, scripted
	}
	first, _ := run(filepath.Join(runRoot, "first.jsonl"))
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
	second, scripted := run(filepath.Join(runRoot, "second.jsonl"))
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
		t.Fatalf("invalidated experience reached Builder context: %#v", projection)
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
