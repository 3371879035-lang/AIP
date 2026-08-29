package control

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"reasonix/internal/agent"
	"reasonix/internal/permission"
	"reasonix/internal/tool"
)

// AIPPolicySpec is the runtime-owned authority for one AIP worker or checker.
// It is deliberately independent of model output and never persists to config.
type AIPPolicySpec struct {
	ReadPaths   []string
	WritePaths  []string
	CreatePaths []string
	// Roots are an AuthorityEnvelope projection for the parent execution loop.
	// They are deliberately separate from the exact paths used by legacy
	// receipts and verifier contracts: a task may authorize a project subtree
	// before the model knows which source file it needs.
	ReadRoots            []string
	WriteRoots           []string
	CreateRoots          []string
	DeniedRoots          []string
	Commands             []string
	ReadOnly             bool
	AllowResearch        bool
	AllowUserQuestions   bool
	AllowDynamicCommands bool
	NoTools              bool
}

type aipPermissionGate struct {
	root           string
	read           map[string]struct{}
	write          map[string]struct{}
	create         map[string]struct{}
	readRoots      []string
	writeRoots     []string
	createRoots    []string
	deniedRoots    []string
	commands       map[string]struct{}
	readOnly       bool
	allowResearch  bool
	allowQuestions bool
	allowDynamic   bool
	noTools        bool
	base           *permission.Gate
}

var aipDeniedTools = map[string]struct{}{
	"install_source": {}, "task": {}, "run_skill": {},
	"move_file": {}, "delete_file": {}, "delete_range": {}, "delete_symbol": {},
	"notebook_edit": {}, "config_write": {}, "ask": {}, "remember": {}, "forget": {},
}

var aipScopedReadTools = map[string]struct{}{
	"read_file": {}, "read_symbol": {}, "list_symbols": {}, "grep": {}, "glob": {}, "ls": {}, "directory_tree": {},
}

// SetAIPPolicy replaces the executor's normal permission gate with a transient,
// fail-closed gate derived from an approved AIP scope. It does not mutate the
// user's Reasonix allowlist.
func (c *Controller) SetAIPPolicy(spec AIPPolicySpec) {
	gate := newAIPPermissionGate(c.workspaceRoot, spec)
	if c.executor != nil {
		c.executor.SetGate(gate)
		if spec.NoTools {
			c.executor.SetTools(tool.NewRegistry())
		}
	}
}

// RunAIPReadOnlyTurn runs an independent structured role without the
// interactive plan contract or approval handoff. The transient AIP permission
// gate, not Plan Mode, is the authority that keeps these tools read-only.
func (c *Controller) RunAIPReadOnlyTurn(ctx context.Context, input string) error {
	ctx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	if c.running || c.rotating {
		c.mu.Unlock()
		cancel()
		return ErrTurnRunning
	}
	c.cancel = cancel
	c.running = true
	c.canceling = false
	previousPlan := c.planMode
	c.planMode = false
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.planMode = previousPlan
		c.running = false
		c.cancel = nil
		c.canceling = false
		c.mu.Unlock()
		cancel()
	}()
	return newTurnOrchestrator(c).runAIPReadOnlyTurn(ctx, input)
}

func newAIPPermissionGate(root string, spec AIPPolicySpec) *aipPermissionGate {
	allow := make([]string, 0, len(spec.WritePaths)+len(spec.CreatePaths)+len(spec.Commands))
	for _, path := range append(append([]string{}, spec.WritePaths...), spec.CreatePaths...) {
		if clean, ok := aipRelativePath(root, path); ok {
			allow = append(allow, "Edit("+clean+")")
		}
	}
	for _, command := range spec.Commands {
		command = strings.TrimSpace(command)
		if command != "" {
			allow = append(allow, "Bash("+command+")")
		}
	}
	return &aipPermissionGate{
		root: root, read: aipPathSet(root, append(append([]string{}, spec.ReadPaths...), append(spec.WritePaths, spec.CreatePaths...)...)),
		write: aipPathSet(root, spec.WritePaths), create: aipPathSet(root, spec.CreatePaths),
		readRoots: aipRootPaths(root, spec.ReadRoots), writeRoots: aipRootPaths(root, spec.WriteRoots),
		createRoots: aipRootPaths(root, spec.CreateRoots), deniedRoots: aipRootPaths(root, spec.DeniedRoots),
		commands: aipStringSet(spec.Commands), readOnly: spec.ReadOnly,
		allowResearch:  spec.AllowResearch,
		allowQuestions: spec.AllowUserQuestions,
		allowDynamic:   spec.AllowDynamicCommands,
		noTools:        spec.NoTools,
		base:           permission.NewGate(permission.New("deny", allow, nil, nil), nil),
	}
}

// NewAIPPermissionGate exposes the runtime-owned gate to in-process AIP agent
// factories. It returns the narrow agent contract rather than the concrete gate
// so callers cannot inspect or mutate its allow sets.
func NewAIPPermissionGate(root string, spec AIPPolicySpec) agent.Gate {
	return newAIPPermissionGate(root, spec)
}

func (g *aipPermissionGate) Check(ctx context.Context, toolName string, args json.RawMessage, readOnly bool) (bool, string, error) {
	if g.noTools {
		return false, "blocked by AIP authority: this role has no tool capability", nil
	}
	if toolName == "web_search" || toolName == "web_fetch" {
		if !g.readOnly || !g.allowResearch {
			return false, "blocked by AIP authority: network research was not granted", nil
		}
		return true, "", nil
	}
	if toolName == "ask" && g.allowQuestions {
		return true, "", nil
	}
	if _, denied := aipDeniedTools[toolName]; denied {
		return false, "blocked by AIP authority: this operation is outside the approved program", nil
	}
	if toolName == "bash" {
		command := strings.TrimSpace(permission.Subject(args))
		if g.readOnly {
			return false, "blocked by AIP checker policy: shell execution is not available", nil
		}
		if _, ok := g.commands[command]; !ok {
			if !g.allowDynamic || !aipDynamicCommandAllowed(command) {
				return false, "blocked by AIP authority: shell command is outside the isolated execution policy", nil
			}
			// The static permission.Gate only knows exact commands. A dynamic
			// command has passed the narrower AIP command grammar and is still
			// confined by the task-local Workspace sandbox used for this run.
			return true, "", nil
		}
	}
	if permission.IsFileMutationTool(toolName) {
		if g.readOnly {
			return false, "blocked by AIP checker policy: workspace writes are not available", nil
		}
		subjects := permission.Subjects(args)
		if len(subjects) == 0 {
			return false, "blocked by AIP authority: writer path could not be determined", nil
		}
		for _, subject := range subjects {
			path, ok := aipRelativePath(g.root, subject)
			if !ok || g.denies(path) {
				return false, "blocked by AIP authority: writer path escapes the workspace", nil
			}
			if _, writeOK := g.write[path]; !writeOK {
				if _, createOK := g.create[path]; !createOK {
					if !aipPathWithinRoots(path, g.writeRoots) && !aipPathWithinRoots(path, g.createRoots) {
						return false, "blocked by AIP authority: path is outside approved write/create scope", nil
					}
				}
			}
		}
		// A root-authorized task cannot be represented by permission.Gate's
		// exact Edit(...) list. It has already passed the narrower AIP root and
		// deny checks above and remains inside the disposable workspace.
		if len(g.writeRoots) > 0 || len(g.createRoots) > 0 {
			return true, "", nil
		}
	}
	if _, scoped := aipScopedReadTools[toolName]; scoped {
		subjects := permission.Subjects(args)
		if len(subjects) == 0 {
			return false, "blocked by AIP authority: broad workspace discovery is not approved", nil
		}
		for _, subject := range subjects {
			path, ok := aipRelativePath(g.root, subject)
			if !ok || g.denies(path) || !g.readAllowsTool(toolName, path) {
				return false, "blocked by AIP authority: read path is outside approved evidence", nil
			}
		}
		if len(g.readRoots) > 0 {
			return true, "", nil
		}
	}
	return g.base.Check(ctx, toolName, args, readOnly)
}

// aipDynamicCommandAllowed is deliberately a small, shell-free grammar for
// the parent Agent execution loop. It gives the model room to choose normal
// project inspection, build, and test commands without permitting pipes,
// redirection, global installation, configuration changes, or a second shell
// that could escape the task-local command boundary.
func aipDynamicCommandAllowed(command string) bool {
	command = strings.TrimSpace(command)
	if command == "" || strings.ContainsAny(command, "\r\n;&|`$><") || strings.Contains(command, "$(") {
		return false
	}
	// A task-local shell must never use path traversal or an absolute path to
	// turn the candidate workspace into a read bypass for archived projects,
	// hidden evidence, or user files. Host-authored exact commands remain the
	// only route for an explicitly contracted external runtime.
	if strings.Contains(command, "../") || strings.Contains(command, "..\\") || strings.Contains(command, `:\`) || strings.HasPrefix(command, "/") {
		return false
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	first := strings.TrimSuffix(strings.ToLower(filepath.Base(fields[0])), ".exe")
	switch first {
	case "go", "python", "python3", "python3.8", "pytest", "node", "npm", "pnpm", "git", "rg", "find", "ls", "dir":
	default:
		return false
	}
	lower := " " + strings.ToLower(command) + " "
	for _, forbidden := range []string{
		" --global ", " -g ", " pip install ", " npm install ", " pnpm add ",
		" python -m pip ", " go get ", " go install ", " go env -w ", " go clean -modcache ",
		" git config ", " git clone ", " git fetch ", " git pull ", " git push ", " git remote ", " git submodule ",
		" npm publish ", " pnpm publish ", " curl ", " wget ", " invoke-webrequest ",
		" start-process ", " remove-item ", " rm -rf ", " del /", " format ",
	} {
		if strings.Contains(lower, forbidden) {
			return false
		}
	}
	return true
}

func (g *aipPermissionGate) readAllowsTool(toolName, path string) bool {
	// Listing a parent directory exposes every sibling name, including denied
	// archives or previous experiments. File reads can use the parent relation,
	// but discovery tools require an explicitly published directory projection.
	switch toolName {
	case "ls", "directory_tree", "glob":
		if _, ok := g.read[path]; ok {
			return true
		}
		return aipPathWithinRoots(path, g.readRoots)
	default:
		return g.readAllows(path)
	}
}

func (g *aipPermissionGate) readAllows(path string) bool {
	if aipPathWithinRoots(path, g.readRoots) {
		return true
	}
	if _, ok := g.read[path]; ok {
		return true
	}
	for allowed := range g.read {
		parent := filepath.ToSlash(filepath.Dir(allowed))
		if path == parent || path == "." && parent == "." {
			return true
		}
	}
	return false
}

func (g *aipPermissionGate) denies(path string) bool {
	return aipPathWithinRoots(path, g.deniedRoots)
}

func aipPathSet(root string, paths []string) map[string]struct{} {
	out := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		if clean, ok := aipRelativePath(root, path); ok {
			out[clean] = struct{}{}
		}
	}
	return out
}

func aipRootPaths(root string, paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if clean, ok := aipRelativePath(root, path); ok {
			out = append(out, clean)
		}
	}
	return normalizeAIPPaths(out)
}

func normalizeAIPPaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		path = filepath.ToSlash(filepath.Clean(strings.TrimSpace(path)))
		if path == "" {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	return out
}

func aipPathWithinRoots(path string, roots []string) bool {
	path = filepath.ToSlash(filepath.Clean(path))
	for _, root := range roots {
		root = filepath.ToSlash(filepath.Clean(root))
		if root == "." || path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/") {
			return true
		}
	}
	return false
}

func aipStringSet(values []string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out[value] = struct{}{}
		}
	}
	return out
}

func aipRelativePath(root, path string) (string, bool) {
	root = filepath.Clean(strings.TrimSpace(root))
	path = strings.TrimSpace(path)
	if root == "" || path == "" {
		return "", false
	}
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return "", false
		}
		path = rel
	}
	clean := filepath.Clean(path)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(clean), true
}

var _ interface {
	Check(context.Context, string, json.RawMessage, bool) (bool, string, error)
} = (*aipPermissionGate)(nil)
