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
	ReadPaths     []string
	WritePaths    []string
	CreatePaths   []string
	Commands      []string
	ReadOnly      bool
	AllowResearch bool
	NoTools       bool
}

type aipPermissionGate struct {
	root          string
	read          map[string]struct{}
	write         map[string]struct{}
	create        map[string]struct{}
	commands      map[string]struct{}
	readOnly      bool
	allowResearch bool
	noTools       bool
	base          *permission.Gate
}

var aipDeniedTools = map[string]struct{}{
	"install_source": {}, "task": {}, "run_skill": {},
	"move_file": {}, "delete_file": {}, "delete_range": {}, "delete_symbol": {},
	"notebook_edit": {}, "config_write": {},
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
		commands: aipStringSet(spec.Commands), readOnly: spec.ReadOnly,
		allowResearch: spec.AllowResearch,
		noTools:       spec.NoTools,
		base:          permission.NewGate(permission.New("deny", allow, nil, nil), nil),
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
	if _, denied := aipDeniedTools[toolName]; denied {
		return false, "blocked by AIP authority: this operation is outside the approved program", nil
	}
	if toolName == "bash" {
		command := strings.TrimSpace(permission.Subject(args))
		if g.readOnly {
			return false, "blocked by AIP checker policy: shell execution is not available", nil
		}
		if _, ok := g.commands[command]; !ok {
			return false, "blocked by AIP authority: shell command is not in the trusted command set", nil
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
			if !ok {
				return false, "blocked by AIP authority: writer path escapes the workspace", nil
			}
			if _, writeOK := g.write[path]; !writeOK {
				if _, createOK := g.create[path]; !createOK {
					return false, "blocked by AIP authority: path is outside approved write/create scope", nil
				}
			}
		}
	}
	if _, scoped := aipScopedReadTools[toolName]; scoped {
		subjects := permission.Subjects(args)
		if len(subjects) == 0 {
			return false, "blocked by AIP authority: broad workspace discovery is not approved", nil
		}
		for _, subject := range subjects {
			path, ok := aipRelativePath(g.root, subject)
			if !ok || !g.readAllowsTool(toolName, path) {
				return false, "blocked by AIP authority: read path is outside approved evidence", nil
			}
		}
	}
	return g.base.Check(ctx, toolName, args, readOnly)
}

func (g *aipPermissionGate) readAllowsTool(toolName, path string) bool {
	// Listing a parent directory exposes every sibling name, including denied
	// archives or previous experiments. File reads can use the parent relation,
	// but discovery tools require an explicitly published directory projection.
	switch toolName {
	case "ls", "directory_tree", "glob":
		_, ok := g.read[path]
		return ok
	default:
		return g.readAllows(path)
	}
}

func (g *aipPermissionGate) readAllows(path string) bool {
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

func aipPathSet(root string, paths []string) map[string]struct{} {
	out := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		if clean, ok := aipRelativePath(root, path); ok {
			out[clean] = struct{}{}
		}
	}
	return out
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
