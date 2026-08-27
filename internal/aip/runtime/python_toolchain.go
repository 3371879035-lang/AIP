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

// WrapVersionedPythonCommandsForWSL preserves an explicit Python minor-version
// request when the task's compatible interpreter exists only inside WSL. The
// Host owns the distro and workspace mapping; the model never supplies a host
// path or a shell wrapper. Leaving AIP_WSL_DISTRO unset keeps ordinary projects
// on their normal managed-Python path.
func WrapVersionedPythonCommandsForWSL(commands []CommandSpec, workspaceRoot string) ([]CommandSpec, error) {
	if runtime.GOOS != "windows" {
		return append([]CommandSpec(nil), commands...), nil
	}
	distro := strings.TrimSpace(os.Getenv("AIP_WSL_DISTRO"))
	if distro == "" {
		return append([]CommandSpec(nil), commands...), nil
	}
	if !validWSLDistro(distro) {
		return nil, errors.New("python-preflight: AIP_WSL_DISTRO contains unsupported characters")
	}
	wslRoot, err := windowsWorkspaceToWSL(workspaceRoot)
	if err != nil {
		return nil, err
	}
	result := append([]CommandSpec(nil), commands...)
	for index := range result {
		static, parseErr := shellparse.ParseStaticCommand(result[index].Command, shellparse.StaticCommandPolicy{})
		if parseErr != nil || len(static.Argv) == 0 || !isVersionedPythonExecutable(static.Argv[0]) {
			continue
		}
		env, envErr := wslPythonCommandEnvironment()
		if envErr != nil {
			return nil, envErr
		}
		argv := make([]string, 0, len(static.Argv)+len(env)+7)
		argv = append(argv, "wsl.exe", "--distribution", distro, "--cd", wslRoot, "--", "env")
		argv = append(argv, env...)
		argv = append(argv, static.Argv...)
		result[index].Command = joinStaticCommand(argv)
		// The WSL command owns its interpreter; do not later replace it with
		// a Windows managed Python executable.
		result[index].ExecutableOverride = ""
	}
	return result, nil
}

// WrapVersionedPythonCommandForWSL is the single-command counterpart used by
// the continuous parent Agent loop. The model supplies only the ordinary
// versioned Python command; the Host decides whether and how it crosses into
// the configured WSL runtime.
func WrapVersionedPythonCommandForWSL(command, workspaceRoot string) (string, bool, error) {
	commands, err := WrapVersionedPythonCommandsForWSL([]CommandSpec{{Command: command}}, workspaceRoot)
	if err != nil {
		return "", false, err
	}
	if len(commands) != 1 {
		return "", false, errors.New("python-preflight: expected one WSL command")
	}
	return commands[0].Command, commands[0].Command != command, nil
}

// wslPythonCommandEnvironment is deliberately host-owned. It keeps a local
// Windows gamecore endpoint out of inherited proxies without changing the
// user's process-wide proxy configuration. A caller may additionally supply a
// pre-approved read-only platform import root through AIP_WSL_PYTHONPATH.
func wslPythonCommandEnvironment() ([]string, error) {
	env := []string{
		"NO_PROXY=127.0.0.1,localhost,::1",
		"no_proxy=127.0.0.1,localhost,::1",
	}
	if pythonPath := strings.TrimSpace(os.Getenv("AIP_WSL_PYTHONPATH")); pythonPath != "" {
		if !validWSLPythonPathList(pythonPath) {
			return nil, errors.New("python-preflight: AIP_WSL_PYTHONPATH must contain absolute WSL paths without traversal")
		}
		env = append(env, "PYTHONPATH="+pythonPath)
	}
	return env, nil
}

func validWSLPythonPathList(value string) bool {
	for _, entry := range strings.Split(value, ":") {
		entry = strings.TrimSpace(entry)
		if entry == "" || !strings.HasPrefix(entry, "/") || strings.ContainsAny(entry, "\\\r\n") {
			return false
		}
		for _, segment := range strings.Split(entry, "/") {
			if segment == ".." {
				return false
			}
		}
	}
	return true
}

func isVersionedPythonExecutable(command string) bool {
	name := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(filepath.Base(strings.TrimSpace(command))), ".exe"), ".com")
	if !strings.HasPrefix(name, "python3.") {
		return false
	}
	version := strings.TrimPrefix(name, "python3.")
	if version == "" {
		return false
	}
	for _, value := range version {
		if value < '0' || value > '9' {
			return false
		}
	}
	return true
}

func validWSLDistro(value string) bool {
	for _, runeValue := range value {
		if (runeValue >= 'a' && runeValue <= 'z') || (runeValue >= 'A' && runeValue <= 'Z') || (runeValue >= '0' && runeValue <= '9') || runeValue == '.' || runeValue == '_' || runeValue == '-' {
			continue
		}
		return false
	}
	return value != ""
}

func windowsWorkspaceToWSL(path string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	volume := filepath.VolumeName(clean)
	if len(volume) != 2 || volume[1] != ':' {
		return "", errors.New("python-preflight: WSL workspace must be on a Windows drive")
	}
	relative, err := filepath.Rel(volume+string(filepath.Separator), clean)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", errors.New("python-preflight: WSL workspace path is invalid")
	}
	// The double leading slash remains the same directory to WSL/Linux, while
	// preventing Git Bash/MSYS from converting the --cd argument before it
	// reaches wsl.exe. It also works unchanged when Reasonix is configured to
	// use PowerShell.
	return "//mnt/" + strings.ToLower(volume[:1]) + "/" + strings.TrimPrefix(filepath.ToSlash(relative), "/"), nil
}

func joinStaticCommand(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, argument := range argv {
		if argument != "" && !strings.ContainsAny(argument, " \t\r\n'\";&|<>()$`\\") {
			parts = append(parts, argument)
			continue
		}
		parts = append(parts, "'"+strings.ReplaceAll(argument, "'", "'\\''")+"'")
	}
	return strings.Join(parts, " ")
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
	return base == "python" || base == "python3" || isVersionedPythonExecutable(base)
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
