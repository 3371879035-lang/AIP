package native

import (
	"context"
	"testing"

	"reasonix/internal/aip/observation"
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
