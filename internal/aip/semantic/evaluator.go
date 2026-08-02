package semantic

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// Eval executes the deliberately small, side-effect-free v1 reference
// semantics. Backends must agree with this result before they are trusted.
func Eval(fn PureFunction, input map[string]any) (any, error) {
	for name, typ := range fn.Parameters {
		value, ok := input[name]
		if !ok {
			return nil, fmt.Errorf("missing parameter %q", name)
		}
		if !compatible(typ, value) {
			return nil, fmt.Errorf("parameter %q has incompatible type", name)
		}
	}
	value, err := evalExpr(fn.Body, input)
	if err != nil {
		return nil, err
	}
	if !compatible(fn.Returns, value) {
		return nil, fmt.Errorf("function returned incompatible type")
	}
	return value, nil
}

func evalExpr(expr Expr, env map[string]any) (any, error) {
	switch expr.Kind {
	case "parameter":
		value, ok := env[expr.Name]
		if !ok {
			return nil, fmt.Errorf("unknown parameter %q", expr.Name)
		}
		return value, nil
	case "literal":
		return literal(expr.Type, expr.Value)
	case "list":
		values := make([]any, len(expr.Args))
		for i := range expr.Args {
			value, err := evalExpr(expr.Args[i], env)
			if err != nil {
				return nil, err
			}
			values[i] = value
		}
		return values, nil
	case "record":
		values := make(map[string]any, len(expr.Fields))
		for name, field := range expr.Fields {
			value, err := evalExpr(field, env)
			if err != nil {
				return nil, err
			}
			values[name] = value
		}
		return values, nil
	case "field":
		object, err := evalExpr(expr.Args[0], env)
		if err != nil {
			return nil, err
		}
		values, ok := object.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("field access expects record")
		}
		value, ok := values[expr.Name]
		if !ok {
			return nil, fmt.Errorf("record field %q is missing", expr.Name)
		}
		return value, nil
	case "some", "ok":
		if len(expr.Args) != 1 {
			return nil, fmt.Errorf("%s expects one value", expr.Kind)
		}
		value, err := evalExpr(expr.Args[0], env)
		if err != nil {
			return nil, err
		}
		return TaggedValue{Tag: expr.Kind, Value: value}, nil
	case "none", "error":
		if len(expr.Args) != 0 {
			return nil, fmt.Errorf("%s does not accept a value", expr.Kind)
		}
		return TaggedValue{Tag: expr.Kind}, nil
	case "call":
		args := make([]any, len(expr.Args))
		for i := range expr.Args {
			value, err := evalExpr(expr.Args[i], env)
			if err != nil {
				return nil, err
			}
			args[i] = value
		}
		switch expr.Name {
		case "reverse":
			if len(args) != 1 {
				return nil, fmt.Errorf("reverse expects one argument")
			}
			value, ok := args[0].(string)
			if !ok {
				return nil, fmt.Errorf("reverse expects string")
			}
			runes := []rune(value)
			for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
				runes[i], runes[j] = runes[j], runes[i]
			}
			return string(runes), nil
		case "concat":
			var b strings.Builder
			for _, arg := range args {
				value, ok := arg.(string)
				if !ok {
					return nil, fmt.Errorf("concat expects strings")
				}
				b.WriteString(value)
			}
			return b.String(), nil
		case "equal":
			if len(args) != 2 {
				return nil, fmt.Errorf("equal expects two arguments")
			}
			return reflect.DeepEqual(args[0], args[1]), nil
		default:
			return nil, fmt.Errorf("unknown pure function %q", expr.Name)
		}
	case "if":
		condition, err := evalExpr(expr.Args[0], env)
		if err != nil {
			return nil, err
		}
		truth, ok := condition.(bool)
		if !ok {
			return nil, fmt.Errorf("if condition must be bool")
		}
		if truth {
			return evalExpr(*expr.Then, env)
		}
		return evalExpr(*expr.Else, env)
	default:
		return nil, fmt.Errorf("unsupported expression kind %q", expr.Kind)
	}
}

func literal(typ ValueType, value string) (any, error) {
	switch typ {
	case TypeString:
		return value, nil
	case TypeBool:
		return strconv.ParseBool(value)
	case TypeInt:
		return strconv.Atoi(value)
	default:
		return nil, fmt.Errorf("unsupported literal type %q", typ)
	}
}
func compatible(typ ValueType, value any) bool {
	switch typ {
	case TypeString:
		_, ok := value.(string)
		return ok
	case TypeBool:
		_, ok := value.(bool)
		return ok
	case TypeInt:
		_, ok := value.(int)
		return ok
	case TypeList:
		_, ok := value.([]any)
		return ok
	case TypeRecord:
		_, ok := value.(map[string]any)
		return ok
	case TypeOption, TypeResult:
		_, ok := value.(TaggedValue)
		return ok
	default:
		return true
	}
}
