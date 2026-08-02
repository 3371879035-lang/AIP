package semantic

import (
	"context"
	"math/rand"
	"testing"
)

func TestDifferentialCheckGoMatchesEvaluatorForNormalBoundaryAndRandomInputs(t *testing.T) {
	fn := PureFunction{ID: "reverse", Parameters: map[string]ValueType{"input": TypeString}, Returns: TypeString,
		Body: Expr{Kind: "call", Type: TypeString, Name: "reverse", Args: []Expr{{Kind: "parameter", Type: TypeString, Name: "input"}}}}
	cases := []DifferentialCase{{ID: "normal", Input: map[string]any{"input": "abc"}}, {ID: "boundary", Input: map[string]any{"input": ""}}, {ID: "unicode", Input: map[string]any{"input": "你好"}}}
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < 20; i++ {
		value := make([]rune, rng.Intn(16))
		for j := range value {
			value[j] = rune('a' + rng.Intn(26))
		}
		cases = append(cases, DifferentialCase{ID: "random", Input: map[string]any{"input": string(value)}})
	}
	receipt, err := DifferentialCheckGo(context.Background(), fn, cases, "go")
	if err != nil {
		t.Fatal(err)
	}
	if !receipt.Matched || receipt.CaseCount != len(cases) {
		t.Fatalf("unexpected receipt: %#v", receipt)
	}
}

func TestDifferentialCheckGoRejectsInvalidReferenceInputBeforeCompiling(t *testing.T) {
	fn := PureFunction{ID: "identity", Parameters: map[string]ValueType{"input": TypeString}, Returns: TypeString,
		Body: Expr{Kind: "parameter", Type: TypeString, Name: "input"}}
	if _, err := DifferentialCheckGo(context.Background(), fn, []DifferentialCase{{ID: "wrong", Input: map[string]any{"input": 1}}}, "go"); err == nil {
		t.Fatal("invalid reference input was accepted")
	}
}
