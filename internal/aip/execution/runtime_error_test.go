package execution_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
)

type unavailableApprover struct{}

func (unavailableApprover) ApproveAction(context.Context, authority.Request, json.RawMessage) (bool, string, error) {
	return false, "", errors.New("approval publication unavailable")
}

func TestRuntimeFailureBeforeDispatchPreservesBufferedFacts(t *testing.T) {
	for _, cause := range []string{"approval", "denied-then-provider"} {
		t.Run(cause, func(t *testing.T) {
			policy := permission.Policy{Mode: permission.Allow}
			rules := []permission.Rule{{Tool: "write_file", Subject: "*"}}
			if cause == "approval" {
				policy.Ask = rules
			} else {
				policy.Deny = rules
			}
			request, _ := newRequestWithPolicy(t, &policy)
			request.Approver = unavailableApprover{}
			turn := testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"untouched.txt","content":"must not run"}`}}}
			if cause == "approval" {
				turn.Text = "I will update the result after approval."
			}
			model := testutil.NewMock("worker", turn, testutil.ErrorTurn(errors.New("service unavailable")))
			engine, err := execution.NewEngine(model)
			if err != nil {
				t.Fatal(err)
			}
			result, err := engine.Execute(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			if err := execution.ValidateResult(request, result); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, fact := range result.Facts {
				if f := fact.ExecutionFailure; f != nil {
					found = f.Origin == execution.FailureOriginRuntime && !f.BeforeWork
				}
				if fact.FileChange != nil {
					t.Fatal("unapproved write executed")
				}
			}
			if !found {
				t.Fatalf("buffered facts lost runtime provenance: %+v", result.Facts)
			}
			if _, err := os.Stat(filepath.Join(request.Workspace, "untouched.txt")); !os.IsNotExist(err) {
				t.Fatalf("write occurred: %v", err)
			}
		})
	}
}

func TestRuntimeFailureRetainsCompletedWorkFacts(t *testing.T) {
	for _, cause := range []string{"provider", "history-save", "response-length"} {
		t.Run(cause, func(t *testing.T) {
			request, _ := newRequest(t)
			failure := errors.New("opaque failure, not an implementation verdict")
			wantMessage := failure.Error()
			next := testutil.ErrorTurn(failure)
			if cause == "response-length" {
				next = testutil.Turn{Text: "Incomplete work report.", Usage: &provider.Usage{FinishReason: "length"}}
				wantMessage = "invalid model-tool protocol: response truncated: hit max output tokens (finish_reason=length)"
			}
			model := testutil.NewMock("worker",
				testutil.Turn{Text: "Preparing the result.", ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"partial.txt","content":"preserved work"}`}}},
				next,
			)
			if cause == "history-save" {
				wantMessage = "persist execution context: " + failure.Error()
				request.SaveMessages = func(messages []provider.Message) error {
					last := messages[len(messages)-1]
					if last.Role == provider.RoleTool && last.ToolCallID == "write" {
						return failure
					}
					return nil
				}
			}
			engine, err := execution.NewEngine(model)
			if err != nil {
				t.Fatal(err)
			}
			result, err := engine.Execute(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			if err := execution.ValidateResult(request, result); err != nil {
				t.Fatal(err)
			}
			var changed, reported, interrupted bool
			for _, fact := range result.Facts {
				changed = changed || fact.FileChange != nil
				reported = reported || fact.WorkerOutput != nil
				if f := fact.ExecutionFailure; f != nil {
					interrupted = f.Origin == execution.FailureOriginRuntime && !f.BeforeWork && f.Message == wantMessage
				}
			}
			if !changed || !reported || !interrupted {
				t.Fatalf("lost facts or wrong error origin: %+v", result.Facts)
			}
			data, err := os.ReadFile(filepath.Join(request.Workspace, "partial.txt"))
			if err != nil || string(data) != "preserved work" {
				t.Fatalf("partial work lost: %q %v", data, err)
			}
			wantCalls := 2
			if cause == "history-save" {
				wantCalls = 1
			}
			if model.CallCount() != wantCalls {
				t.Fatalf("runtime failure retried work: %d calls", model.CallCount())
			}
		})
	}
}

func TestExecutionErrorOriginRoundTripAndLegacyCompatibility(t *testing.T) {
	for _, original := range []execution.Fact{
		execution.NewExecutionErrorFact(errors.New("implementation failed")),
		execution.NewSetupErrorFact(errors.New("not started")),
		execution.NewRuntimeErrorFact(errors.New("service unavailable")),
	} {
		data, err := json.Marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		var restored execution.Fact
		if err := json.Unmarshal(data, &restored); err != nil {
			t.Fatal(err)
		}
		if err := restored.Validate(); err != nil {
			t.Fatal(err)
		}
		if *restored.ExecutionFailure != *original.ExecutionFailure {
			t.Fatalf("failure meaning changed: %s", data)
		}
	}
	var legacy execution.Fact
	if err := json.Unmarshal([]byte(`{"kind":"execution_error","execution_failure":{"message":"old failure"}}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Validate(); err != nil {
		t.Fatal(err)
	}
	if legacy.ExecutionFailure.Origin != "" || legacy.ExecutionFailure.BeforeWork {
		t.Fatal("legacy failure was silently reclassified")
	}
	legacy.ExecutionFailure.Origin = "worker-says-success"
	if err := legacy.Validate(); err == nil {
		t.Fatal("unknown runtime origin was accepted")
	}
}
