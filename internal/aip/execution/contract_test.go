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
		{name: "unrecorded worker message", result: execution.Result{WorkerMessage: "done"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := execution.ValidateResult(request, tc.result); err == nil {
				t.Fatal("ValidateResult accepted an out-of-contract Worker result")
			}
		})
	}
}
