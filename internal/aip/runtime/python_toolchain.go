package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"reasonix/internal/shellparse"
)

// PythonToolchainReceipt pins the interpreter that AIP used before any model
// call. It is evidence, not an authority to change verification behavior.
type PythonToolchainReceipt struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Source string `json:"source"`
}

// PinManagedPythonCommands prevents an AIP run from inheriting an arbitrary
// PATH Python. An explicit absolute AIP_PYTHON selects a project-compatible
// interpreter; otherwise AIP uses only its isolated managed toolchain.
func PinManagedPythonCommands(commands []CommandSpec, toolchainsDir string) ([]CommandSpec, []PythonToolchainReceipt, error) {
	result := append([]CommandSpec(nil), commands...)
	needsPython := false
	for _, command := range result {
		if commandUsesPython(command.Command) {
			needsPython = true
			break
		}
	}
	if !needsPython {
		return result, nil, nil
	}

	interpreter, err := managedPython(toolchainsDir)
	if err != nil {
		return nil, nil, err
	}
	receipt, err := pythonReceipt(interpreter.path, interpreter.source)
	if err != nil {
		return nil, nil, err
	}
	for index := range result {
		if commandUsesPython(result[index].Command) {
			result[index].ExecutableOverride = receipt.Path
		}
	}
	return result, []PythonToolchainReceipt{receipt}, nil
}

type pythonInterpreter struct {
	path   string
	source string
}

func managedPython(toolchainsDir string) (pythonInterpreter, error) {
	if override := strings.TrimSpace(os.Getenv("AIP_PYTHON")); override != "" {
		if !filepath.IsAbs(override) || !usableFile(override) {
			return pythonInterpreter{}, errors.New("python-preflight: AIP_PYTHON must name an available absolute executable")
		}
		return pythonInterpreter{path: filepath.Clean(override), source: "explicit-aip-python"}, nil
	}
	if root := strings.TrimSpace(toolchainsDir); root != "" {
		matches, err := filepath.Glob(filepath.Join(root, "python-*-standalone", "python", executableForPlatform("python")))
		if err != nil {
			return pythonInterpreter{}, fmt.Errorf("managed-python-discovery: %w", err)
		}
		sort.Strings(matches)
		for _, candidate := range matches {
			if usableFile(candidate) {
				return pythonInterpreter{path: filepath.Clean(candidate), source: "managed-toolchain"}, nil
			}
		}
	}
	return pythonInterpreter{}, errors.New("python-preflight: no managed Python interpreter is available; install one under .toolchains or set AIP_PYTHON")
}

func commandUsesPython(command string) bool {
	static, err := shellparse.ParseStaticCommand(command, shellparse.StaticCommandPolicy{})
	if err != nil || len(static.Argv) == 0 {
		return false
	}
	base := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(filepath.Base(static.Argv[0])), ".exe"), ".com")
	return base == "python" || base == "python3"
}

func pythonReceipt(path, source string) (PythonToolchainReceipt, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return PythonToolchainReceipt{}, fmt.Errorf("python-preflight: read interpreter: %w", err)
	}
	sum := sha256.Sum256(data)
	return PythonToolchainReceipt{Path: filepath.Clean(path), SHA256: hex.EncodeToString(sum[:]), Source: source}, nil
}

func usableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func executableForPlatform(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}
