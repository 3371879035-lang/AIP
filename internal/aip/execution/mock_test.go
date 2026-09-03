package execution_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/work"
)

type runtimeFactory func(t *testing.T, script mockScript) execution.Runtime

type mockScript struct {
	writePath string
	content   string
	request   *authority.Request
	wait      bool
}

type mockRuntime struct {
	script mockScript
}

func (m mockRuntime) Execute(ctx context.Context, request execution.Request) (execution.Result, error) {
	if err := execution.ValidateRequest(request); err != nil {
		return execution.Result{}, err
	}
	if m.script.wait {
		<-ctx.Done()
		return execution.Result{}, ctx.Err()
	}
	if m.script.request != nil {
		return execution.Result{Facts: []execution.Fact{execution.NewCapabilityRequestFact(*m.script.request)}}, nil
	}
	path := filepath.Join(request.Workspace, m.script.writePath)
	if !request.Authority.AllowsWritePath(path) {
		denied := authority.Request{
			GrantID: request.Authority.ID(), RunID: request.RunID,
			RunLineageID: request.Authority.RunLineageID(), ToolName: "write_file", Path: path,
			RequiredCapabilities: []authority.Capability{authority.WriteOrDelete}, Reason: "outside current Authority",
		}
		return execution.Result{Facts: []execution.Fact{execution.NewCapabilityRequestFact(denied)}}, nil
	}
	if err := os.WriteFile(path, []byte(m.script.content), 0o600); err != nil {
		return execution.Result{}, err
	}
	return execution.Result{
		CandidateRoot: request.Workspace,
		WorkerMessage: "done and verified",
		Facts: []execution.Fact{
			execution.NewToolActionFact("write_file", path),
			execution.NewToolResultFact("write_file", "written", nil),
			execution.NewFileChangeFact(path, "created"),
			execution.NewWorkerMessageFact("done and verified"),
		},
	}, nil
}

func TestRuntimeContract(t *testing.T) {
	runRuntimeContract(t, func(t *testing.T, script mockScript) execution.Runtime {
		return mockRuntime{script: script}
	})
}

func runRuntimeContract(t *testing.T, factory runtimeFactory) {
	t.Helper()
	t.Run("changes only candidate and returns facts", func(t *testing.T) {
		request, grant := newRequest(t)
		sourceFile := filepath.Join(t.TempDir(), "source.txt")
		if err := os.WriteFile(sourceFile, []byte("unchanged"), 0o600); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(sourceFile)
		result, err := factory(t, mockScript{writePath: "result.txt", content: "candidate"}).Execute(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		if result.CandidateRoot != request.Workspace {
			t.Fatalf("CandidateRoot = %q", result.CandidateRoot)
		}
		if len(result.Facts) != 4 {
			t.Fatalf("Facts = %+v", result.Facts)
		}
		if err := execution.ValidateResult(request, result); err != nil {
			t.Fatalf("ValidateResult: %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(request.Workspace, "result.txt")); err != nil || string(data) != "candidate" {
			t.Fatalf("candidate = %q, %v", data, err)
		}
		after, _ := os.ReadFile(sourceFile)
		if string(after) != string(before) {
			t.Fatal("Runtime changed source outside candidate")
		}
		if grant.Allows(authority.SendToNetwork) {
			t.Fatal("Runtime widened the input Grant")
		}
	})

	t.Run("outside write becomes a request and does not write", func(t *testing.T) {
		request, _ := newRequest(t)
		outside := t.TempDir()
		path := filepath.Join(outside, "result.txt")
		result, err := factory(t, mockScript{writePath: path, content: "forbidden"}).Execute(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Facts) != 1 || result.Facts[0].Kind != execution.FactCapabilityRequest {
			t.Fatalf("Facts = %+v", result.Facts)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("outside path was written: %v", err)
		}
		if err := execution.ValidateResult(request, result); err != nil {
			t.Fatalf("ValidateResult: %v", err)
		}
	})

	t.Run("capability request cannot widen grant", func(t *testing.T) {
		request, grant := newRequest(t)
		denied := authority.Request{
			GrantID: grant.ID(), RunID: grant.RunID(), RunLineageID: grant.RunLineageID(),
			ToolName: "network", RequiredCapabilities: []authority.Capability{authority.SendToNetwork},
			Reason: "not granted",
		}
		result, err := factory(t, mockScript{request: &denied}).Execute(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Facts) != 1 || result.Facts[0].Kind != execution.FactCapabilityRequest {
			t.Fatalf("Facts = %+v", result.Facts)
		}
		if grant.Allows(authority.SendToNetwork) || request.Authority.Allows(authority.SendToNetwork) {
			t.Fatal("capability request widened Authority")
		}
		if err := execution.ValidateResult(request, result); err != nil {
			t.Fatalf("ValidateResult: %v", err)
		}
	})

	t.Run("cancellation stops execution", func(t *testing.T) {
		request, _ := newRequest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := factory(t, mockScript{wait: true}).Execute(ctx, request)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Execute error = %v", err)
		}
	})
}

func newRequest(t *testing.T) (execution.Request, authority.Grant) {
	t.Helper()
	workGovernor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := workGovernor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	candidate := t.TempDir()
	run, err := workGovernor.NewRun(work.NewRunParams{
		ID: "run-1", ContractRevision: contract, AuthorityGrantID: "authority-1",
		CandidateWorkspaceRoot: candidate, CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := workGovernor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authority.NewGovernor().NewFirstSliceGrant("authority-1", run, candidate)
	if err != nil {
		t.Fatal(err)
	}
	return execution.Request{
		RunID: run.ID(), AttemptID: attempt.ID(), Workspace: candidate,
		Contract: contract, Authority: grant,
	}, grant
}
