package main

import (
	"context"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
)

type composeRuntime struct{}

func (composeRuntime) Execute(context.Context, execution.Request) (execution.Result, error) {
	return execution.Result{}, nil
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
	model := testutil.NewMock("interaction")
	turnHost, err := Compose(ComposeOptions{
		Provider: model, Runtime: composeRuntime{}, Harness: composeHarness{},
		StateRoot: t.TempDir(), CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: composeIDs{},
	})
	if err != nil || turnHost == nil {
		t.Fatalf("Compose = %v, %v", turnHost, err)
	}
}

func TestComposeRejectsImplicitOwnership(t *testing.T) {
	if _, err := Compose(ComposeOptions{}); err == nil {
		t.Fatal("Compose accepted missing explicit ports")
	}
}
