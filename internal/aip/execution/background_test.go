package execution_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/jobs"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
)

type backgroundRouter map[string]*backgroundModel

func (backgroundRouter) Name() string { return "background-router" }

func (r backgroundRouter) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	for i := len(request.Messages) - 1; i >= 0; i-- {
		message := request.Messages[i]
		data, found := strings.CutPrefix(message.Content, "Current task data:\n")
		if message.Role == provider.RoleUser && found {
			var current struct {
				Workspace string `json:"candidate_workspace"`
			}
			if err := json.Unmarshal([]byte(data), &current); err != nil {
				return nil, err
			}
			if model := r[current.Workspace]; model != nil {
				return model.Stream(ctx, request)
			}
			break
		}
	}
	return nil, fmt.Errorf("unknown test workspace")
}

type backgroundModel struct {
	provider.Provider
	manager    *jobs.Manager
	beforeNext func()
}

func (m *backgroundModel) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	if m.manager == nil {
		m.manager, _ = jobs.FromContext(ctx)
	} else if m.beforeNext != nil {
		f := m.beforeNext
		m.beforeNext = nil
		f()
	}
	return m.Provider.Stream(ctx, request)
}

func backgroundRequest(t *testing.T) execution.Request {
	t.Helper()
	extra := []authority.Capability{authority.ExecuteLocalProcess}
	if !sandbox.Available() {
		extra = append(extra, authority.UnconfinedHostProcess)
	}
	request, _ := newRequestWithCapabilities(t, extra...)
	return request
}

func backgroundCall(t *testing.T, command string) testutil.Turn {
	t.Helper()
	return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "start", Name: "bash", Arguments: `{"command":` + quoteJSON(t, command) + `,"run_in_background":true}`}}}
}

func TestEngineCollectsBackgroundShellOutput(t *testing.T) {
	request := backgroundRequest(t)
	model := &backgroundModel{Provider: testutil.NewMock("background",
		backgroundCall(t, "echo background-result"),
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "collect", Name: "wait", Arguments: `{"job_ids":["bash-1"]}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "output", Name: "bash_output", Arguments: `{"job_id":"bash-1"}`}}},
		testutil.Turn{Text: "collected the process output"},
	)}
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"wait", "bash_output"} {
		found := false
		for _, fact := range result.Facts {
			if fact.ToolResult != nil && fact.ToolResult.ToolName == name && fact.ToolResult.Error == "" && strings.Contains(fact.ToolResult.Output, "background-result") {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s did not collect background output: %+v", name, result.Facts)
		}
	}
	if model.manager == nil || len(model.manager.Running()) != 0 {
		t.Fatal("background process lifetime was not owned by this execution")
	}
	if err := execution.ValidateResult(request, result); err != nil {
		t.Fatal(err)
	}
}

func TestEngineStopsBackgroundWritersBeforeReturning(t *testing.T) {
	for _, ending := range []string{"uncollected", "cancelled", "kill_shell"} {
		t.Run(ending, func(t *testing.T) {
			request := backgroundRequest(t)
			command := "printf started > started.txt; sleep 30; printf late > late.txt"
			if sandbox.ResolveShell("", "", nil).Kind == sandbox.ShellPowerShell {
				command = "Set-Content started.txt started; Start-Sleep -Seconds 30; Set-Content late.txt late"
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			turns := []testutil.Turn{backgroundCall(t, command)}
			if ending == "kill_shell" {
				turns = append(turns, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "kill", Name: "kill_shell", Arguments: `{"job_id":"bash-1"}`}}})
			}
			turns = append(turns, testutil.Turn{Text: "finished working"})
			model := &backgroundModel{Provider: testutil.NewMock("background-stop", turns...)}
			model.beforeNext = func() {
				deadline := time.Now().Add(5 * time.Second)
				for {
					if _, err := os.Stat(filepath.Join(request.Workspace, "started.txt")); err == nil {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("background writer did not start")
					}
					time.Sleep(10 * time.Millisecond)
				}
				if ending == "cancelled" {
					cancel()
				}
			}
			engine, err := execution.NewEngine(model)
			if err != nil {
				t.Fatal(err)
			}
			result, err := engine.Execute(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			if model.manager == nil || len(model.manager.Running()) != 0 {
				t.Fatal("execution returned while a background writer was still alive")
			}
			if _, err := os.Stat(filepath.Join(request.Workspace, "late.txt")); !os.IsNotExist(err) {
				t.Fatalf("cancelled process performed its later write: %v", err)
			}
			if ending != "cancelled" {
				for _, fact := range result.Facts {
					if fact.ExecutionFailure != nil {
						t.Fatalf("drained process bypassed independent candidate verification: %+v", fact.ExecutionFailure)
					}
				}
			} else {
				interrupted := false
				for _, fact := range result.Facts {
					interrupted = interrupted || fact.ExecutionFailure != nil
				}
				if !interrupted {
					t.Fatal("user cancellation was lost during process cleanup")
				}
			}
		})
	}
}

func TestEngineBackgroundToolsDoNotGrantProcessAuthority(t *testing.T) {
	request, _ := newRequest(t)
	model := testutil.NewMock("no-process-grant", backgroundCall(t, "echo forbidden"), testutil.Turn{Text: "process unavailable"})
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	for _, schema := range model.Requests()[0].Tools {
		if schema.Name == "bash" || schema.Name == "kill_shell" {
			t.Errorf("advertised %s with local commands disabled", schema.Name)
		}
	}
	// A stale or unsolicited call is still checked, not trusted because its
	// schema was hidden.
	for _, fact := range result.Facts {
		if fact.CapabilityRequest != nil && fact.CapabilityRequest.ToolName == "bash" {
			return
		}
	}
	t.Fatalf("background launch bypassed Authority: %+v", result.Facts)
}

func TestBackgroundFailuresReachExistingRepairReview(t *testing.T) {
	request := backgroundRequest(t)
	model := testutil.NewMock("background-repair",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "w1", Name: "write_file", Arguments: `{"path":"result.txt","content":"first"}`}}},
		backgroundCall(t, "echo check-output; exit 1"),
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "check1", Name: "wait", Arguments: `{"job_ids":["bash-1"]}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "w2", Name: "write_file", Arguments: `{"path":"result.txt","content":"second"}`}}},
		backgroundCall(t, "echo check-output; exit 1"),
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "check2", Name: "wait", Arguments: `{"job_ids":["bash-2"]}`}}},
		testutil.Turn{Text: "reviewed both failed versions"},
	)
	var reviewed int
	request.Review = func(_ context.Context, checkpoint execution.RepairCheckpoint) (string, error) {
		failure := checkpoint.Failure
		if checkpoint.InterveningSuccess {
			t.Fatal("starting a background job is not a successful process exit")
		}
		if failure.ToolName != "wait" || failure.Error == "" || !strings.Contains(failure.Output, "check-output") {
			t.Fatalf("review did not receive the actual failed check: %+v", checkpoint)
		}
		reviewed++
		return "Inspect the cause before making another change.", nil
	}
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if reviewed != 2 {
		t.Fatalf("background failed versions reached repair review %d times, want 2", reviewed)
	}
}

func TestBackgroundManagersIsolateConcurrentExecutions(t *testing.T) {
	requests := []execution.Request{backgroundRequest(t), backgroundRequest(t)}
	ready, release := make(chan struct{}, 2), make(chan struct{})
	router := backgroundRouter{}
	for i, request := range requests {
		marker := fmt.Sprintf("owned-output-%d", i)
		router[request.Workspace] = &backgroundModel{
			Provider: testutil.NewMock(marker,
				backgroundCall(t, "echo "+marker),
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "collect", Name: "wait", Arguments: `{"job_ids":["bash-1"]}`}}},
				testutil.Turn{Text: "output collected"},
			),
			beforeNext: func() { ready <- struct{}{}; <-release },
		}
	}
	engine, err := execution.NewEngine(router)
	if err != nil {
		t.Fatal(err)
	}
	type completed struct {
		index  int
		result execution.Result
		err    error
	}
	done := make(chan completed, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for i, request := range requests {
		go func() {
			result, err := engine.Execute(ctx, request)
			done <- completed{i, result, err}
		}()
	}
	for range requests {
		select {
		case <-ready:
		case <-ctx.Done():
			close(release)
			for range requests {
				<-done
			}
			t.Fatal("independent background executions did not overlap")
		}
	}
	close(release)
	for range requests {
		got := <-done
		if got.err != nil {
			t.Fatal(got.err)
		}
		found := false
		for _, fact := range got.result.Facts {
			if fact.ToolResult != nil && fact.ToolResult.ToolName == "wait" {
				own := fmt.Sprintf("owned-output-%d", got.index)
				other := fmt.Sprintf("owned-output-%d", 1-got.index)
				found = strings.Contains(fact.ToolResult.Output, own) && !strings.Contains(fact.ToolResult.Output, other)
			}
		}
		if !found {
			t.Fatalf("cross-execution output or missing collection: %+v", got.result.Facts)
		}
	}
	if router[requests[0].Workspace].manager == router[requests[1].Workspace].manager {
		t.Fatal("independent executions shared a process manager")
	}
}
