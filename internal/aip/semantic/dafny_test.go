package semantic

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestEmitDafnyUsesExplicitContract(t *testing.T) {
	param := Expr{Kind: "parameter", Type: TypeInt, Name: "input"}
	fn := PureFunction{ID: "identity", Parameters: map[string]ValueType{"input": TypeInt}, Returns: TypeInt, Body: param,
		Requires: []Expr{{Kind: "call", Type: TypeBool, Name: "equal", Args: []Expr{param, param}}},
		Ensures:  []Expr{{Kind: "call", Type: TypeBool, Name: "equal", Args: []Expr{{Kind: "parameter", Type: TypeInt, Name: "result"}, param}}}}
	source, status, err := EmitDafny(fn)
	if err != nil {
		t.Fatal(err)
	}
	if status != FormalSupported || !strings.Contains(source, "requires input == input") || !strings.Contains(source, "ensures result == input") {
		t.Fatalf("status=%s source=%s", status, source)
	}
}

func TestDafnyMarksUnsupportedPureFunctionNotApplicable(t *testing.T) {
	fn := PureFunction{ID: "record", Returns: TypeRecord, Body: Expr{Kind: "record", Type: TypeRecord}}
	_, status, err := EmitDafny(fn)
	if err != nil || status != FormalNotApplicable {
		t.Fatalf("status=%s err=%v", status, err)
	}
}

func TestVerifyDafnyDoesNotClaimProofWhenExecutableMissing(t *testing.T) {
	fn := PureFunction{ID: "identity", Parameters: map[string]ValueType{"input": TypeInt}, Returns: TypeInt,
		Body: Expr{Kind: "parameter", Type: TypeInt, Name: "input"}}
	receipt := VerifyDafny(context.Background(), fn, `Z:\missing\dafny.exe`)
	if receipt.Status != FormalUnavailable || receipt.Proven {
		t.Fatalf("unexpected receipt: %#v", receipt)
	}
}

func TestVerifyDafnyWithConfiguredBackend(t *testing.T) {
	executable := os.Getenv("AIP_DAFNY_BIN")
	if executable == "" {
		t.Skip("AIP_DAFNY_BIN is not configured")
	}
	param := Expr{Kind: "parameter", Type: TypeInt, Name: "input"}
	fn := PureFunction{ID: "identity", Parameters: map[string]ValueType{"input": TypeInt}, Returns: TypeInt, Body: param,
		Ensures: []Expr{{Kind: "call", Type: TypeBool, Name: "equal", Args: []Expr{{Kind: "parameter", Type: TypeInt, Name: "result"}, param}}}}
	receipt := VerifyDafny(context.Background(), fn, executable)
	if receipt.Status != FormalProven || !receipt.Proven {
		t.Fatalf("formal verification failed: %#v", receipt)
	}
}
