package execution_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
)

var _ interface {
	Execute(context.Context, execution.Request) (execution.Result, error)
} = (*execution.Engine)(nil)

func TestRuntimeResultCannotOwnProductOutcomes(t *testing.T) {
	forbidden := []string{"runstate", "completed", "verified", "delivery", "authorityapproved", "userstatus", "acceptance"}
	checkFields(t, reflect.TypeOf(execution.Result{}), forbidden)
	checkFields(t, reflect.TypeOf(execution.Fact{}), forbidden)
}

func TestSetupFailureCannotEraseImplementationFacts(t *testing.T) {
	request, _ := newRequest(t)
	for _, fact := range []execution.Fact{
		execution.NewToolActionFact("write_file", ""),
		execution.NewToolResultFact("write_file", "ok", nil),
		execution.NewFileChangeFact(filepath.Join(request.Workspace, "x"), "created"),
		execution.NewExecutionErrorFact(errors.New("implementation failed")),
	} {
		result := execution.Result{CandidateRoot: request.Workspace, Facts: []execution.Fact{fact, execution.NewSetupErrorFact(errors.New("not started"))}}
		if err := execution.ValidateResult(request, result); err == nil {
			t.Errorf("setup claim erased %s", fact.Kind)
		}
	}
}

func TestWorkerReportHasOneFactSource(t *testing.T) {
	request, _ := newRequest(t)
	for _, tc := range []struct {
		name  string
		facts []execution.Fact
		valid bool
	}{
		{"silent", nil, true},
		{"report", []execution.Fact{execution.NewWorkerMessageFact("Implemented export; deployment not tested.")}, true},
		{"duplicate", []execution.Fact{execution.NewWorkerMessageFact("done"), execution.NewWorkerMessageFact("done")}, false},
		{"conflicting", []execution.Fact{execution.NewWorkerMessageFact("done"), execution.NewWorkerMessageFact("failed")}, false},
		{"empty", []execution.Fact{execution.NewWorkerMessageFact(" ")}, false},
		{"setup contradicts report", []execution.Fact{execution.NewWorkerMessageFact("implemented"), execution.NewSetupErrorFact(errors.New("not started"))}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := execution.ValidateResult(request, execution.Result{CandidateRoot: request.Workspace, Facts: tc.facts})
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%t, got %v", tc.valid, err)
			}
		})
	}
}

func checkFields(t *testing.T, typ reflect.Type, forbidden []string) {
	t.Helper()
	for index := 0; index < typ.NumField(); index++ {
		name := strings.ToLower(typ.Field(index).Name)
		for _, fragment := range forbidden {
			if strings.Contains(name, fragment) {
				t.Fatalf("%s.%s gives execution ownership of product outcome %q", typ.Name(), typ.Field(index).Name, fragment)
			}
		}
	}
}

func TestFactKindsAreExecutionObservationsOnly(t *testing.T) {
	want := []execution.FactKind{
		execution.FactToolAction,
		execution.FactToolResult,
		execution.FactFileChange,
		execution.FactCapabilityRequest,
		execution.FactWorkerMessage,
		execution.FactExecutionError,
	}
	seen := map[execution.FactKind]bool{}
	for _, kind := range want {
		if kind == "" || seen[kind] {
			t.Fatalf("invalid Fact kind %q", kind)
		}
		seen[kind] = true
	}
}

func TestValidateResultRejectsWorkerClaimsOutsideRequest(t *testing.T) {
	request, grant := newRequest(t)
	outside := t.TempDir()
	cases := []struct {
		name   string
		result execution.Result
	}{
		{name: "foreign candidate", result: execution.Result{CandidateRoot: outside}},
		{name: "foreign file change", result: execution.Result{Facts: []execution.Fact{
			execution.NewFileChangeFact(filepath.Join(outside, "x"), "created"),
		}}},
		{name: "foreign capability request", result: execution.Result{Facts: []execution.Fact{
			execution.NewCapabilityRequestFact(authority.Request{
				GrantID: "other-grant", RunID: grant.RunID(), RunLineageID: grant.RunLineageID(),
				ToolName: "write_file", Reason: "not granted",
			}),
		}}},
		{name: "untyped worker message", result: execution.Result{Facts: []execution.Fact{
			{WorkerOutput: &execution.WorkerOutput{Text: "done"}},
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := execution.ValidateResult(request, tc.result); err == nil {
				t.Fatal("ValidateResult accepted an out-of-contract Worker result")
			}
		})
	}
}

func workerReport(t *testing.T, result execution.Result) string {
	t.Helper()
	var reports []string
	for _, fact := range result.Facts {
		if fact.WorkerOutput != nil {
			reports = append(reports, fact.WorkerOutput.Text)
		}
	}
	if len(reports) != 1 {
		t.Fatalf("expected one worker report fact, got %v", reports)
	}
	return reports[0]
}
