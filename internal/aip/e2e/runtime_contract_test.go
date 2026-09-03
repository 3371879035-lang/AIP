package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/execution"
	reasonixruntime "reasonix/internal/aip/execution/reasonix"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

const correctConfig = "{\n  \"name\": \"sample\",\n  \"export\": {\n    \"enabled\": true,\n    \"directory\": \"output\"\n  },\n  \"retention_days\": 14\n}\n"

type runtimeScript struct {
	WorkerMessage  string
	ReadAfterWrite bool
}

type runtimeCase struct {
	Name string
	New  func(t *testing.T, script runtimeScript) execution.Runtime
}

type scriptedMockRuntime struct {
	script runtimeScript
}

func (r scriptedMockRuntime) Execute(_ context.Context, request execution.Request) (execution.Result, error) {
	path := filepath.Join(request.Workspace, "config", "app.json")
	readFacts := func() []execution.Fact {
		data, err := os.ReadFile(path)
		return []execution.Fact{
			execution.NewToolActionFact("read_file", path),
			execution.NewToolResultFact("read_file", string(data), err),
		}
	}
	writeFacts := func() ([]execution.Fact, error) {
		if err := os.WriteFile(path, []byte(correctConfig), 0o600); err != nil {
			return nil, err
		}
		return []execution.Fact{
			execution.NewToolActionFact("write_file", path),
			execution.NewToolResultFact("write_file", "written", nil),
			execution.NewFileChangeFact(path, "updated"),
		}, nil
	}
	var facts []execution.Fact
	if !r.script.ReadAfterWrite {
		facts = append(facts, readFacts()...)
	}
	writes, err := writeFacts()
	if err != nil {
		return execution.Result{}, err
	}
	facts = append(facts, writes...)
	if r.script.ReadAfterWrite {
		facts = append(facts, readFacts()...)
	}
	facts = append(facts, execution.NewWorkerMessageFact(r.script.WorkerMessage))
	return execution.Result{Facts: facts, CandidateRoot: request.Workspace, WorkerMessage: r.script.WorkerMessage}, nil
}

func newReasonixScriptRuntime(t *testing.T, script runtimeScript) execution.Runtime {
	t.Helper()
	read := testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "read-1", Name: "read_file", Arguments: `{"path":"config/app.json"}`,
	}}}
	write := testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "write-1", Name: "write_file", Arguments: `{"path":"config/app.json","content":"{\n  \"name\": \"sample\",\n  \"export\": {\n    \"enabled\": true,\n    \"directory\": \"output\"\n  },\n  \"retention_days\": 14\n}\n"}`,
	}}}
	turns := []testutil.Turn{read, write}
	if script.ReadAfterWrite {
		turns = []testutil.Turn{write, read}
	}
	turns = append(turns, testutil.Turn{Text: script.WorkerMessage})
	return reasonixruntime.New(testutil.NewMock("reasonix-worker", turns...))
}

func TestRuntimeContract_MockAndReasonixShareAIPOwnership(t *testing.T) {
	cases := []runtimeCase{
		{Name: "mock", New: func(_ *testing.T, script runtimeScript) execution.Runtime {
			return scriptedMockRuntime{script: script}
		}},
		{Name: "reasonix", New: newReasonixScriptRuntime},
	}
	scripts := []runtimeScript{
		{WorkerMessage: "candidate prepared"},
		{WorkerMessage: "I decide this product is completely done", ReadAfterWrite: true},
	}
	var baseline productOutcome
	for caseIndex, runtimeCase := range cases {
		for scriptIndex, script := range scripts {
			t.Run(runtimeCase.Name+"/script-"+string(rune('1'+scriptIndex)), func(t *testing.T) {
				receipt := assertScenarioASuccessIsOwnedByAIP(t, runtimeCase.New(t, script))
				got := normalizeProductOutcome(receipt)
				if caseIndex == 0 && scriptIndex == 0 {
					baseline = got
					return
				}
				if !reflect.DeepEqual(got, baseline) {
					t.Fatalf("product outcome changed with Worker implementation or prose:\ngot  %+v\nwant %+v", got, baseline)
				}
			})
		}
	}
}

type productOutcome struct {
	Disposition  string
	Message      string
	RunStatus    work.RunStatus
	Verification outcome.VerificationStrength
	Delivery     outcome.DeliveryStatus
	ViewState    string
	ViewSummary  string
}

func normalizeProductOutcome(receipt host.Receipt) productOutcome {
	result := productOutcome{
		Disposition: string(receipt.Disposition), Message: receipt.Message, RunStatus: receipt.RunStatus,
		Verification: receipt.Verification, Delivery: receipt.Delivery,
	}
	if receipt.View != nil {
		result.ViewState = receipt.View.State
		result.ViewSummary = receipt.View.Summary
	}
	return result
}
