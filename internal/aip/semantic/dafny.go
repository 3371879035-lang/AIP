package semantic

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type FormalStatus string

const (
	FormalSupported     FormalStatus = "supported"
	FormalProven        FormalStatus = "proven-in-scope"
	FormalNotApplicable FormalStatus = "formal-not-applicable"
	FormalUnavailable   FormalStatus = "formal-unavailable"
	FormalFailed        FormalStatus = "formal-failed"
)

type FormalReceipt struct {
	Backend string       `json:"backend"`
	Status  FormalStatus `json:"status"`
	Proven  bool         `json:"proven"`
	Output  string       `json:"output,omitempty"`
	Reason  string       `json:"reason,omitempty"`
}

// EmitDafny supports only the deliberately small scalar subset. Unsupported
// programs are not errors and must be reported as not applicable.
func EmitDafny(fn PureFunction) (string, FormalStatus, error) {
	if fn.ID == "" || !dafnyTypeSupported(fn.Returns) {
		return "", FormalNotApplicable, nil
	}
	names := make([]string, 0, len(fn.Parameters))
	for name, typ := range fn.Parameters {
		if !dafnyTypeSupported(typ) {
			return "", FormalNotApplicable, nil
		}
		names = append(names, name)
	}
	sort.Strings(names)
	body, ok := emitDafnyExpr(fn.Body)
	if !ok {
		return "", FormalNotApplicable, nil
	}
	var out strings.Builder
	fmt.Fprintf(&out, "function %s(", exportName(fn.ID))
	for i, name := range names {
		if i > 0 {
			out.WriteString(", ")
		}
		fmt.Fprintf(&out, "%s: %s", name, dafnyType(fn.Parameters[name]))
	}
	fmt.Fprintf(&out, "): (result: %s)\n", dafnyType(fn.Returns))
	for _, requirement := range fn.Requires {
		value, supported := emitDafnyExpr(requirement)
		if !supported {
			return "", FormalNotApplicable, nil
		}
		out.WriteString("  requires " + value + "\n")
	}
	for _, guarantee := range fn.Ensures {
		value, supported := emitDafnyExpr(guarantee)
		if !supported {
			return "", FormalNotApplicable, nil
		}
		out.WriteString("  ensures " + value + "\n")
	}
	out.WriteString("{\n  " + body + "\n}\n")
	return out.String(), FormalSupported, nil
}

func VerifyDafny(ctx context.Context, fn PureFunction, executable string) FormalReceipt {
	receipt := FormalReceipt{Backend: "dafny-4.11.0"}
	source, status, err := EmitDafny(fn)
	if err != nil {
		receipt.Status, receipt.Reason = FormalFailed, err.Error()
		return receipt
	}
	if status == FormalNotApplicable {
		receipt.Status, receipt.Reason = status, "pure function is outside the Dafny v1 subset"
		return receipt
	}
	if _, err := os.Stat(executable); err != nil {
		receipt.Status, receipt.Reason = FormalUnavailable, err.Error()
		return receipt
	}
	dir, err := os.MkdirTemp("", "aip-dafny-")
	if err != nil {
		receipt.Status, receipt.Reason = FormalFailed, err.Error()
		return receipt
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "program.dfy")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		receipt.Status, receipt.Reason = FormalFailed, err.Error()
		return receipt
	}
	command := exec.CommandContext(ctx, executable, "verify", path)
	output, runErr := command.CombinedOutput()
	receipt.Output = string(output)
	if runErr != nil {
		receipt.Status, receipt.Reason = FormalFailed, runErr.Error()
		return receipt
	}
	receipt.Status, receipt.Proven = FormalProven, true
	return receipt
}

func dafnyTypeSupported(typ ValueType) bool {
	return typ == TypeString || typ == TypeBool || typ == TypeInt
}
func dafnyType(typ ValueType) string {
	if typ == TypeString {
		return "string"
	}
	if typ == TypeBool {
		return "bool"
	}
	return "int"
}

func emitDafnyExpr(expr Expr) (string, bool) {
	switch expr.Kind {
	case "parameter":
		return expr.Name, true
	case "literal":
		if expr.Type == TypeString {
			return strconv.Quote(expr.Value), true
		}
		if expr.Type == TypeBool || expr.Type == TypeInt {
			return expr.Value, true
		}
	case "call":
		args := make([]string, len(expr.Args))
		for i := range expr.Args {
			value, ok := emitDafnyExpr(expr.Args[i])
			if !ok {
				return "", false
			}
			args[i] = value
		}
		if expr.Name == "equal" && len(args) == 2 {
			return args[0] + " == " + args[1], true
		}
		if expr.Name == "concat" && len(args) > 0 {
			return strings.Join(args, " + "), true
		}
	case "if":
		if len(expr.Args) != 1 || expr.Then == nil || expr.Else == nil {
			return "", false
		}
		condition, ok1 := emitDafnyExpr(expr.Args[0])
		yes, ok2 := emitDafnyExpr(*expr.Then)
		no, ok3 := emitDafnyExpr(*expr.Else)
		if ok1 && ok2 && ok3 {
			return "if " + condition + " then " + yes + " else " + no, true
		}
	}
	return "", false
}
