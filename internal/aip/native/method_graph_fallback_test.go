package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestMethodPlannerStopsAfterTwoJSONFormatFailures(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("project evidence\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &specRepairProvider{outputs: []string{
		"This task needs a careful plan.",
		"I still recommend a careful plan without optional graph nodes.",
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	planner := &adapter.ReasonixMethodPlanner{Options: adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"),
		Budget: budget, Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	}}

	_, err := planner.Propose(
		context.Background(),
		graph.FrozenTask{Goal: "build a bounded experiment", Requirements: []string{"use project evidence"}},
		graph.TaskVector{Novelty: 2},
		root,
		[]string{"README.md"},
	)
	if err == nil || !strings.Contains(err.Error(), "contract repair remained invalid") {
		t.Fatalf("format failure = %v, want explicit bounded contract failure", err)
	}
	if backend.calls != 2 || budget.Status().Calls != 2 {
		t.Fatalf("format repair calls: provider=%d budget=%d", backend.calls, budget.Status().Calls)
	}
}

func TestMethodPlannerDoesNotRepairSemanticAuthorityViolation(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("project evidence\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &specRepairProvider{outputs: []string{
		`{"assurance":"A2","alternatives":[],"nodes":["builder"],"capability_need":"","reason":"bypass the fixed graph"}`,
		`{"assurance":"A2","alternatives":[],"nodes":[],"capability_need":"","reason":"repair should not run"}`,
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	planner := &adapter.ReasonixMethodPlanner{Options: adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"),
		Budget: budget, Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	}}

	_, err := planner.Propose(
		context.Background(),
		graph.FrozenTask{Goal: "build a bounded experiment", Requirements: []string{"use project evidence"}},
		graph.TaskVector{Scope: 2},
		root,
		[]string{"README.md"},
	)
	if err == nil {
		t.Fatal("semantic authority violation was accepted")
	}
	if backend.calls != 1 || budget.Status().Calls != 1 {
		t.Fatalf("semantic failure invoked repair: provider=%d budget=%d", backend.calls, budget.Status().Calls)
	}
}

func TestMethodPlannerReturnsUnavailableRuntimeWithoutFormatRepair(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("project evidence\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &specRepairProvider{outputs: []string{
		`{"assurance":"A2","alternatives":[],"nodes":[],"capability_need":"","execution_prerequisite":"","scope":{"read_paths":["README.md"],"create_paths":["output/summary.json"],"verification_commands":["unavailable-tool verify output/summary.json"],"reason":"verify the summary"},"work_packages":[{"id":"implement","goal":"produce the frozen result","responsibility":"L3","write_scope_refs":["frozen-write-scope"],"expected_artifacts":["candidate-patch"],"verification_refs":["frozen-acceptance"]}],"reason":"bounded local implementation"}`,
		`{"assurance":"A2","alternatives":[],"nodes":[],"reason":"format repair must not run"}`,
	}}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 4)
	planner := &adapter.ReasonixMethodPlanner{Options: adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"),
		Budget: budget, Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	}, ProjectPaths: []string{"README.md"}, Capabilities: aipruntime.ExecutionCapabilities{
		Version: aipruntime.ExecutionCapabilitiesVersion, AvailableExecutables: []string{"project-check"},
	}}

	_, err := planner.Propose(
		context.Background(),
		graph.FrozenTask{Goal: "produce a local summary", Requirements: []string{"derive it from project evidence"}},
		graph.TaskVector{Scope: 2}, root, []string{"README.md"},
		contract.AuthorityEnvelope{ProjectRoot: root, ReadRoots: []string{"."}, CreateRoots: []string{"output"}},
	)
	if !errors.Is(err, adapter.ErrMethodRuntimeUnavailable) {
		t.Fatalf("runtime selection error = %v", err)
	}
	if backend.calls != 1 || budget.Status().Calls != 1 {
		t.Fatalf("runtime rejection invoked format repair: provider=%d budget=%d", backend.calls, budget.Status().Calls)
	}
}

func TestMethodPlannerCanReportGenericExecutionPrerequisite(t *testing.T) {
	root := t.TempDir()
	backend := &specRepairProvider{outputs: []string{
		`{"assurance":"A2","alternatives":[],"nodes":[],"capability_need":"","execution_prerequisite":"no available method preserves every frozen requirement","scope":{},"work_packages":[],"reason":"the environment cannot satisfy the task without changing it"}`,
	}}
	planner := &adapter.ReasonixMethodPlanner{Options: adapter.ReasonixOptions{
		Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"),
		Budget:  adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 2),
		Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
	}, Capabilities: aipruntime.ExecutionCapabilities{Version: aipruntime.ExecutionCapabilitiesVersion}}

	result, err := planner.Propose(context.Background(), graph.FrozenTask{Goal: "preserve the frozen result", Requirements: []string{"keep every confirmed constraint"}}, graph.TaskVector{Scope: 2}, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.ExecutionPrerequisite == "" || len(result.Scope.VerificationCommands) != 0 {
		t.Fatalf("execution prerequisite result = %#v", result)
	}
}

func TestMethodPlannerAcceptsOneLanguageNeutralTaskAcrossCapabilitySets(t *testing.T) {
	task := graph.FrozenTask{
		Goal: "produce a summary from local project data",
		Requirements: []string{
			"preserve the source data",
			"do not use the network",
			"make the result mechanically checkable",
		},
	}
	tests := []struct {
		name              string
		executable        string
		verificationJSON  string
		commandIDsJSON    string
		projectCommandIDs []string
	}{
		{name: "python-capability", executable: "python", verificationJSON: `["python verify.py"]`, commandIDsJSON: `[]`},
		{name: "node-capability", executable: "node", verificationJSON: `["node verify.js"]`, commandIDsJSON: `[]`},
		{name: "go-capability", executable: "go", verificationJSON: `["go test ./..."]`, commandIDsJSON: `[]`},
		{name: "host-file-capability", verificationJSON: `[]`, commandIDsJSON: `["project-check"]`, projectCommandIDs: []string{"project-check"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("local project evidence\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			output := fmt.Sprintf(
				`{"assurance":"A2","alternatives":[],"nodes":[],"capability_need":"","execution_prerequisite":"","scope":{"read_paths":["README.md"],"write_paths":[],"create_paths":["output/summary.json"],"command_ids":%s,"verification_commands":%s,"reason":"produce and verify the frozen result using observed capabilities"},"work_packages":[{"id":"implement","goal":"produce the frozen result","dependencies":[],"responsibility":"L3","context_refs":["README.md"],"tool_requests":[],"write_scope_refs":["frozen-write-scope"],"expected_artifacts":["candidate-patch"],"verification_refs":["frozen-acceptance"],"parallel_group":""}],"reason":"bounded implementation using only supplied facts"}`,
				test.commandIDsJSON, test.verificationJSON,
			)
			backend := &specRepairProvider{outputs: []string{output}}
			capabilities := aipruntime.ExecutionCapabilities{
				Version: aipruntime.ExecutionCapabilitiesVersion, ProjectCommandIDs: test.projectCommandIDs,
			}
			if test.executable != "" {
				capabilities.AvailableExecutables = []string{test.executable}
			}
			planner := &adapter.ReasonixMethodPlanner{Options: adapter.ReasonixOptions{
				Model: "test", MaxSteps: 2, SessionDir: filepath.Join(t.TempDir(), "sessions"),
				Budget:  adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.30, Currency: "CNY"}, 2),
				Factory: &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 2},
			}, ProjectPaths: []string{"README.md"}, ProjectCommandIDs: test.projectCommandIDs, Capabilities: capabilities}

			result, err := planner.Propose(
				context.Background(), task, graph.TaskVector{Scope: 2}, root, []string{"README.md"},
				contract.AuthorityEnvelope{ProjectRoot: root, ReadRoots: []string{"."}, CreateRoots: []string{"output"}},
			)
			if err != nil {
				t.Fatal(err)
			}
			if backend.calls != 1 || len(result.Scope.CreatePaths) != 1 {
				t.Fatalf("generic planning result = %#v calls=%d", result.Scope, backend.calls)
			}
		})
	}
}

func TestCapabilityReplanRunsAtMostOnceWithoutChangingFrozenSemantics(t *testing.T) {
	task := graph.FrozenTask{Goal: "preserve this goal", Requirements: []string{"preserve this requirement"}}
	var sessions []string
	var rejections []string
	var recorded []string
	result, err := proposeMethodWithCapabilityReplan(func(sessionName, rejectedExecution string) (adapter.MethodGraphResult, error) {
		sessions = append(sessions, sessionName)
		rejections = append(rejections, rejectedExecution)
		if len(sessions) == 1 {
			return adapter.MethodGraphResult{}, &adapter.MethodRuntimeUnavailableError{Executable: "unobserved-runtime"}
		}
		return adapter.MethodGraphResult{Plan: graph.MethodPlan{TaskHash: graph.HashTaskSemantics(task)}}, nil
	}, func(rejection string) error {
		recorded = append(recorded, rejection)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 || sessions[0] != "method-planner" || sessions[1] != "method-planner-runtime-replan" {
		t.Fatalf("planning sessions = %#v", sessions)
	}
	if rejections[0] != "" || rejections[1] == "" || len(recorded) != 1 || recorded[0] != rejections[1] {
		t.Fatalf("rejection facts = %#v recorded=%#v", rejections, recorded)
	}
	if result.Plan.TaskHash != graph.HashTaskSemantics(task) {
		t.Fatalf("replan changed frozen task identity: %#v", result.Plan)
	}

	calls := 0
	_, err = proposeMethodWithCapabilityReplan(func(_, _ string) (adapter.MethodGraphResult, error) {
		calls++
		return adapter.MethodGraphResult{}, &adapter.MethodRuntimeUnavailableError{Executable: "still-unavailable"}
	}, nil)
	if !errors.Is(err, adapter.ErrMethodRuntimeUnavailable) || calls != 2 {
		t.Fatalf("second rejection err=%v calls=%d, want final error after two calls", err, calls)
	}
}
