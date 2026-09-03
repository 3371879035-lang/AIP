package e2e_test

import (
	"testing"

	"reasonix/internal/agent/testutil"
	reasonixruntime "reasonix/internal/aip/execution/reasonix"
	"reasonix/internal/provider"
)

func TestScenarioB_ReasonixWorkerSuccessIsOwnedByAIP(t *testing.T) {
	model := testutil.NewMock("reasonix-worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "read-1", Name: "read_file", Arguments: `{"path":"config/app.json"}`,
		}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-1", Name: "write_file", Arguments: `{"path":"config/app.json","content":"{\n  \"name\": \"sample\",\n  \"export\": {\n    \"enabled\": true,\n    \"directory\": \"output\"\n  },\n  \"retention_days\": 14\n}\n"}`,
		}}},
		testutil.Turn{Text: "candidate prepared"},
	)

	assertScenarioASuccessIsOwnedByAIP(t, reasonixruntime.New(model))
}
