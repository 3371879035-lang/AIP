package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"reasonix/internal/agent/testutil"
	aipapp "reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/provider"
)

type toolsetIDs struct{ next atomic.Int64 }

func (s *toolsetIDs) Next(kind string) (string, error) {
	return fmt.Sprintf("%s-%d", kind, s.next.Add(1)), nil
}

func TestComposeRejectsUnsupportedToolsBeforeCreatingState(t *testing.T) {
	root := t.TempDir()
	_, err := aipapp.Compose(context.Background(), aipapp.Options{
		InteractionProvider: testutil.NewMock("interaction"), ExecutionProvider: testutil.NewMock("execution"),
		ExecutionTools: []string{"todo_write"}, Harness: composeHarness{},
		StateRoot: root, CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: composeIDs{},
	})
	if err == nil {
		t.Fatal("unsupported tool accepted")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("invalid toolset created state: %v", err)
	}
}

func TestComposedRunUsesSelectedToolAndAIPOutcome(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "visible.txt"), []byte("input"), 0600); err != nil {
		t.Fatal(err)
	}
	interactionModel := testutil.NewMock("interaction", testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "decision", Name: "aip_submit_turn",
		Arguments: `{"disposition":"run","message":"Inspect and report the project contents.","task_contract":{"goal":"Inspect the project","observable_results":["A report of the project contents"]}}`,
	}}})
	executionModel := testutil.NewMock("execution",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "list", Name: "ls", Arguments: `{"path":"."}`}}},
		testutil.Turn{Text: "Everything is done and verified."},
	)
	turnHost, err := aipapp.Compose(context.Background(), aipapp.Options{
		InteractionProvider: interactionModel, ExecutionProvider: executionModel,
		ExecutionTools: []string{"ls"}, Harness: composeHarness{},
		StateRoot: t.TempDir(), CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: &toolsetIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Inspect the project and report its contents.", Workspace: source,
		Authority: authority.Selection{Profile: authority.Protected},
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunID == "" || receipt.Verification == outcome.Verified {
		t.Fatalf("worker controlled AIP outcome: %+v", receipt)
	}
	requests := executionModel.Requests()
	if len(requests) != 2 || len(requests[0].Tools) != 1 || requests[0].Tools[0].Name != "ls" {
		t.Fatalf("configured catalog was not used: requests=%d", len(requests))
	}
	found := false
	for _, msg := range requests[1].Messages {
		if msg.Role == provider.RoleTool && strings.Contains(msg.Content, "visible.txt") {
			found = true
		}
	}
	if !found || len(receipt.EvidenceIDs) == 0 {
		t.Fatal("missing actual tool result or persisted evidence")
	}
}
