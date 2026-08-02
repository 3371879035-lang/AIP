package semantic

import "testing"

func TestEvalPureFunctionHandlesNormalAndBoundaryInputs(t *testing.T) {
	fn := PureFunction{ID: "reverse", Parameters: map[string]ValueType{"input": TypeString}, Returns: TypeString,
		Body: Expr{Kind: "call", Type: TypeString, Name: "reverse", Args: []Expr{{Kind: "parameter", Type: TypeString, Name: "input"}}}}
	for input, expected := range map[string]string{"abc": "cba", "": "", "你好": "好你"} {
		got, err := Eval(fn, map[string]any{"input": input})
		if err != nil || got != expected {
			t.Fatalf("input %q: got=%v err=%v expected=%q", input, got, err, expected)
		}
	}
}

func TestEvalRejectsMissingAndWrongTypedInput(t *testing.T) {
	fn := PureFunction{Parameters: map[string]ValueType{"input": TypeString}, Returns: TypeString, Body: Expr{Kind: "parameter", Type: TypeString, Name: "input"}}
	if _, err := Eval(fn, map[string]any{}); err == nil {
		t.Fatal("missing input accepted")
	}
	if _, err := Eval(fn, map[string]any{"input": 42}); err == nil {
		t.Fatal("wrong input type accepted")
	}
}

func TestEvalSupportsListRecordOptionAndResultValues(t *testing.T) {
	fn := PureFunction{Parameters: map[string]ValueType{}, Returns: TypeRecord, Body: Expr{Kind: "record", Type: TypeRecord, Fields: map[string]Expr{
		"items":  {Kind: "list", Type: TypeList, Args: []Expr{{Kind: "literal", Type: TypeInt, Value: "1"}, {Kind: "literal", Type: TypeInt, Value: "2"}}},
		"choice": {Kind: "some", Type: TypeOption, Args: []Expr{{Kind: "literal", Type: TypeString, Value: "yes"}}},
		"result": {Kind: "ok", Type: TypeResult, Args: []Expr{{Kind: "literal", Type: TypeString, Value: "done"}}},
	}}}
	value, err := Eval(fn, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	record, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("value = %#v", value)
	}
	if len(record["items"].([]any)) != 2 || record["choice"].(TaggedValue).Tag != "some" || record["result"].(TaggedValue).Tag != "ok" {
		t.Fatalf("unexpected record: %#v", record)
	}
}
