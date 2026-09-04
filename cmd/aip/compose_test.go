package main

import (
	"context"
	"reflect"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/outcome"
)

func TestComposeOptionsDoNotAcceptWholeRuntime(t *testing.T) {
	typ := reflect.TypeOf(ComposeOptions{})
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
	turnHost, err := Compose(context.Background(), ComposeOptions{
		InteractionProvider: interactionModel, ExecutionProvider: executionModel, Harness: composeHarness{},
		StateRoot: t.TempDir(), CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: composeIDs{},
	})
	if err != nil || turnHost == nil {
		t.Fatalf("Compose = %v, %v", turnHost, err)
	}
}

func TestComposeRejectsImplicitOwnership(t *testing.T) {
	if _, err := Compose(context.Background(), ComposeOptions{}); err == nil {
		t.Fatal("Compose accepted missing explicit ports")
	}
}
