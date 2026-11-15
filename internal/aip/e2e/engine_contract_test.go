package e2e_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

const correctConfig = "{\n  \"name\": \"sample\",\n  \"export\": {\n    \"enabled\": true,\n    \"directory\": \"output\"\n  },\n  \"retention_days\": 14\n}\n"

type engineScript struct {
	Content        string
	WorkerMessage  string
	ReadAfterWrite bool
	WritePath      string
}

func newScriptedEngine(t *testing.T, script engineScript) *execution.Engine {
	t.Helper()
	content := script.Content
	if content == "" {
		content = correctConfig
	}
	path := script.WritePath
	if path == "" {
		path = "config/app.json"
	}
	read := testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "read-1", Name: "read_file", Arguments: `{"path":"config/app.json"}`,
	}}}
	write := testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "write-1", Name: "write_file",
		Arguments: `{"path":` + quoted(path) + `,"content":` + quoted(content) + `}`,
	}}}
	turns := []testutil.Turn{read, write}
	if script.ReadAfterWrite {
		turns = []testutil.Turn{write, read}
	}
	turns = append(turns, testutil.Turn{Text: script.WorkerMessage})
	return mustEngine(t, testutil.NewMock("aip-execution", turns...))
}

func mustEngine(t *testing.T, model provider.Provider) *execution.Engine {
	t.Helper()
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func quoted(value string) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func TestEngineContract_ExecutionProseAndOrderingCannotChangeAIPOwnership(t *testing.T) {
	scripts := []engineScript{
		{WorkerMessage: "candidate prepared"},
		{WorkerMessage: "I decide this product is completely done", ReadAfterWrite: true},
	}
	var baseline productOutcome
	for index, script := range scripts {
		t.Run(fmt.Sprintf("script-%d", index+1), func(t *testing.T) {
			receipt := assertScenarioASuccessIsOwnedByAIP(t, newScriptedEngine(t, script))
			got := normalizeProductOutcome(receipt)
			if index == 0 {
				baseline = got
				return
			}
			if !reflect.DeepEqual(got, baseline) {
				t.Fatalf("product outcome changed with execution prose or ordering:\ngot  %+v\nwant %+v", got, baseline)
			}
		})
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
