package native

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/observation"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
)

type harnessNativeObserver struct{}

func (harnessNativeObserver) Preflight(context.Context, observation.Request) (observation.PreflightResult, error) {
	return observation.PreflightResult{Observer: "fixture", Version: "1", Ready: true}, nil
}
func (harnessNativeObserver) Start(context.Context, observation.Request) (observation.Session, error) {
	return observation.Session{}, nil
}
func (harnessNativeObserver) Execute(context.Context, observation.Session, semantic.InteractionCase) (observation.CaseReceipt, error) {
	return observation.CaseReceipt{}, nil
}
func (harnessNativeObserver) Collect(context.Context, observation.Session) (observation.Collection, error) {
	return observation.Collection{}, nil
}
func (harnessNativeObserver) Stop(context.Context, observation.Session) error { return nil }

func TestRuntimeObservationBackendsStayOffForNonUIRequests(t *testing.T) {
	coordinator := Coordinator{}
	starts, observers, err := coordinator.runtimeObservationBackends(t.TempDir(), "refactor parseDuration without changing behavior")
	if err != nil || len(starts) != 0 || len(observers) != 0 {
		t.Fatalf("non-UI request activated observers: starts=%v observers=%v err=%v", starts, observers, err)
	}
}

func TestRuntimeObservationBackendsUseInjectedTrustedBoundary(t *testing.T) {
	observer := harnessNativeObserver{}
	coordinator := Coordinator{
		ObservationStarts: map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "node", BaseURL: "http://127.0.0.1:4312"}},
		Observers:         map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWeb: observer},
	}
	starts, observers, err := coordinator.runtimeObservationBackends(t.TempDir(), "add a login button to the page")
	if err != nil || starts["serve"].Executable != "node" || observers[semantic.TargetWeb] == nil {
		t.Fatalf("injected observer boundary = starts=%v observers=%v err=%v", starts, observers, err)
	}
}

func TestRuntimeObservationBackendsLoadWindowsProjectCapability(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".aip"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Program.ps1"), []byte("Write-Output counter\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := "version: aip.project-observation/v1\nobservation_starts:\n  - id: start-counter\n    target: windows\n    executable: powershell\n    args: [\"-NoProfile\", \"-File\", \"Program.ps1\"]\n    evidence_paths: [Program.ps1]\n"
	if err := os.WriteFile(filepath.Join(root, ".aip", "project.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	request := "In Program.ps1, make each invocation of IncrementButton increase CounterDisplay by exactly one, starting at Count: 0. Preserve the existing AutomationIds and public window behavior, and do not add dependencies."
	if !aipruntime.RequestNeedsRuntimeObservation(request) {
		t.Fatal("windows fixture request did not activate runtime observation")
	}
	coordinator := Coordinator{ToolchainsDir: filepath.Join("D:", "AI编程项目", ".toolchains")}
	starts, observers, err := coordinator.runtimeObservationBackends(root, request)
	if err != nil {
		t.Fatal(err)
	}
	if starts["start-counter"].Executable != "powershell" || observers[semantic.TargetWindows] == nil {
		t.Fatalf("windows project capability = starts=%+v observers=%v", starts, observers)
	}
}
