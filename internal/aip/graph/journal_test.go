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
	instance, err := Compile(testTemplate(), testTask(), testExecution())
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

func TestFileRunJournalRejectsConflictingPendingInvocation(t *testing.T) {
	journal := NewFileRunJournal(t.TempDir())
	first, err := normalizeNodeWrite(NodeWrite{
		Invocation: NodeInvocation{NodeID: "builder", Iteration: 1, InputHash: "same-input"},
		Outcome:    NodeOutcome{Receipt: NodeReceipt{NodeID: "builder", Status: Passed, OutputHash: "first"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := normalizeNodeWrite(NodeWrite{
		Invocation: NodeInvocation{NodeID: "builder", Iteration: 1, InputHash: "same-input"},
		Outcome:    NodeOutcome{Receipt: NodeReceipt{NodeID: "builder", Status: Passed, OutputHash: "second"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Stage(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if err := journal.Stage(context.Background(), second); err == nil {
		t.Fatal("conflicting invocation outcome was accepted")
	}
}

func TestFileRunJournalRejectsTamperedTail(t *testing.T) {
	dir := t.TempDir()
	instance, err := Compile(testTemplate(), testTask(), testExecution())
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

func TestRunnerResumeCommitsStagedNodeWithoutReexecution(t *testing.T) {
	ctx := context.Background()
	instance, err := Start(testTemplate(), GraphSeed{Request: "resume", WorkspaceRoot: t.TempDir(), Route: "programming"})
	if err != nil {
		t.Fatal(err)
	}
	journal := NewFileRunJournal(t.TempDir())
	if _, err := journal.Commit(ctx, RunSnapshot{Graph: instance}, nil); err != nil {
		t.Fatal(err)
	}
	node := instance.Template.Nodes[0]
	write, err := newNodeWrite(instance, node, 1, NodeReceipt{
		NodeID: node.ID, Role: node.Role, Status: Passed, Signals: map[string]string{"inspected": "true"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Stage(ctx, write); err != nil {
		t.Fatal(err)
	}
	executions := 0
	published := 0
	runner := Runner{
		Executor: NodeExecutorFunc(func(context.Context, NodeTemplate, GraphInstance) (NodeReceipt, error) {
			executions++
			return NodeReceipt{}, errors.New("staged node must not execute again")
		}),
		Journal: journal,
		OnReceipt: func(NodeReceipt) error {
			published++
			return nil
		},
	}
	snapshot, err := runner.Resume(ctx, instance)
	if err != nil {
		t.Fatal(err)
	}
	if executions != 0 || published != 1 {
		t.Fatalf("resume executions=%d published=%d", executions, published)
	}
	if state := snapshot.Graph.State[node.ID]; state.Status != Passed || state.Signals["inspected"] != "true" {
		t.Fatalf("recovered state = %+v", state)
	}
	if pending, err := journal.Pending(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("pending after resume = %+v, err=%v", pending, err)
	}
}

func TestRunSnapshotPersistsExecutionAuthority(t *testing.T) {
	ctx := context.Background()
	instance, err := Start(testTemplate(), GraphSeed{Request: "authority", WorkspaceRoot: t.TempDir(), Route: "programming"})
	if err != nil {
		t.Fatal(err)
	}
	journal := NewFileRunJournal(t.TempDir())
	candidate := CandidateCheckpoint{Version: ExecutionStateVersion, Attempt: 1, CumulativePatchSHA256: "patch", VerificationStatus: "pending"}
	want := RunSnapshot{
		Graph:               instance,
		AttemptLedger:       BuilderAttemptLedgerSnapshot{Version: ExecutionStateVersion, Limit: 3, Reservations: []BuilderAttemptReservation{{Attempt: 1, Reason: "builder"}}},
		CandidateCheckpoint: &candidate,
		Failures:            []FailureRecord{{Attempt: 1, StopReason: "verification-failed", FailureFingerprint: "failure"}},
	}
	if _, err := journal.Commit(ctx, want, nil); err != nil {
		t.Fatal(err)
	}
	loaded, err := journal.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Snapshot.AttemptLedger.Reservations) != 1 || loaded.Snapshot.CandidateCheckpoint == nil || len(loaded.Snapshot.Failures) != 1 {
		t.Fatalf("execution authority missing from snapshot: %+v", loaded.Snapshot)
	}
}

type failingRunJournal struct{ err error }

func (j failingRunJournal) Stage(context.Context, NodeWrite) error       { return j.err }
func (j failingRunJournal) Pending(context.Context) ([]NodeWrite, error) { return nil, j.err }

func (j failingRunJournal) Commit(context.Context, RunSnapshot, []NodeWrite) (RunCommit, error) {
	return RunCommit{}, j.err
}

func (j failingRunJournal) Load(context.Context) (RunCommit, error) {
	return RunCommit{}, ErrNoRunCommit
}

func TestRunnerStopsBeforeExecutingWhenJournalWriteFails(t *testing.T) {
	instance, err := Compile(testTemplate(), testTask(), testExecution())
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

func TestRunnerCommitsPreparedAuthorityBeforeExecutingNode(t *testing.T) {
	instance, err := Compile(testTemplate(), testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	journal := NewFileRunJournal(t.TempDir())
	prepared := false
	executed := false
	runner := Runner{
		Journal: journal,
		BeforeExecute: func(node NodeTemplate, _ GraphInstance) error {
			if node.ID != "inspect" {
				t.Fatalf("prepared unexpected node %q", node.ID)
			}
			prepared = true
			return nil
		},
		Executor: NodeExecutorFunc(func(_ context.Context, node NodeTemplate, _ GraphInstance) (NodeReceipt, error) {
			executed = true
			commit, loadErr := journal.Load(context.Background())
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			if !prepared || commit.Snapshot.Graph.State[node.ID].Status != Running {
				t.Fatalf("node executed before prepared authority was committed: prepared=%v state=%+v", prepared, commit.Snapshot.Graph.State[node.ID])
			}
			return NodeReceipt{NodeID: node.ID, Role: node.Role, Status: Passed}, nil
		}),
	}
	if _, err := runner.RunUntil(context.Background(), instance, "inspect"); err != nil {
		t.Fatal(err)
	}
	if !executed {
		t.Fatal("node was not executed")
	}
}

func TestRunnerPreparationFailureStopsBeforeNodeExecution(t *testing.T) {
	instance, err := Compile(testTemplate(), testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	executed := false
	result, err := (Runner{
		BeforeExecute: func(NodeTemplate, GraphInstance) error { return errors.New("attempt ledger exhausted") },
		Executor: NodeExecutorFunc(func(context.Context, NodeTemplate, GraphInstance) (NodeReceipt, error) {
			executed = true
			return NodeReceipt{}, nil
		}),
	}).RunUntil(context.Background(), instance, "inspect")
	if err == nil || !strings.Contains(err.Error(), "attempt ledger exhausted") {
		t.Fatalf("preparation failure = %v", err)
	}
	if executed || result.State["inspect"].Status != Blocked {
		t.Fatalf("executor ran after preparation failure: executed=%v state=%+v", executed, result.State["inspect"])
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
