package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"time"

	"reasonix/internal/aip/contract"
	"reasonix/internal/shellparse"
)

const ExecutionCapabilitiesVersion = "aip-execution-capabilities/v1"

// ExecutionCapabilities is the public, path-free projection of executables
// the Host can actually admit for a new method plan. It is evidence supplied
// to planning, not permission to run a command.
type ExecutionCapabilities struct {
	Version              string   `json:"version"`
	AvailableExecutables []string `json:"available_executables"`
	ProjectCommandIDs    []string `json:"project_command_ids,omitempty"`
}

// ExecutableReceipt records the exact executable selected after method
// planning. The public capability snapshot stays path-free; this internal
// receipt prevents PATH changes from silently changing one run's method.
type ExecutableReceipt struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Source string `json:"source"`
}

func (c ExecutionCapabilities) Normalize() ExecutionCapabilities {
	c.Version = strings.TrimSpace(c.Version)
	if c.Version == "" {
		c.Version = ExecutionCapabilitiesVersion
	}
	for index := range c.AvailableExecutables {
		c.AvailableExecutables[index] = normalizeExecutableName(c.AvailableExecutables[index])
	}
	c.AvailableExecutables = contract.NormalizeStrings(c.AvailableExecutables)
	c.ProjectCommandIDs = contract.NormalizeStrings(c.ProjectCommandIDs)
	return c
}

func (c ExecutionCapabilities) SupportsExecutable(executable string) bool {
	name := normalizeExecutableName(executable)
	if name == "" {
		return false
	}
	for _, available := range c.Normalize().AvailableExecutables {
		if available == name {
			return true
		}
	}
	return false
}

// SupportsCommand reports whether the Host-observed capability snapshot can
// admit the first executable of one static command. Discovery alone is not
// evidence that a project command can run on this host.
func (c ExecutionCapabilities) SupportsCommand(command CommandSpec) bool {
	executable := strings.TrimSpace(command.ExecutableOverride)
	if executable == "" {
		var err error
		executable, err = CommandExecutable(command.Command)
		if err != nil {
			return false
		}
	}
	return c.SupportsExecutable(executable)
}

// RunnableProjectCommands keeps only discovered commands whose executable is
// present in the same path-free capability snapshot shown to method planning.
// It does not run a command or infer a replacement.
func RunnableProjectCommands(commands []CommandSpec, capabilities ExecutionCapabilities) []CommandSpec {
	runnable := make([]CommandSpec, 0, len(commands))
	for _, command := range commands {
		if capabilities.SupportsCommand(command) {
			runnable = append(runnable, command)
		}
	}
	return runnable
}

// SelectedExecutableNames returns the path-free executable names chosen by one
// method. The Worker may use only these names for task-local dynamic commands;
// exact Host-authored commands remain separately authorized.
func SelectedExecutableNames(commands []CommandSpec) ([]string, error) {
	names := make([]string, 0, len(commands))
	for _, command := range commands {
		name, err := CommandExecutable(command.Command)
		if err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return contract.NormalizeStrings(names), nil
}

// DiscoverExecutionCapabilities inspects only executable metadata. It never
// runs project commands or reads project files. Every PATH runtime is reported
// by the same rule; configured managed runtimes may add aliases without hiding
// capabilities already present on the host. Exact command preflight remains
// after scope approval.
func DiscoverExecutionCapabilities(toolchainsDir string, projectCommands []CommandSpec) ExecutionCapabilities {
	names := discoverPathExecutableNames()
	if interpreter, err := managedPython(toolchainsDir); err == nil {
		names["python"] = struct{}{}
		names["python3"] = struct{}{}
		if alias := pythonMinorAlias(interpreter.path); alias != "" {
			names[alias] = struct{}{}
		}
	}
	executables := make([]string, 0, len(names))
	for name := range names {
		executables = append(executables, name)
	}
	sort.Strings(executables)
	capabilities := (ExecutionCapabilities{
		Version: ExecutionCapabilitiesVersion, AvailableExecutables: executables,
	}).Normalize()
	commandIDs := make([]string, 0, len(projectCommands))
	for _, command := range RunnableProjectCommands(projectCommands, capabilities) {
		if strings.TrimSpace(command.ID) != "" {
			commandIDs = append(commandIDs, command.ID)
		}
	}
	capabilities.ProjectCommandIDs = commandIDs
	return capabilities.Normalize()
}

// PinSelectedCommandExecutables resolves every model-selected verification
// command through one Host-owned mechanism. It does not choose a replacement:
// an unavailable candidate must return to method planning with the frozen user
// semantics unchanged.
func PinSelectedCommandExecutables(commands []CommandSpec, toolchainsDir string, capabilities ExecutionCapabilities) ([]CommandSpec, []ExecutableReceipt, error) {
	result := append([]CommandSpec(nil), commands...)
	receipts := make([]ExecutableReceipt, 0, len(result))
	seen := make(map[string]struct{}, len(result))
	for index := range result {
		name, err := CommandExecutable(result[index].Command)
		if err != nil {
			return nil, nil, fmt.Errorf("executable-preflight: parse selected command: %w", err)
		}
		if strings.TrimSpace(capabilities.Version) != "" && !capabilities.SupportsExecutable(name) {
			return nil, nil, fmt.Errorf("executable-preflight: selected executable %q was not observed in the planning capability snapshot", name)
		}
		path, source, err := resolveSelectedExecutable(result[index], toolchainsDir)
		if err != nil {
			return nil, nil, err
		}
		receipt, err := executableReceipt(name, path, source)
		if err != nil {
			return nil, nil, err
		}
		result[index].ExecutableOverride = receipt.Path
		key := strings.ToLower(receipt.Path)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		receipts = append(receipts, receipt)
	}
	return result, receipts, nil
}

func resolveSelectedExecutable(command CommandSpec, toolchainsDir string) (string, string, error) {
	static, err := shellparse.ParseStaticCommand(command.Command, shellparse.StaticCommandPolicy{})
	if err != nil || len(static.Argv) == 0 {
		return "", "", fmt.Errorf("executable-preflight: selected command is not one static argv: %q", command.Command)
	}
	if override := strings.TrimSpace(command.ExecutableOverride); override != "" {
		path, err := validateExecutablePath(override)
		return path, "command-override", err
	}
	rawName := static.Argv[0]
	normalized := normalizeExecutableName(rawName)
	if isPythonExecutableName(normalized) && strings.TrimSpace(os.Getenv("AIP_PYTHON")) != "" {
		interpreter, managedErr := managedPython(toolchainsDir)
		if managedErr != nil {
			return "", "", fmt.Errorf("executable-preflight: configured runtime is unavailable: %w", managedErr)
		}
		if !pythonExecutableMatches(normalized, interpreter.path) {
			return "", "", fmt.Errorf("executable-preflight: configured runtime does not provide selected executable %q", normalized)
		}
		return interpreter.path, interpreter.source, nil
	}
	if path, lookErr := exec.LookPath(rawName); lookErr == nil {
		path, err = validateExecutablePath(path)
		return path, "path", err
	}
	if isPythonExecutableName(normalized) {
		if interpreter, managedErr := managedPython(toolchainsDir); managedErr == nil && pythonExecutableMatches(normalized, interpreter.path) {
			return interpreter.path, interpreter.source, nil
		}
	}
	return "", "", fmt.Errorf("executable-preflight: selected executable %q is unavailable", normalized)
}

func pythonExecutableMatches(name, interpreter string) bool {
	if name == "python" || name == "python3" {
		return true
	}
	return name != "" && name == pythonMinorAlias(interpreter)
}

func validateExecutablePath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("executable-preflight: executable path is empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("executable-preflight: resolve executable path: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("executable-preflight: executable is unavailable: %w", err)
	}
	if info.IsDir() {
		return "", errors.New("executable-preflight: executable path names a directory")
	}
	return filepath.Clean(abs), nil
}

func executableReceipt(name, path, source string) (ExecutableReceipt, error) {
	file, err := os.Open(path)
	if err != nil {
		return ExecutableReceipt{}, fmt.Errorf("executable-preflight: read executable: %w", err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return ExecutableReceipt{}, fmt.Errorf("executable-preflight: hash executable: %w", err)
	}
	return ExecutableReceipt{
		Name: normalizeExecutableName(name), Path: filepath.Clean(path),
		SHA256: hex.EncodeToString(hash.Sum(nil)), Source: strings.TrimSpace(source),
	}, nil
}

func discoverPathExecutableNames() map[string]struct{} {
	result := map[string]struct{}{}
	extensions := executableExtensions()
	for _, directory := range filepath.SplitList(os.Getenv("PATH")) {
		directory = strings.TrimSpace(directory)
		if directory == "" {
			continue
		}
		entries, err := os.ReadDir(directory)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !pathEntryIsExecutable(entry, name, extensions) {
				continue
			}
			if normalized := normalizeExecutableName(name); normalized != "" {
				result[normalized] = struct{}{}
			}
		}
	}
	return result
}

func executableExtensions() map[string]struct{} {
	result := map[string]struct{}{}
	if goruntime.GOOS != "windows" {
		return result
	}
	for _, extension := range strings.Split(os.Getenv("PATHEXT"), ";") {
		extension = strings.ToLower(strings.TrimSpace(extension))
		if extension != "" {
			result[extension] = struct{}{}
		}
	}
	if len(result) == 0 {
		for _, extension := range []string{".exe", ".com", ".cmd", ".bat"} {
			result[extension] = struct{}{}
		}
	}
	return result
}

func pathEntryIsExecutable(entry os.DirEntry, name string, extensions map[string]struct{}) bool {
	if goruntime.GOOS == "windows" {
		_, ok := extensions[strings.ToLower(filepath.Ext(name))]
		return ok
	}
	info, err := entry.Info()
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func normalizeExecutableName(value string) string {
	name := strings.ToLower(strings.TrimSpace(filepath.Base(value)))
	if goruntime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(name)) {
		case ".exe", ".com", ".cmd", ".bat":
			name = strings.TrimSuffix(name, filepath.Ext(name))
		}
	}
	return strings.TrimSpace(name)
}

func isPythonExecutableName(value string) bool {
	name := normalizeExecutableName(value)
	if name == "python" || name == "python3" {
		return true
	}
	if !strings.HasPrefix(name, "python3.") {
		return false
	}
	minor := strings.TrimPrefix(name, "python3.")
	if minor == "" {
		return false
	}
	for _, value := range minor {
		if value < '0' || value > '9' {
			return false
		}
	}
	return true
}

func pythonMinorAlias(interpreter string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, interpreter, "--version").CombinedOutput()
	if err != nil {
		return ""
	}
	fields := strings.Fields(strings.TrimSpace(string(output)))
	if len(fields) < 2 {
		return ""
	}
	version := strings.Split(fields[1], ".")
	if len(version) < 2 {
		return ""
	}
	for _, part := range version[:2] {
		if part == "" {
			return ""
		}
		for _, value := range part {
			if value < '0' || value > '9' {
				return ""
			}
		}
	}
	return "python" + version[0] + "." + version[1]
}

// CommandExecutable returns the first argv item from one static command.
func CommandExecutable(command string) (string, error) {
	static, err := shellparse.ParseStaticCommand(command, shellparse.StaticCommandPolicy{})
	if err != nil {
		return "", err
	}
	if len(static.Argv) == 0 {
		return "", errors.New("static command has no executable")
	}
	return normalizeExecutableName(static.Argv[0]), nil
}
