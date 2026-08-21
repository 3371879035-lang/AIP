package graph

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileRunJournalCommitsAndLoadsHashChain(t *testing.T) {
	instance, err := Compile(testTemplate(), testTask())
	if err != nil {
		t.Fatal(err)
	}
	journal := NewFileRunJournal(t.TempDir())
	first, err := journal.Commit(context.Background(), RunSnapshot{Graph: instance}, nil)
	if err != nil {
		t.Fatal(err)
	}
	instance.State["inspect"] = GraphState{Status: Passed, Iterations: 1}
	write, err := newNodeWrite(instance, testTemplate().Nodes[0], 1, NodeReceipt{NodeID: "inspect", Role: RoleAligner, Status: Passed}, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := journal.Commit(context.Background(), RunSnapshot{Graph: instance}, []NodeWrite{write})
	if err != nil {
		t.Fatal(err)
	}
	if second.Sequence != 2 || second.PreviousHash != first.Hash {
		t.Fatalf("invalid chain: first=%#v second=%#v", first, second)
	}
	loaded, err := journal.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Hash != second.Hash || loaded.Snapshot.Graph.State["inspect"].Status != Passed {
		t.Fatalf("journal recovered wrong state: %#v", loaded)
	}
}

func TestFileRunJournalRejectsTamperedTail(t *testing.T) {
	dir := t.TempDir()
	instance, err := Compile(testTemplate(), testTask())
	if err != nil {
		t.Fatal(err)
	}
	journal := NewFileRunJournal(dir)
	commit, err := journal.Commit(context.Background(), RunSnapshot{Graph: instance}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("journal entries: %v, %v", entries, err)
	}
	path := filepath.Join(dir, entries[0].Name())
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored RunCommit
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	stored.Snapshot.Graph.State["inspect"] = GraphState{Status: Passed}
	data, err = json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.Load(context.Background()); err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("tampered commit %s was accepted: %v", commit.Hash, err)
	}
}

type failingRunJournal struct{ err error }

func (j failingRunJournal) Commit(context.Context, RunSnapshot, []NodeWrite) (RunCommit, error) {
	return RunCommit{}, j.err
}

func (j failingRunJournal) Load(context.Context) (RunCommit, error) {
	return RunCommit{}, ErrNoRunCommit
}

func TestRunnerStopsBeforeExecutingWhenJournalWriteFails(t *testing.T) {
	instance, err := Compile(testTemplate(), testTask())
	if err != nil {
		t.Fatal(err)
	}
	exec := &testExecutor{}
	_, err = (Runner{Executor: exec, Journal: failingRunJournal{err: errors.New("disk full")}}).Run(context.Background(), instance)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("expected persistence failure, got %v", err)
	}
	if len(exec.seen) != 0 {
		t.Fatalf("node ran without durable running state: %v", exec.seen)
	}
}

func TestExecutorRegistryRoutesByNodeKind(t *testing.T) {
	registry := NewExecutorRegistry()
	if err := registry.Register(NodeInspect, NodeExecutorFunc(func(_ context.Context, node NodeTemplate, _ GraphInstance) (NodeReceipt, error) {
		return NodeReceipt{NodeID: node.ID, Status: Passed}, nil
	})); err != nil {
		t.Fatal(err)
	}
	receipt, err := registry.Execute(context.Background(), testTemplate().Nodes[0], GraphInstance{})
	if err != nil || receipt.NodeID != "inspect" {
		t.Fatalf("registry dispatch failed: %#v, %v", receipt, err)
	}
	if err := registry.Register(NodeInspect, NodeExecutorFunc(func(context.Context, NodeTemplate, GraphInstance) (NodeReceipt, error) {
		return NodeReceipt{}, nil
	})); err == nil {
		t.Fatal("duplicate handler was accepted")
	}
}
