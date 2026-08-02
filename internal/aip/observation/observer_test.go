package observation

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"reasonix/internal/aip/semantic"
)

type recordingObserver struct {
	calls        []string
	manual       bool
	preflightErr error
}

type isolatedCaseObserver struct {
	starts int
	stops  int
	value  int
}

func (o *isolatedCaseObserver) Preflight(context.Context, Request) (PreflightResult, error) {
	return PreflightResult{Observer: "stateful-fixture", Version: "1", Ready: true}, nil
}

func (o *isolatedCaseObserver) Start(context.Context, Request) (Session, error) {
	o.starts++
	o.value = 0
	return Session{ID: fmt.Sprintf("session-%d", o.starts), Target: semantic.TargetWindows, ProcessID: 100 + o.starts, Observer: "stateful-fixture", ObserverVersion: "1", AutomationAvailable: true}, nil
}

func (o *isolatedCaseObserver) Execute(_ context.Context, session Session, interaction semantic.InteractionCase) (CaseReceipt, error) {
	passed := false
	switch interaction.ID {
	case "increment-first":
		o.value++
		passed = o.value == 1
	case "initial-after":
		passed = o.value == 0
	}
	return CaseReceipt{CaseID: interaction.ID, Passed: passed}, nil
}

func (o *isolatedCaseObserver) Collect(context.Context, Session) (Collection, error) {
	return Collection{}, nil
}

func (o *isolatedCaseObserver) Stop(context.Context, Session) error {
	o.stops++
	return nil
}

func (o *recordingObserver) Preflight(context.Context, Request) (PreflightResult, error) {
	o.calls = append(o.calls, "preflight")
	return PreflightResult{Observer: "fake", Version: "1.0", Ready: o.preflightErr == nil}, o.preflightErr
}

func (o *recordingObserver) Start(context.Context, Request) (Session, error) {
	o.calls = append(o.calls, "start")
	return Session{ID: "session-1", Target: semantic.TargetWeb, ProcessID: 42, Observer: "fake", ObserverVersion: "1.0"}, nil
}

func (o *recordingObserver) Execute(_ context.Context, _ Session, interaction semantic.InteractionCase) (CaseReceipt, error) {
	o.calls = append(o.calls, "execute:"+interaction.ID)
	return CaseReceipt{CaseID: interaction.ID, Passed: !o.manual, ManualReview: o.manual}, nil
}

func (o *recordingObserver) Collect(context.Context, Session) (Collection, error) {
	o.calls = append(o.calls, "collect")
	return Collection{Artifacts: []Artifact{{Kind: "snapshot", Path: "snapshot.yml", SHA256: "abc"}}}, nil
}

func (o *recordingObserver) Stop(context.Context, Session) error {
	o.calls = append(o.calls, "stop")
	return nil
}

func observerRequest() Request {
	return Request{
		WorkspaceRoot: "workspace", ArtifactsDir: "artifacts",
		Plan:  semantic.ObservationPlan{ID: "plan", Target: semantic.TargetWeb, StartCommandID: "serve", CaseIDs: []string{"case"}, ManualFallback: true},
		Cases: []semantic.InteractionCase{{ID: "case", PlanID: "plan"}},
		Start: StartSpec{CommandID: "serve", Executable: "server", BaseURL: "http://127.0.0.1:4312"},
	}
}

func TestRunProducesHashedEvidenceAndStops(t *testing.T) {
	observer := &recordingObserver{}
	receipt := Run(context.Background(), observer, observerRequest())
	if !receipt.Passed || receipt.ManualReview || receipt.ReceiptSHA256 == "" {
		t.Fatalf("receipt = %+v", receipt)
	}
	want := []string{"preflight", "start", "execute:case", "collect", "stop"}
	if len(observer.calls) != len(want) {
		t.Fatalf("calls = %v", observer.calls)
	}
	for i := range want {
		if observer.calls[i] != want[i] {
			t.Fatalf("calls[%d] = %q, want %q", i, observer.calls[i], want[i])
		}
	}
}

func TestRunDoesNotStartAfterPreflightFailure(t *testing.T) {
	observer := &recordingObserver{preflightErr: errors.New("tool missing")}
	receipt := Run(context.Background(), observer, observerRequest())
	if receipt.StopReason != "observer-preflight-failed" || len(observer.calls) != 1 {
		t.Fatalf("receipt=%+v calls=%v", receipt, observer.calls)
	}
}

func TestRunIsolatesEveryInteractionCaseInFreshApplicationState(t *testing.T) {
	observer := &isolatedCaseObserver{}
	request := Request{
		WorkspaceRoot: "workspace", ArtifactsDir: t.TempDir(),
		Plan: semantic.ObservationPlan{ID: "plan", Target: semantic.TargetWindows, StartCommandID: "start", CaseIDs: []string{"increment-first", "initial-after"}},
		Cases: []semantic.InteractionCase{
			{ID: "increment-first", PlanID: "plan"},
			{ID: "initial-after", PlanID: "plan"},
		},
		Start: StartSpec{CommandID: "start", Executable: "fixture.exe"},
	}
	receipt := Run(context.Background(), observer, request)
	if !receipt.Passed || len(receipt.Cases) != 2 {
		t.Fatalf("state leaked between interaction cases: %+v", receipt)
	}
	if observer.starts != 2 || observer.stops != 2 {
		t.Fatalf("case sessions were not isolated: starts=%d stops=%d", observer.starts, observer.stops)
	}
	if receipt.Cases[0].ProcessID == receipt.Cases[1].ProcessID {
		t.Fatalf("case receipts do not identify independent processes: %+v", receipt.Cases)
	}
}

func TestManualObservationCannotPassAutomatically(t *testing.T) {
	observer := &recordingObserver{manual: true}
	receipt := Run(context.Background(), observer, observerRequest())
	if receipt.Passed || !receipt.ManualReview || receipt.Status != StatusManualReview {
		t.Fatalf("manual receipt = %+v", receipt)
	}
}

func TestValidateRequestRejectsExternalWebURLAndCommandMismatch(t *testing.T) {
	request := observerRequest()
	request.Start.BaseURL = "https://example.com"
	if err := ValidateRequest(request); err == nil {
		t.Fatal("external URL accepted")
	}
	request = observerRequest()
	request.Start.CommandID = "other"
	if err := ValidateRequest(request); err == nil {
		t.Fatal("untrusted start command accepted")
	}
}
