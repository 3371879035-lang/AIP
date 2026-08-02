package semantic

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// EmitGo is the first deterministic backend for pure_function programs. Eval
// remains the reference semantics; generated code is only trusted after it
// agrees with Eval in differential tests.
func EmitGo(fn PureFunction) (string, error) {
	if fn.ID == "" || fn.Returns == TypeAny {
		return "", fmt.Errorf("pure function requires id and concrete return type")
	}
	var out strings.Builder
	out.WriteString("package generated\n\n")
	out.WriteString("import (\n\t\"reflect\"\n\t\"strings\"\n)\n\n")
	out.WriteString("func aipReverse(value string) string { r := []rune(value); for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 { r[i], r[j] = r[j], r[i] }; return string(r) }\n")
	out.WriteString("func aipConcat(values ...string) string { var b strings.Builder; for _, value := range values { b.WriteString(value) }; return b.String() }\n")
	out.WriteString("func aipEqual(left, right any) bool { return reflect.DeepEqual(left, right) }\n\n")
	out.WriteString("type aipTagged struct { Tag string; Value any }\n\n")
	params := make([]string, 0, len(fn.Parameters))
	for name := range fn.Parameters {
		params = append(params, name)
	}
	sort.Strings(params)
	out.WriteString("func " + exportName(fn.ID) + "(")
	for i, name := range params {
		if i > 0 {
			out.WriteString(", ")
		}
		out.WriteString(name + " " + goType(fn.Parameters[name]))
	}
	out.WriteString(") " + goType(fn.Returns) + " {\n")
	expression, err := emitExpr(fn.Body)
	if err != nil {
		return "", err
	}
	out.WriteString("\treturn " + expression + "\n}\n")
	return out.String(), nil
}

func emitExpr(expr Expr) (string, error) {
	switch expr.Kind {
	case "parameter":
		return expr.Name, nil
	case "literal":
		switch expr.Type {
		case TypeString:
			return strconv.Quote(expr.Value), nil
		case TypeBool, TypeInt:
			return expr.Value, nil
		}
	case "call":
		args := make([]string, len(expr.Args))
		for i := range expr.Args {
			value, err := emitExpr(expr.Args[i])
			if err != nil {
				return "", err
			}
			args[i] = value
		}
		switch expr.Name {
		case "reverse":
			return "aipReverse(" + strings.Join(args, ", ") + ")", nil
		case "concat":
			return "aipConcat(" + strings.Join(args, ", ") + ")", nil
		case "equal":
			return "aipEqual(" + strings.Join(args, ", ") + ")", nil
		default:
			return "", fmt.Errorf("unknown pure function %q", expr.Name)
		}
	case "list":
		args := make([]string, len(expr.Args))
		for i := range expr.Args {
			value, err := emitExpr(expr.Args[i])
			if err != nil {
				return "", err
			}
			args[i] = value
		}
		return "[]any{" + strings.Join(args, ", ") + "}", nil
	case "record":
		keys := make([]string, 0, len(expr.Fields))
		for key := range expr.Fields {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			value, err := emitExpr(expr.Fields[key])
			if err != nil {
				return "", err
			}
			parts = append(parts, strconv.Quote(key)+": "+value)
		}
		return "map[string]any{" + strings.Join(parts, ", ") + "}", nil
	case "field":
		if len(expr.Args) != 1 {
			return "", fmt.Errorf("field access requires one record")
		}
		object, err := emitExpr(expr.Args[0])
		if err != nil {
			return "", err
		}
		return object + "[" + strconv.Quote(expr.Name) + "]", nil
	case "some", "ok":
		if len(expr.Args) != 1 {
			return "", fmt.Errorf("%s expects one value", expr.Kind)
		}
		value, err := emitExpr(expr.Args[0])
		if err != nil {
			return "", err
		}
		return "aipTagged{Tag: " + strconv.Quote(expr.Kind) + ", Value: " + value + "}", nil
	case "none", "error":
		if len(expr.Args) != 0 {
			return "", fmt.Errorf("%s does not accept a value", expr.Kind)
		}
		return "aipTagged{Tag: " + strconv.Quote(expr.Kind) + "}", nil
	case "if":
		if len(expr.Args) != 1 || expr.Then == nil || expr.Else == nil {
			return "", fmt.Errorf("if expression requires condition, then, and else")
		}
		condition, err := emitExpr(expr.Args[0])
		if err != nil {
			return "", err
		}
		thenValue, err := emitExpr(*expr.Then)
		if err != nil {
			return "", err
		}
		elseValue, err := emitExpr(*expr.Else)
		if err != nil {
			return "", err
		}
		return "func() " + goType(expr.Type) + " { if " + condition + " { return " + thenValue + " }; return " + elseValue + " }()", nil
	default:
		return "", fmt.Errorf("unsupported expression kind %q", expr.Kind)
	}
	return "", fmt.Errorf("unsupported literal type %q", expr.Type)
}

func goType(typ ValueType) string {
	switch typ {
	case TypeString:
		return "string"
	case TypeBool:
		return "bool"
	case TypeInt:
		return "int"
	case TypeList:
		return "[]any"
	case TypeRecord:
		return "map[string]any"
	case TypeOption, TypeResult:
		return "aipTagged"
	default:
		return "any"
	}
}
func exportName(id string) string {
	if id == "" {
		return "Generated"
	}
	return strings.ToUpper(id[:1]) + id[1:]
}
