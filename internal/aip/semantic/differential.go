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

type DifferentialCase struct {
	ID    string
	Input map[string]any
}

type DifferentialReceipt struct {
	FunctionID string `json:"function_id"`
	CaseCount  int    `json:"case_count"`
	Matched    bool   `json:"matched"`
	Output     string `json:"output,omitempty"`
}

// DifferentialCheckGo evaluates every case with the reference interpreter,
// then compiles and executes the emitted Go against the same values.
func DifferentialCheckGo(ctx context.Context, fn PureFunction, cases []DifferentialCase, goExecutable string) (DifferentialReceipt, error) {
	receipt := DifferentialReceipt{FunctionID: fn.ID, CaseCount: len(cases)}
	if len(cases) == 0 {
		return receipt, fmt.Errorf("at least one differential case is required")
	}
	expected := make([]any, len(cases))
	for i, testCase := range cases {
		value, err := Eval(fn, testCase.Input)
		if err != nil {
			return receipt, fmt.Errorf("case %q reference evaluation: %w", testCase.ID, err)
		}
		expected[i] = value
	}
	source, err := EmitGo(fn)
	if err != nil {
		return receipt, err
	}
	dir, err := os.MkdirTemp("", "aip-go-differential-")
	if err != nil {
		return receipt, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module aip-differential\n\ngo 1.25\n"), 0o600); err != nil {
		return receipt, err
	}
	if err := os.WriteFile(filepath.Join(dir, "generated.go"), []byte(source), 0o600); err != nil {
		return receipt, err
	}
	testSource, err := differentialTestSource(fn, cases, expected)
	if err != nil {
		return receipt, err
	}
	if err := os.WriteFile(filepath.Join(dir, "generated_test.go"), []byte(testSource), 0o600); err != nil {
		return receipt, err
	}
	command := exec.CommandContext(ctx, goExecutable, "test", "-count=1", ".")
	command.Dir = dir
	output, runErr := command.CombinedOutput()
	receipt.Output = string(output)
	if runErr != nil {
		return receipt, fmt.Errorf("emitted Go differs from reference semantics: %w\n%s", runErr, output)
	}
	receipt.Matched = true
	return receipt, nil
}

func differentialTestSource(fn PureFunction, cases []DifferentialCase, expected []any) (string, error) {
	parameterNames := make([]string, 0, len(fn.Parameters))
	for name := range fn.Parameters {
		parameterNames = append(parameterNames, name)
	}
	sort.Strings(parameterNames)
	var out strings.Builder
	out.WriteString("package generated\n\nimport (\"reflect\"; \"testing\")\n\nfunc TestGeneratedMatchesReference(t *testing.T) {\n")
	for i, testCase := range cases {
		args := make([]string, len(parameterNames))
		for j, name := range parameterNames {
			literal, err := goValue(testCase.Input[name])
			if err != nil {
				return "", fmt.Errorf("case %q parameter %q: %w", testCase.ID, name, err)
			}
			args[j] = literal
		}
		want, err := goValue(expected[i])
		if err != nil {
			return "", fmt.Errorf("case %q expected value: %w", testCase.ID, err)
		}
		fmt.Fprintf(&out, "\tif got, want := %s(%s), %s; !reflect.DeepEqual(got, want) { t.Fatalf(%s, got, want) }\n", exportName(fn.ID), strings.Join(args, ", "), want, strconv.Quote(testCase.ID+": got=%#v want=%#v"))
	}
	out.WriteString("}\n")
	return out.String(), nil
}

func goValue(value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return strconv.Quote(typed), nil
	case bool:
		return strconv.FormatBool(typed), nil
	case int:
		return strconv.Itoa(typed), nil
	case []any:
		parts := make([]string, len(typed))
		for i := range typed {
			part, err := goValue(typed[i])
			if err != nil {
				return "", err
			}
			parts[i] = part
		}
		return "[]any{" + strings.Join(parts, ", ") + "}", nil
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			part, err := goValue(typed[key])
			if err != nil {
				return "", err
			}
			parts = append(parts, strconv.Quote(key)+": "+part)
		}
		return "map[string]any{" + strings.Join(parts, ", ") + "}", nil
	case TaggedValue:
		part := "nil"
		if typed.Value != nil {
			var err error
			part, err = goValue(typed.Value)
			if err != nil {
				return "", err
			}
		}
		return "aipTagged{Tag: " + strconv.Quote(typed.Tag) + ", Value: " + part + "}", nil
	default:
		return "", fmt.Errorf("unsupported differential value %T", value)
	}
}
