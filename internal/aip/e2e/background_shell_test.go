package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

func TestStoppedBackgroundWorkContinuesSameRunAfterRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	source, stateRoot, candidates := copyFixture(t), t.TempDir(), t.TempDir()
	sourceHash, err := treeHash(source)
	if err != nil {
		t.Fatal(err)
	}
	ids, clock := &sequenceIDs{}, &sequenceClock{next: time.Now()}
	compose := func(parent, worker provider.Provider) *host.TurnHost {
		store := state.NewStore(stateRoot)
		wg, ag, og := persistentGovernors(t, ctx, store)
		d, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
		if err != nil {
			t.Fatal(err)
		}
		h, err := host.New(host.Dependencies{Decider: d, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{},
			Harness: newAppConfigHarness(t, source), Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
			CandidateRoot: candidates, Clock: clock, IDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	command := "printf started > process-started.txt; sleep 30; printf late > late-write.txt"
	if sandbox.ResolveShell("", "", nil).Kind == sandbox.ShellPowerShell {
		command = "Set-Content process-started.txt started; Start-Sleep -Seconds 30; Set-Content late-write.txt late"
	}
	parent := testutil.NewMock("parent", interactionTurn(`{"disposition":"run","message":"Enable export.","task_contract":{"goal":"Enable export","observable_results":["export is enabled"]}}`))
	worker := testutil.NewMock("first-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "checkpoint", Name: "write_file", Arguments: `{"path":"checkpoint-state.txt","content":"saved-progress"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "start", Name: "bash", Arguments: `{"command":` + quoted(command) + `,"run_in_background":true}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "wait-old", Name: "wait", Arguments: `{"job_ids":["bash-1"]}`}}},
		testutil.Turn{Text: "must not finish after stop"})
	h := compose(parent, worker)
	scope := rawRunScope(source)
	scope.Capabilities = append(scope.Capabilities, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess)
	finished := startTestTurn(t, h, ctx, host.TurnRequest{ConversationID: "background-continuation", RequestID: "initial",
		UserInput: "Enable export. Keep the work already performed.", Workspace: source, Authority: customSelection(scope)})
	workspace := filepath.Join(candidates, "run-1", "candidates", "run-1", "attempt-0001", "workspace")
	for {
		if _, err := os.Stat(filepath.Join(workspace, "process-started.txt")); err == nil && worker.CallCount() >= 3 {
			break
		}
		select {
		case got := <-finished:
			t.Fatalf("work ended before stop: %+v %v", got.receipt, got.err)
		case <-ctx.Done():
			t.Fatal("background process did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := h.StopExecution(ctx, "background-continuation", "run-1"); err != nil {
		t.Fatal(err)
	}
	first := <-finished
	if first.err != nil || first.receipt.RunStatus != work.RunBlocked || first.receipt.AcceptanceID != "" {
		t.Fatalf("stopped work: %+v %v", first.receipt, first.err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "late-write.txt")); !os.IsNotExist(err) {
		t.Fatalf("stopped background writer was not drained: %v", err)
	}
	store := state.NewStore(stateRoot)
	wg, _, og := persistentGovernors(t, ctx, store)
	blocked, err := store.LoadRun(wg, first.receipt.RunID)
	if err != nil {
		t.Fatal(err)
	}
	parent = testutil.NewMock("explicit-resume-does-not-reinterpret")
	worker = testutil.NewMock("resumed-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "wait-stale", Name: "wait", Arguments: `{"job_ids":["bash-1"]}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-progress", Name: "read_file", Arguments: `{"path":"checkpoint-state.txt"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "start-new", Name: "bash", Arguments: `{"command":"echo resumed-process","run_in_background":true}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "wait-new", Name: "wait", Arguments: `{"job_ids":["bash-1"]}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "finish", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "Export is enabled; earlier progress is preserved."})
	h = compose(parent, worker)
	if recovered, err := h.RecoverInterruptedRuns(ctx); err != nil || len(recovered) != 0 || worker.CallCount() != 0 {
		t.Fatalf("restart executed stopped work: %+v %v", recovered, err)
	}
	request := host.TurnRequest{ConversationID: first.receipt.ConversationID, RequestID: "resume", ContinueRunID: first.receipt.RunID}
	resumed, err := h.HandleTurn(ctx, request)
	if err != nil || resumed.RunID != first.receipt.RunID || resumed.RunStatus != work.RunCompleted || resumed.Verification != outcome.Verified || parent.CallCount() != 0 {
		t.Fatalf("resumed work: %+v %v", resumed, err)
	}
	if !requestContains(worker.Requests()[0], "checkpoint") || !requestContains(worker.Requests()[2], "saved-progress") {
		t.Fatal("restart lost the working history or preserved files")
	}
	continued, err := store.LoadRun(wg, resumed.RunID)
	if err != nil || continued.AuthorityGrantID() != blocked.AuthorityGrantID() || continued.ContractIdentity() != blocked.ContractIdentity() || len(continued.AttemptIDs()) != 1 || resumed.AttemptID != first.receipt.AttemptID {
		t.Fatalf("continuation replaced the task, changed Authority or duplicated Attempts: %+v %v", continued, err)
	}
	attempt, err := store.LoadAttempt(wg, resumed.RunID, 1)
	if err != nil || attempt.Status() != work.AttemptSucceeded || attempt.Version() != 4 || attempt.Failure() != "" {
		t.Fatalf("user stop became implementation failure: %+v %v", attempt, err)
	}
	evidence, err := store.LoadAttemptEvidence(og, wg, resumed.RunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	var stale, collected bool
	for _, record := range evidence {
		if fact, ok := record.ExecutionFact(); ok && fact.ToolResult != nil && fact.ToolResult.ToolName == "wait" {
			stale = stale || fact.ToolResult.Error != ""
			collected = collected || (fact.ToolResult.Error == "" && strings.Contains(fact.ToolResult.Output, "resumed-process"))
		}
	}
	if !stale || !collected {
		t.Fatalf("old process became successful work or new output was lost: stale=%t collected=%t", stale, collected)
	}
	before := worker.CallCount()
	if replay, err := h.HandleTurn(ctx, request); err != nil || replay.TurnID != resumed.TurnID || worker.CallCount() != before {
		t.Fatalf("resume replay duplicated work: %+v %v", replay, err)
	}
	if after, err := treeHash(source); err != nil || after != sourceHash {
		t.Fatal("stop or continuation changed the source before delivery")
	}
}

func TestBackgroundCleanupDoesNotDecideAIPAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name      string
		collected bool
		config    string
		completed bool
	}{
		{name: "collected", collected: true, config: correctConfig, completed: true},
		{name: "host-drained", config: correctConfig, completed: true},
		{name: "incomplete-candidate", config: `{}`, completed: false},
	} {
		command := "echo background-result"
		if !tc.collected {
			command = "sleep 30"
			if sandbox.ResolveShell("", "", nil).Kind == sandbox.ShellPowerShell {
				command = "Start-Sleep -Seconds 30"
			}
		}
		t.Run(tc.name, func(t *testing.T) {
			source := copyFixture(t)
			original, err := os.ReadFile(filepath.Join(source, "config/app.json"))
			if err != nil {
				t.Fatal(err)
			}
			turns := []testutil.Turn{
				{ToolCalls: []provider.ToolCall{{ID: "prepare", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(tc.config) + `}`}}},
				{ToolCalls: []provider.ToolCall{{ID: "start", Name: "bash", Arguments: `{"command":` + quoted(command) + `,"run_in_background":true}`}}},
			}
			if tc.collected {
				turns = append(turns, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "wait", Name: "wait", Arguments: `{"job_ids":["bash-1"]}`}}})
			}
			turns = append(turns, testutil.Turn{Text: "done"})
			model := testutil.NewMock("background-worker", turns...)
			turnHost, _, store, wg, og := newParallelRunHostWithState(t, model, newDetectingResources(), source)
			scope := rawRunScope(source)
			scope.Capabilities = append(scope.Capabilities, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess)
			receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
				ConversationID: "background-work", UserInput: "prepare export", Workspace: source, Authority: customSelection(scope),
			})
			if err != nil {
				t.Fatal(err)
			}
			if receipt.AcceptanceID == "" || receipt.Delivery != outcome.DeliveryCandidate {
				t.Fatalf("process cleanup skipped independent acceptance and candidate delivery: %+v", receipt)
			}
			attempt, err := store.LoadAttempt(wg, receipt.RunID, 1)
			if err != nil || attempt.Status() != work.AttemptSucceeded {
				t.Fatalf("process cleanup became a failed or interrupted implementation: %+v %v", attempt, err)
			}
			if tc.completed {
				if receipt.RunStatus != work.RunCompleted || receipt.Verification != outcome.Verified {
					t.Fatalf("completed candidate did not reach independent acceptance: %+v", receipt)
				}
			} else {
				if receipt.RunStatus != work.RunBlocked || receipt.Verification == outcome.Verified {
					t.Fatalf("worker's done report overrode the failed independent check: %+v", receipt)
				}
				acceptance, err := store.LoadAcceptance(og, wg, receipt.RunID, receipt.AcceptanceID)
				if err != nil || !acceptance.BlocksCompletion() || !strings.Contains(strings.Join(acceptance.UnmetConditions(), "\n"), "export is enabled") {
					t.Fatalf("incomplete artifact lacks an independent failure finding: %+v %v", acceptance, err)
				}
			}
			current, err := os.ReadFile(filepath.Join(source, "config/app.json"))
			if err != nil || string(current) != string(original) {
				t.Fatal("background work modified the source before delivery")
			}
		})
	}
}
