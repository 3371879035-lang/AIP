package control

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"reasonix/internal/agent"
	"reasonix/internal/aip/contract"
	"reasonix/internal/permission"
	"reasonix/internal/tool"
)

// AIPPolicySpec is the runtime-owned authority for one AIP worker or checker.
// It is deliberately independent of model output and never persists to config.
type AIPPolicySpec struct {
	// Authority is the single product permission decision for this span. The
	// remaining fields are exact execution projections, not an independent
	// user-facing policy.
	Authority contract.AuthorityEnvelope
	// AuthorizeAction is the AIP Host decision port for concrete effects that
	// become knowable only at tool-call time. It is not a Worker approver and
	// does not create a second permission store.
	AuthorizeAction func(context.Context, contract.ScopeRiskFacts) (bool, error)
	ReadPaths       []string
	WritePaths      []string
	CreatePaths     []string
	// Roots are an AuthorityEnvelope projection for the parent execution loop.
	// They are deliberately separate from the exact paths used by legacy
	// receipts and verifier contracts: a task may authorize a project subtree
	// before the model knows which source file it needs.
	ReadRoots            []string
	WriteRoots           []string
	CreateRoots          []string
	DeniedRoots          []string
	Commands             []string
	DynamicExecutables   []string
	ReadOnly             bool
	AllowResearch        bool
	AllowUserQuestions   bool
	AllowDynamicCommands bool
	NoTools              bool
}

type aipPermissionGate struct {
	root            string
	authority       contract.AuthorityEnvelope
	read            map[string]struct{}
	write           map[string]struct{}
	create          map[string]struct{}
	readRoots       []string
	writeRoots      []string
	createRoots     []string
	deniedRoots     []string
	commands        map[string]struct{}
	readOnly        bool
	allowResearch   bool
	allowQuestions  bool
	allowDynamic    bool
	noTools         bool
	authorizeAction func(context.Context, contract.ScopeRiskFacts) (bool, error)
	base            *permission.Gate
}

// These tools alter product configuration, task topology, or durable user
// memory rather than the authorized task workspace. They remain Host-owned.
// Workspace mutation tools are governed uniformly by the Authority below and
// mechanically confined by their bound workspace implementations.
var aipHostReservedTools = map[string]struct{}{
	"install_source": {}, "connect_tool_source": {}, "task": {}, "run_skill": {},
	"config_write": {}, "ask": {}, "remember": {}, "forget": {},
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
	authority := contract.NormalizeAuthorityEnvelope(spec.Authority)
	readRoots := spec.ReadRoots
	writeRoots := spec.WriteRoots
	createRoots := spec.CreateRoots
	deniedRoots := spec.DeniedRoots
	if authorityEnvelopePresent(authority) {
		readRoots = authority.ReadRoots
		writeRoots = authority.WriteRoots
		createRoots = authority.CreateRoots
		deniedRoots = authority.DeniedRoots
		if strings.TrimSpace(authority.ProjectRoot) != "" && !sameAIPPath(root, authority.ProjectRoot) {
			readRoots, writeRoots, createRoots = nil, nil, nil
		}
	}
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
		root: root, authority: authority,
		read:  aipPathSet(root, append(append([]string{}, spec.ReadPaths...), append(spec.WritePaths, spec.CreatePaths...)...)),
		write: aipPathSet(root, spec.WritePaths), create: aipPathSet(root, spec.CreatePaths),
		readRoots: aipRootPaths(root, readRoots), writeRoots: aipRootPaths(root, writeRoots),
		createRoots: aipRootPaths(root, createRoots), deniedRoots: aipRootPaths(root, deniedRoots),
		commands: aipStringSet(spec.Commands), readOnly: spec.ReadOnly,
		allowResearch:   spec.AllowResearch,
		allowQuestions:  spec.AllowUserQuestions,
		allowDynamic:    spec.AllowDynamicCommands,
		noTools:         spec.NoTools,
		authorizeAction: spec.AuthorizeAction,
		base:            permission.NewGate(permission.New("deny", allow, nil, nil), nil),
	}
}

// NewAIPPermissionGate exposes the runtime-owned gate to in-process AIP agent
// factories. It returns the narrow agent contract rather than the concrete gate
// so callers cannot inspect or mutate its allow sets.
func NewAIPPermissionGate(root string, spec AIPPolicySpec) agent.Gate {
	return newAIPPermissionGate(root, spec)
}

func (*aipPermissionGate) RequiresMCPCallCheck() bool { return true }

func (g *aipPermissionGate) Check(ctx context.Context, toolName string, args json.RawMessage, readOnly bool) (bool, string, error) {
	if g.noTools {
		return false, "blocked by AIP authority: this role has no tool capability", nil
	}
	if _, _, isMCP := tool.SplitMCPName(toolName); isMCP {
		server, operation, _ := tool.SplitMCPName(toolName)
		if !g.hasAuthority() || !contract.HasAuthorityCapability(g.authority.Capabilities, contract.AuthoritySendNetwork) {
			return false, "blocked by AIP authority: this Run does not grant external data transfer", nil
		}
		if !readOnly && !contract.HasAuthorityCapability(g.authority.Capabilities, contract.AuthorityExternalEffect) {
			return false, "blocked by AIP authority: this Run does not grant external side effects", nil
		}
		facts := contract.ScopeRiskFacts{
			NetworkDestinations: []string{server}, DataLeavesMachine: true,
			Persistence: "external", Reversibility: "unknown",
		}
		if !readOnly {
			facts.ExternalSideEffects = []string{"mcp:" + server + "/" + operation}
		}
		if allow, reason, err := g.authorizeConcreteAction(ctx, facts, readOnly); !allow || err != nil {
			return false, reason, err
		}
		return true, "", nil
	}
	if toolName == "web_search" || toolName == "web_fetch" {
		if g.hasAuthority() {
			if !readOnly || !contract.HasAuthorityCapability(g.authority.Capabilities, contract.AuthoritySendNetwork) {
				return false, "blocked by AIP authority: network research was not granted", nil
			}
			facts := contract.ScopeRiskFacts{
				NetworkDestinations: []string{"web"}, DataLeavesMachine: true,
				Persistence: "external", Reversibility: "unknown",
			}
			if allow, reason, err := g.authorizeConcreteAction(ctx, facts, true); !allow || err != nil {
				return false, reason, err
			}
			return true, "", nil
		}
		if !g.readOnly || !g.allowResearch {
			return false, "blocked by AIP authority: network research was not granted", nil
		}
		return true, "", nil
	}
	if toolName == "ask" && g.allowQuestions {
		return true, "", nil
	}
	if _, reserved := aipHostReservedTools[toolName]; reserved {
		return false, "blocked by AIP authority: this operation is outside the approved program", nil
	}
	if toolName == "bash" {
		command := strings.TrimSpace(permission.Subject(args))
		if g.readOnly && !readOnly {
			return false, "blocked by AIP authority: this Run does not permit state-changing commands", nil
		}
		if g.hasAuthority() && !contract.HasAuthorityCapability(g.authority.Capabilities, contract.AuthorityExecuteProcess) {
			return false, "blocked by AIP checker policy: shell execution is not available", nil
		}
		if _, ok := g.commands[command]; !ok {
			if !g.allowDynamic {
				return false, "blocked by AIP authority: shell command is outside the isolated execution policy", nil
			}
			// Command syntax and executable choice belong to the Worker. AIP
			// grants process execution as one capability; the existing Reasonix
			// sandbox enforces filesystem and network effects.
			return true, "", nil
		}
	}
	if permission.IsFileMutationTool(toolName) {
		if g.readOnly || g.hasAuthority() && !contract.HasAuthorityCapability(g.authority.Capabilities, contract.AuthorityWriteWorkspace) {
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
			if g.hasAuthority() && !aipPathWithinRoots(path, g.writeRoots) && !aipPathWithinRoots(path, g.createRoots) {
				return false, "blocked by AIP authority: path is outside the authorized workspace roots", nil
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
		if g.hasAuthority() && (!contract.HasAuthorityCapability(g.authority.Capabilities, contract.AuthorityReadLocal) ||
			!contract.HasAuthorityCapability(g.authority.Capabilities, contract.AuthorityDiscloseModel)) {
			return false, "blocked by AIP authority: local read or model disclosure was not granted", nil
		}
		subjects := permission.Subjects(args)
		if len(subjects) == 0 {
			return false, "blocked by AIP authority: broad workspace discovery is not approved", nil
		}
		for _, subject := range subjects {
			if aipAuthorityInputAllowsRead(g.authority, g.root, subject) {
				continue
			}
			path, ok := aipRelativePath(g.root, subject)
			if !ok || g.denies(path) || g.hasAuthority() && !aipPathWithinRoots(path, g.readRoots) || !g.readAllowsTool(toolName, path) {
				return false, "blocked by AIP authority: read path is outside approved evidence", nil
			}
		}
		return true, "", nil
	}
	return g.base.Check(ctx, toolName, args, readOnly)
}

func (g *aipPermissionGate) authorizeConcreteAction(ctx context.Context, facts contract.ScopeRiskFacts, readOnly bool) (bool, string, error) {
	requiresDecision := false
	switch g.authority.Profile {
	case contract.AuthorityProfileFull, contract.AuthorityProfileCustom:
		requiresDecision = false
	case contract.AuthorityProfileAutomatic:
		requiresDecision = !readOnly || facts.DeleteOrMove || facts.UsesCredentials || len(facts.ExternalSideEffects) > 0
	default:
		requiresDecision = true
	}
	if !requiresDecision {
		return true, "", nil
	}
	if g.authorizeAction == nil {
		return false, "blocked by AIP authority: this action requires a Host decision", nil
	}
	allow, err := g.authorizeAction(ctx, facts)
	if err != nil {
		return false, "blocked by AIP authority: Host decision failed", err
	}
	if !allow {
		return false, "blocked by AIP authority: the user declined this action", nil
	}
	return true, "", nil
}

func aipAuthorityInputAllowsRead(authority contract.AuthorityEnvelope, workspaceRoot, subject string) bool {
	if !contract.HasAuthorityCapability(authority.Capabilities, contract.AuthorityReadLocal) ||
		!contract.HasAuthorityCapability(authority.Capabilities, contract.AuthorityDiscloseModel) {
		return false
	}
	target := strings.TrimSpace(subject)
	if !filepath.IsAbs(target) {
		target = filepath.Join(workspaceRoot, target)
	}
	target, err := filepath.Abs(target)
	if err != nil || target == "" {
		return false
	}
	target = filepath.Clean(target)
	for _, input := range authority.Inputs {
		if !authorityInputHasCapability(input, contract.AuthorityReadLocal) ||
			!authorityInputHasCapability(input, contract.AuthorityDiscloseModel) {
			continue
		}
		root, err := filepath.Abs(strings.TrimSpace(input.LocalPath))
		if err != nil || root == "" {
			continue
		}
		root = filepath.Clean(root)
		if input.Kind != contract.AuthorityInputDirectory {
			if sameAIPPath(root, target) {
				return true
			}
			continue
		}
		rel, err := filepath.Rel(root, target)
		if err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return true
		}
	}
	return false
}

func authorityInputHasCapability(input contract.AuthorityInput, capability contract.AuthorityCapability) bool {
	for _, candidate := range input.Capabilities {
		if candidate == capability {
			return true
		}
	}
	return false
}

func sameAIPPath(left, right string) bool {
	if filepath.Clean(left) == filepath.Clean(right) {
		return true
	}
	return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}

func (g *aipPermissionGate) hasAuthority() bool {
	return g != nil && authorityEnvelopePresent(g.authority)
}

func authorityEnvelopePresent(authority contract.AuthorityEnvelope) bool {
	return strings.TrimSpace(authority.ProjectRoot) != "" || len(authority.Capabilities) > 0 || len(authority.Inputs) > 0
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
