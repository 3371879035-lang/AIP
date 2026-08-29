//go:build aipdev

package aipcli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"reasonix/internal/aip/contract"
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
				// Match the host-owned production CLI policy on Windows: commands run
				// only in an AIP source snapshot when the native AppContainer path is
				// not the selected confinement mechanism.
				WindowsIsolatedFallback: runtime.GOOS == "windows",
			}
			parent := filepath.Join(runRoot, "p.jsonl")
			runErr := coordinator.Run(context.Background(), control.AIPRunRequest{
				RawInput: descriptor.Request, WorkspaceRoot: sourceRoot, SessionPath: parent, Interactive: false,
				Runtime: newDiagnosticRuntimePort(factory, "deepseek-v4-flash", parent, coordinator.MaxSteps),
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
			for _, nodeID := range []string{"inspect", "understand", "guidance", "freeze-task", "scope", "reflection", "baseline", "verifier", "acceptance-critic", "freeze-acceptance", "plan", "precheck", "builder", "harness", "checker", "l1-delivery-report", "deliver"} {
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
			for _, node := range instance.Template.Nodes {
				if node.Kind == graph.NodeMemoryRecall {
					t.Fatalf("ordinary low-risk task precompiled a memory-recall node: %#v", node)
				}
			}
			if _, err := os.Stat(filepath.Join(sessionDir, "memory-context.json")); !os.IsNotExist(err) {
				t.Fatalf("ordinary low-risk task persisted an unexpected cross-task memory projection: %v", err)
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

func configureSandboxPython(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		return
	}
	managed := ""
	if toolchains := discoverToolchainsDir(); toolchains != "" {
		managed = filepath.Join(toolchains, "python-3.12-standalone", "python", "python.exe")
	}
	candidates := []string{
		os.Getenv("AIP_PYTHON"),
		managed,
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
