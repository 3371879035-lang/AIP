package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/scope"
	"reasonix/internal/shellparse"
)

var ErrNeedsScope = errors.New("AIP could not derive a safe exact write scope")

type Discovery struct {
	Snapshot      ProjectSnapshot
	Trusted       scope.TrustedContract
	Candidate     scope.Candidate
	Commands      []CommandSpec
	EvidencePaths []string
}

type ProjectInspection struct {
	Root     string
	Snapshot ProjectSnapshot
	Commands []CommandSpec
}

var identifierPattern = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{2,}`)

func DiscoverProject(root, request string) (Discovery, error) {
	inspection, err := InspectProject(root)
	if err != nil {
		return Discovery{}, err
	}
	return DeriveScope(inspection, request)
}

// InspectProject collects read-only project facts without requiring a write
// target. This must run before intent alignment and before an isolated copy is
// created.
func InspectProject(root string) (ProjectInspection, error) {
	absRoot, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil || absRoot == "" {
		return ProjectInspection{}, fmt.Errorf("invalid project root: %w", err)
	}
	snapshot, err := SnapshotProject(absRoot, nil)
	if err != nil {
		return ProjectInspection{}, err
	}
	commands, err := discoverCommands(absRoot, snapshot.Files)
	if err != nil {
		return ProjectInspection{}, err
	}
	return ProjectInspection{Root: absRoot, Snapshot: snapshot, Commands: commands}, nil
}

// InspectProjectPaths is the least-privilege variant for a user-frozen read
// contract. It hashes and inspects only the declared files; callers must not
// subsequently derive authority from undisclosed repository contents.
func InspectProjectPaths(root string, paths []string) (ProjectInspection, error) {
	absRoot, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil || absRoot == "" {
		return ProjectInspection{}, fmt.Errorf("invalid project root: %w", err)
	}
	paths = contract.NormalizeStrings(paths)
	if len(paths) == 0 {
		return ProjectInspection{}, errors.New("restricted inspection requires declared paths")
	}
	snapshot, err := SnapshotProject(absRoot, paths)
	if err != nil {
		return ProjectInspection{}, err
	}
	commands, err := discoverCommands(absRoot, snapshot.Files)
	if err != nil {
		return ProjectInspection{}, err
	}
	return ProjectInspection{Root: absRoot, Snapshot: snapshot, Commands: commands}, nil
}

// DeriveScope turns an aligned request into exact read/write authority. It
// cannot expand beyond files proven by the inspected snapshot.
func DeriveScope(inspection ProjectInspection, request string) (Discovery, error) {
	root := inspection.Root
	snapshot := inspection.Snapshot
	if strings.TrimSpace(root) == "" || strings.TrimSpace(snapshot.SHA256) == "" {
		return Discovery{}, errors.New("project inspection is incomplete")
	}
	requestLower := strings.ToLower(request)
	identifiers := meaningfulIdentifiers(request)
	var writes []string
	for _, file := range snapshot.Files {
		pathLower := strings.ToLower(file.Path)
		baseLower := strings.ToLower(filepath.Base(file.Path))
		if isProtectedPath(file.Path) || isLikelyTest(file.Path) {
			continue
		}
		matched := strings.Contains(requestLower, pathLower) || strings.Contains(requestLower, baseLower)
		if !matched && isCodeFile(file.Path) {
			full, resolveErr := resolveInside(root, file.Path)
			if resolveErr != nil {
				return Discovery{}, resolveErr
			}
			data, readErr := os.ReadFile(full)
			if readErr == nil && len(data) <= 2*1024*1024 {
				text := string(data)
				for _, identifier := range identifiers {
					if containsDefinition(text, identifier) {
						matched = true
						break
					}
				}
			}
		}
		if matched {
			writes = append(writes, file.Path)
		}
	}
	writes = contract.NormalizeStrings(writes)
	if len(writes) == 0 || len(writes) > 8 {
		return Discovery{}, ErrNeedsScope
	}
	reads := append([]string{}, writes...)
	for _, file := range snapshot.Files {
		if !isLikelyTest(file.Path) {
			continue
		}
		for _, write := range writes {
			if filepath.Dir(file.Path) == filepath.Dir(write) {
				reads = append(reads, file.Path)
			}
		}
	}
	reads = contract.NormalizeStrings(reads)
	commands := append([]CommandSpec(nil), inspection.Commands...)
	commandIDs := make([]string, 0, len(commands))
	trustedCommands := make([]scope.TrustedCommand, 0, len(commands))
	for _, command := range commands {
		commandIDs = append(commandIDs, command.ID)
		trustedCommands = append(trustedCommands, scope.TrustedCommand{ID: command.ID, Command: command.Command})
	}
	trusted := scope.TrustedContract{
		ProjectRoot: root, SnapshotSHA256: snapshot.SHA256, ReadPaths: reads, WritePaths: writes,
		Commands: trustedCommands, ProtectedPaths: []string{".git", ".env", ".aip", "node_modules"},
	}
	candidate := scope.Candidate{
		ID: "scope-auto", ReadPaths: reads, WritePaths: writes, CommandIDs: commandIDs,
		EvidenceRefs: append([]string{"snapshot:" + snapshot.SHA256}, reads...),
	}
	return Discovery{Snapshot: snapshot, Trusted: trusted, Candidate: candidate, Commands: commands, EvidencePaths: reads}, nil
}

// SingleWritableCodePath returns an implementation target only when project
// facts leave exactly one writable code file. It never selects between two or
// more plausible files, so callers can preserve the normal needs-scope stop.
func SingleWritableCodePath(inspection ProjectInspection) (string, bool) {
	var candidates []string
	for _, file := range inspection.Snapshot.Files {
		if isProtectedPath(file.Path) || isLikelyTest(file.Path) || !isCodeFile(file.Path) {
			continue
		}
		candidates = append(candidates, filepath.ToSlash(file.Path))
	}
	candidates = contract.NormalizeStrings(candidates)
	if len(candidates) != 1 {
		return "", false
	}
	return candidates[0], true
}

func meaningfulIdentifiers(request string) []string {
	common := map[string]struct{}{
		"please": {}, "change": {}, "modify": {}, "update": {}, "function": {}, "code": {}, "file": {},
		"implement": {}, "refactor": {}, "without": {}, "behavior": {}, "should": {}, "return": {}, "test": {},
	}
	var out []string
	for _, id := range identifierPattern.FindAllString(request, -1) {
		lower := strings.ToLower(id)
		if _, skip := common[lower]; skip || len(id) < 4 {
			continue
		}
		out = append(out, id)
	}
	return contract.NormalizeStrings(out)
}

func containsDefinition(text, identifier string) bool {
	patterns := []string{
		"def " + identifier + "(", "func " + identifier + "(", "function " + identifier + "(",
		"class " + identifier, "const " + identifier + " ", "let " + identifier + " ", "var " + identifier + " ",
	}
	for _, pattern := range patterns {
		if strings.Contains(text, pattern) {
			return true
		}
	}
	return false
}

func discoverCommands(root string, files []FileSnapshot) ([]CommandSpec, error) {
	paths := make(map[string]struct{}, len(files))
	for _, file := range files {
		paths[filepath.ToSlash(file.Path)] = struct{}{}
	}
	if _, ok := paths[".aip/verify.json"]; ok {
		command, err := readStructuredVerifier(root)
		if err != nil {
			return nil, fmt.Errorf("invalid .aip/verify.json: %w", err)
		}
		return []CommandSpec{command}, nil
	}
	if runtime.GOOS == "windows" {
		if _, ok := paths[".aip/verify.ps1"]; ok {
			// A checked-in project verifier is explicit authority. Mixing it with
			// guessed ecosystem commands can require undeclared dependencies or a
			// different interpreter and makes the frozen oracle non-deterministic.
			return []CommandSpec{{
				ID: "aip-project-verify", Command: "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -File .aip/verify.ps1",
				Timeout: 2 * time.Minute, EnforceSandbox: true,
			}}, nil
		}
	}
	var commands []CommandSpec
	if hasPythonTests(paths) {
		commands = append(commands, CommandSpec{ID: "python-pytest", Command: "python -m pytest", Timeout: 2 * time.Minute, EnforceSandbox: true})
	}
	if _, ok := paths["go.mod"]; ok {
		commands = append(commands, CommandSpec{ID: "go-test", Command: "go test ./...", Timeout: 5 * time.Minute, EnforceSandbox: true})
	}
	if _, ok := paths["package.json"]; ok && packageHasTestScript(root) {
		commands = append(commands, CommandSpec{ID: "npm-test", Command: "npm test", Timeout: 5 * time.Minute, EnforceSandbox: true})
	}
	if runtime.GOOS == "windows" {
		if _, ok := paths[".aip/verify.ps1"]; ok {
			commands = append(commands, CommandSpec{
				ID: "aip-project-verify", Command: "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -File .aip/verify.ps1",
				Timeout: 2 * time.Minute, EnforceSandbox: true,
			})
		}
	}
	sort.Slice(commands, func(i, j int) bool { return commands[i].ID < commands[j].ID })
	return commands, nil
}

func readStructuredVerifier(root string) (CommandSpec, error) {
	data, err := os.ReadFile(filepath.Join(root, ".aip", "verify.json"))
	if err != nil {
		return CommandSpec{}, err
	}
	if len(data) == 0 || len(data) > 16*1024 {
		return CommandSpec{}, errors.New("verification config must be between 1 byte and 16 KiB")
	}
	var config struct {
		Version        string `json:"version"`
		ID             string `json:"id"`
		Command        string `json:"command"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return CommandSpec{}, err
	}
	if config.Version != "aip.verify/v1" || !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`).MatchString(config.ID) {
		return CommandSpec{}, errors.New("version or command id is invalid")
	}
	static, err := shellparse.ParseStaticCommand(config.Command, shellparse.StaticCommandPolicy{})
	if err != nil || len(static.Argv) == 0 {
		return CommandSpec{}, errors.New("command must be one static argv without shell operators")
	}
	if config.TimeoutSeconds <= 0 || config.TimeoutSeconds > 900 {
		return CommandSpec{}, errors.New("timeout_seconds must be between 1 and 900")
	}
	return CommandSpec{ID: config.ID, Command: strings.TrimSpace(config.Command), Timeout: time.Duration(config.TimeoutSeconds) * time.Second, EnforceSandbox: true}, nil
}

func hasPythonTests(paths map[string]struct{}) bool {
	for path := range paths {
		if strings.HasSuffix(path, ".py") && isLikelyTest(path) {
			return true
		}
	}
	return false
}

func packageHasTestScript(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return false
	}
	var manifest struct {
		Scripts map[string]string `json:"scripts"`
	}
	return json.Unmarshal(data, &manifest) == nil && strings.TrimSpace(manifest.Scripts["test"]) != ""
}

func isLikelyTest(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return strings.HasPrefix(base, "test_") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") || strings.HasSuffix(base, "_test.go")
}

func isCodeFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go", ".py", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".rs", ".java", ".cs", ".cpp", ".c", ".h":
		return true
	default:
		return false
	}
}

func isProtectedPath(path string) bool {
	clean := strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
	base := strings.ToLower(filepath.Base(clean))
	return strings.HasPrefix(clean, ".git/") || strings.HasPrefix(clean, ".aip/") || strings.Contains(clean, "/node_modules/") || base == ".env" || strings.HasPrefix(base, ".env.")
}
