package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	aipapp "reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestComposeOptionsDoNotAcceptWholeRuntime(t *testing.T) {
	typ := reflect.TypeOf(aipapp.Options{})
	if _, ok := typ.FieldByName("Runtime"); ok {
		t.Fatal("ComposeOptions still accepts a whole Runtime")
	}
	for _, name := range []string{"InteractionProvider", "ExecutionProvider"} {
		if _, ok := typ.FieldByName(name); !ok {
			t.Fatalf("ComposeOptions is missing %s", name)
		}
	}
}

type composeHarness struct{}

func (composeHarness) Verify(context.Context, outcome.VerifyRequest) ([]outcome.Finding, error) {
	return nil, nil
}

type composeClock struct{}

func (composeClock) Now() time.Time { return time.Unix(100, 0).UTC() }

type composeIDs struct{}

func (composeIDs) Next(string) (string, error) { return "id-1", nil }

func TestComposeBuildsAIPTurnHostFromExplicitPorts(t *testing.T) {
	interactionModel := testutil.NewMock("interaction")
	executionModel := testutil.NewMock("execution")
	turnHost, err := aipapp.Compose(context.Background(), aipapp.Options{
		InteractionProvider: interactionModel, ExecutionProvider: executionModel, Harness: composeHarness{},
		StateRoot: t.TempDir(), CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: composeIDs{},
	})
	if err != nil || turnHost == nil {
		t.Fatalf("Compose = %v, %v", turnHost, err)
	}
}

func TestComposeRejectsImplicitOwnership(t *testing.T) {
	if _, err := aipapp.Compose(context.Background(), aipapp.Options{}); err == nil {
		t.Fatal("Compose accepted missing explicit ports")
	}
}

func TestComposeHasConcreteDefaultHarness(t *testing.T) {
	turnHost, err := aipapp.Compose(context.Background(), aipapp.Options{
		InteractionProvider: testutil.NewMock("interaction"), ExecutionProvider: testutil.NewMock("execution"),
		StateRoot: t.TempDir(), CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: composeIDs{},
	})
	if err != nil || turnHost == nil {
		t.Fatalf("default verification composition = %v, %v", turnHost, err)
	}
}

type advancingComposeIDs struct{ count int }

func (ids *advancingComposeIDs) Next(kind string) (string, error) {
	ids.count++
	return fmt.Sprintf("%s-%d", kind, ids.count), nil
}

func TestComposeRequestedInspectionRunsThroughHost(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "marker.txt"), []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	interactionModel := testutil.NewMock("interaction", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "intent", Name: "aip_submit_turn", Arguments: `{"disposition":"run","message":"Check the release marker.","task_contract":{"goal":"inspect release marker","observable_results":["the release marker says ready"]}}`}}})
	sharedModel := testutil.NewMock("execution-and-inspection",
		testutil.Turn{Text: "worker-claim-do-not-forward"},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: `{"path":"marker.txt"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "findings", Name: "aip_submit_inspection", Arguments: `{"findings":[{"id":"marker","condition":"Check the release marker in a tracked task.","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The current marker contains ready.","observation_ids":["read"]}]}`}}},
	)
	turnHost, err := aipapp.Compose(context.Background(), aipapp.Options{
		InteractionProvider: interactionModel, ExecutionProvider: sharedModel, StateRoot: t.TempDir(), CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: &advancingComposeIDs{},
		VerifyBeforeDelivery: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Check the release marker in a tracked task.", Workspace: source, Authority: authority.Selection{Profile: authority.Protected}})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunStatus != work.RunCompleted || receipt.Verification != outcome.Verified || receipt.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("receipt=%+v", receipt)
	}
	requests := sharedModel.Requests()
	if len(requests) != 3 || len(requests[1].Messages) != 2 {
		t.Fatalf("default inspection call path: %+v", requests)
	}
	for _, req := range requests[1:] {
		for _, message := range req.Messages {
			if strings.Contains(message.Content, "worker-claim-do-not-forward") {
				t.Fatal("shared Provider implied shared worker context")
			}
		}
	}
}

func TestComposeRejectsCompetingVerificationOwners(t *testing.T) {
	_, err := aipapp.Compose(context.Background(), aipapp.Options{
		InteractionProvider: testutil.NewMock("interaction"), ExecutionProvider: testutil.NewMock("execution"),
		VerificationProvider: testutil.NewMock("verification"), Harness: composeHarness{}, Clock: composeClock{}, IDs: composeIDs{},
	})
	if err == nil {
		t.Fatal("two verification implementations accepted")
	}
}
