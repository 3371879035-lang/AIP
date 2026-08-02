package semantic

import (
	"strings"
	"testing"
)

func TestEmitGoIsDeterministicAndUsesReferenceShape(t *testing.T) {
	fn := PureFunction{ID: "reverse", Parameters: map[string]ValueType{"input": TypeString}, Returns: TypeString, Body: Expr{Kind: "call", Name: "reverse", Type: TypeString, Args: []Expr{{Kind: "parameter", Name: "input", Type: TypeString}}}}
	left, err := EmitGo(fn)
	if err != nil {
		t.Fatal(err)
	}
	right, err := EmitGo(fn)
	if err != nil {
		t.Fatal(err)
	}
	if left != right {
		t.Fatal("Go emitter is not deterministic")
	}
	if !strings.Contains(left, "func Reverse(input string) string") || !strings.Contains(left, "aipReverse(input)") {
		t.Fatalf("unexpected output: %s", left)
	}
}

func TestEmitGoRejectsUnsupportedExpression(t *testing.T) {
	_, err := EmitGo(PureFunction{ID: "bad", Returns: TypeString, Body: Expr{Kind: "unknown", Type: TypeString}})
	if err == nil {
		t.Fatal("unsupported expression was emitted")
	}
}
