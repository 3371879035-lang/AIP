// Package native contains the in-process AIP integration used by the main
// Reasonix controller. It shares the provider and stable system prompt, while
// creating fresh sessions and workspace-bound tools for every internal role.
package native

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"

	"reasonix/internal/agent"
	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/netclient"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

type Factory struct {
	Provider      provider.Provider
	Pricing       *provider.Pricing
	ContextWindow int
	SystemPrompt  string
	ToolNames     []string
	// SourceRegistry is the live Reasonix capability source. Workspace-bound
	// built-ins are always reconstructed against the isolated AIP workspace;
	// only authorized external tools are reused from this registry.
	SourceRegistry *tool.Registry
	MaxSteps       int
	ProxySpec      netclient.ProxySpec
	// DisableSandbox and WindowsIsolatedFallback are Host-owned execution
	// modes. They never come from model output. On Windows the latter keeps
	// commands inside the disposable AIP workspace when the AppContainer Bash
	// backend is not the selected confinement mechanism.
	DisableSandbox          bool
	WindowsIsolatedFallback bool
	// SandboxNetwork is the existing Host configuration ceiling. A Run may
	// use network from sandboxed commands only when this ceiling and the same
	// AIP Authority both allow it.
	SandboxNetwork bool
}

var _ adapter.ControllerFactory = (*Factory)(nil)

// internalAIPSystemPrompt is intentionally role- and task-independent. The
// frozen role contract is supplied as the user message so the cache prefix
// stays stable and an internal role does not inherit the interactive host
// agent's planning and completion workflow.
const internalAIPSystemPrompt = `You are an internal AIP role executing one bounded operation.
The caller's frozen role contract is the sole authority for the task, evidence, scope, and output format.
Use only the tools exposed to you. Work directly and return a single final result.
Do not ask the user questions, delegate, create planning artifacts, or perform host workflow actions.
Do not claim verification, success, or permission from your own reasoning; only the AIP harness may establish those facts.
If the evidence or authority is insufficient, stop with a precise structured failure.`

// InternalSystemPrompt exposes the byte-stable prompt used by both the native
// factory and the standalone boot compatibility path.
func InternalSystemPrompt() string { return internalAIPSystemPrompt }

var aipReadToolNames = []string{
	"read_file",
	"grep",
	"glob",
	"ls",
	"code_index",
}

const aipComplexCriticReasoningByteLimit = 512 * 1024

var aipWorkspaceMutationToolNames = []string{
	"edit_file",
	"multi_edit",
	"write_file",
	"move_file",
	"notebook_edit",
	"delete_range",
	"delete_symbol",
}

var aipBuilderToolNames = append(append([]string{}, aipReadToolNames...), aipWorkspaceMutationToolNames...)

// aipParentExecutionToolNames is the task-local surface temporarily swapped
// into the parent L1 session. It intentionally excludes subagents, Skills,
// memory mutation, installers, configuration writers, and network tools. The
// AIP permission gate and workspace sandbox still validate every call.
var aipParentExecutionToolNames = append(append(append([]string{}, aipReadToolNames...), aipWorkspaceMutationToolNames...), "bash")

var aipResearchToolNames = []string{
	"read_file",
	"grep",
	"glob",
	"ls",
	"code_index",
	"web_search",
	"web_fetch",
}

func (f *Factory) NewAIPController(_ context.Context, root string, options adapter.ReasonixOptions, role control.AIPRole, policy control.AIPPolicySpec, sink event.Sink) (*control.Controller, error) {
	if f == nil || f.Provider == nil {
		return nil, errors.New("native AIP factory has no provider")
	}
	if !isInternalAIPRole(role) {
		return nil, errors.New("native AIP factory requires an internal role")
	}
	if root == "" {
		return nil, errors.New("native AIP factory requires a workspace root")
	}
	if err := validateFactoryPolicy(root, role, policy); err != nil {
		return nil, err
	}
	reg := f.workspaceRegistry(root, policy, role)
	maxSteps := RoleMaxSteps(role, options.MaxSteps, f.MaxSteps)
	ag := agent.New(f.Provider, reg, agent.NewSession(internalAIPSystemPrompt), agent.Options{
		MaxSteps: maxSteps, Pricing: f.Pricing, ContextWindow: f.ContextWindow,
		ReasoningByteLimit:      AIPRoleReasoningByteLimit(role),
		SuppressTurnPreferences: true,
		Gate:                    control.NewAIPPermissionGate(root, policy),
	}, sink)
	ctrl := control.New(control.Options{
		Runner: ag, Executor: ag, Sink: sink, WorkspaceRoot: root,
		SessionDir: options.SessionDir, AIPRole: role,
	})
	ctrl.EnsureSessionPath()
	return ctrl, nil
}

func (f *Factory) workspaceRegistry(root string, policy control.AIPPolicySpec, role control.AIPRole) *tool.Registry {
	if policy.NoTools {
		return tool.NewRegistry()
	}
	writeRoots := append(
		rootedPolicyPaths(root, append(append([]string{}, policy.WritePaths...), policy.CreatePaths...)),
		rootedPolicyRoots(root, append(append([]string{}, policy.WriteRoots...), policy.CreateRoots...))...,
	)
	ws := builtin.Workspace{
		Dir:        root,
		WriteRoots: writeRoots,
		Bash:       f.aipBashSandbox(writeRoots, policy.Authority),
		ProxySpec:  f.ProxySpec,
	}
	all := ws.Tools(f.ToolNames...)
	base := tool.NewRegistry()
	for _, item := range all {
		base.Add(item)
	}
	if policy.AllowResearch && (role == control.AIPRoleReflector || role == control.AIPRolePlanner) {
		focused := agent.FilterRegistry(base, aipResearchToolNames, append(agent.SubagentMetaTools(), "install_source", "connect_tool_source", "config_write")...)
		return agent.FilterReadOnlyRegistry(focused)
	}
	if role == control.AIPRoleReflector && !policy.AllowResearch {
		exclude := append(agent.SubagentMetaTools(), "web_search", "web_fetch", "install_source", "connect_tool_source", "config_write")
		focused := agent.FilterRegistry(base, aipReadToolNames, exclude...)
		return agent.FilterReadOnlyRegistry(focused)
	}
	return FilterRoleRegistry(base, role)
}

// NewAIPExecutionRegistry implements adapter.ParentExecutionRegistryFactory.
// It creates the only write-capable surface used by the parent task session:
// model continuity comes from the parent Agent, while filesystem and shell
// confinement remain task-local rather than inheriting the user's whole
// Reasonix workspace.
func (f *Factory) NewAIPExecutionRegistry(_ context.Context, root string, policy control.AIPPolicySpec) (*tool.Registry, error) {
	if f == nil {
		return nil, errors.New("native AIP execution registry factory is nil")
	}
	if err := validateFactoryPolicy(root, control.AIPRoleBuilder, policy); err != nil {
		return nil, err
	}
	writeRoots := append(
		rootedPolicyPaths(root, append(append([]string{}, policy.WritePaths...), policy.CreatePaths...)),
		rootedPolicyRoots(root, append(append([]string{}, policy.WriteRoots...), policy.CreateRoots...))...,
	)
	ws := builtin.Workspace{
		Dir:        root,
		WriteRoots: writeRoots,
		Bash:       f.aipBashSandbox(writeRoots, policy.Authority),
		ProxySpec:  f.ProxySpec,
	}
	all := ws.Tools(f.ToolNames...)
	base := tool.NewRegistry()
	for _, item := range all {
		base.Add(item)
	}
	f.addAuthorityExternalTools(base, policy.Authority)
	if bashTool, ok := base.Get("bash"); ok {
		base.Add(wslPythonBashTool{base: bashTool, workspaceRoot: root})
	}
	allowed := append(append([]string{}, aipParentExecutionToolNames...), authorityExternalToolNames(base, policy.Authority)...)
	exclude := append(agent.SubagentMetaTools(), "install_source", "connect_tool_source", "config_write", "ask", "remember", "forget")
	return agent.FilterRegistry(base, contract.NormalizeStrings(allowed), exclude...), nil
}

func (f *Factory) addAuthorityExternalTools(base *tool.Registry, authority contract.AuthorityEnvelope) {
	if f == nil || f.SourceRegistry == nil || base == nil {
		return
	}
	for _, name := range f.SourceRegistry.Names() {
		if _, exists := base.Get(name); exists {
			continue
		}
		candidate, ok := f.SourceRegistry.Get(name)
		if !ok || !authorityAllowsExternalTool(candidate, authority) {
			continue
		}
		base.Add(candidate)
	}
}

func authorityExternalToolNames(registry *tool.Registry, authority contract.AuthorityEnvelope) []string {
	if registry == nil {
		return nil
	}
	names := make([]string, 0)
	for _, name := range registry.Names() {
		candidate, ok := registry.Get(name)
		if ok && authorityAllowsExternalTool(candidate, authority) {
			names = append(names, name)
		}
	}
	return contract.NormalizeStrings(names)
}

func authorityAllowsExternalTool(candidate tool.Tool, authority contract.AuthorityEnvelope) bool {
	if candidate == nil {
		return false
	}
	authority = contract.NormalizeAuthorityEnvelope(authority)
	if !contract.HasAuthorityCapability(authority.Capabilities, contract.AuthoritySendNetwork) {
		return false
	}
	name := candidate.Name()
	if name == "web_search" || name == "web_fetch" {
		return candidate.ReadOnly()
	}
	if _, _, ok := tool.SplitMCPName(name); !ok {
		return false
	}
	server, ok := candidate.(tool.MCPServerAuthorization)
	if !ok || !server.MCPServerAuthorized() {
		return false
	}
	return candidate.ReadOnly() || contract.HasAuthorityCapability(authority.Capabilities, contract.AuthorityExternalEffect)
}

func (f *Factory) aipBashSandbox(writeRoots []string, authority contract.AuthorityEnvelope) sandbox.Spec {
	mode := "enforce"
	if f != nil && (f.DisableSandbox || runtime.GOOS == "windows" && f.WindowsIsolatedFallback) {
		mode = "off"
	}
	network := f != nil && f.SandboxNetwork && contract.HasAuthorityCapability(
		contract.NormalizeAuthorityEnvelope(authority).Capabilities,
		contract.AuthoritySendNetwork,
	)
	return sandbox.Spec{Mode: mode, WriteRoots: writeRoots, Network: network}
}

// NewAIPParentRegistry provides an isolated, role-filtered tool surface to a
// bounded parent-session L1 span. It is intentionally separate from the
// parent controller's normal registry so a continuous conversation never
// inherits the user's unrestricted workspace or ordinary capabilities.
func (f *Factory) NewAIPParentRegistry(_ context.Context, root string, role control.AIPRole, policy control.AIPPolicySpec) (*tool.Registry, error) {
	if f == nil {
		return nil, errors.New("native AIP parent registry factory is nil")
	}
	if role != control.AIPRoleAligner {
		return nil, errors.New("native AIP parent registry is reserved for L1")
	}
	if err := validateFactoryPolicy(root, role, policy); err != nil {
		return nil, err
	}
	return f.workspaceRegistry(root, policy, role), nil
}

// FilterRoleRegistry reduces a normal Reasonix registry to the tools required
// by one internal AIP role. It is shared with boot.Build so diagnostics and the
// user-facing native path exercise the same capability boundary.
func FilterRoleRegistry(base *tool.Registry, role control.AIPRole) *tool.Registry {
	// Checker judges the frozen task, canonical diff, and Harness evidence that
	// are projected into its prompt. Filesystem tools would let it reconstruct
	// Builder context or investigate unapproved repository state.
	if role == control.AIPRoleChecker {
		return tool.NewRegistry()
	}
	if role == control.AIPRoleReflector {
		focused := agent.FilterRegistry(base, aipResearchToolNames, append(agent.SubagentMetaTools(), "install_source", "connect_tool_source", "config_write")...)
		return agent.FilterReadOnlyRegistry(focused)
	}
	exclude := append(agent.SubagentMetaTools(), "web_search", "web_fetch", "install_source", "connect_tool_source", "config_write")
	if role == control.AIPRoleAligner || role == control.AIPRolePlanner || role == control.AIPRoleSpecChecker || role == control.AIPRoleVerifier || role == control.AIPRoleCritic {
		focused := agent.FilterRegistry(base, aipReadToolNames, exclude...)
		return agent.FilterReadOnlyRegistry(focused)
	}
	return agent.FilterRegistry(base, aipBuilderToolNames, exclude...)
}

// RoleMaxSteps keeps structured roles terse while giving the Builder enough
// bounded editing rounds for exact multi-file changes and one repair pass.
func RoleMaxSteps(role control.AIPRole, configured, fallback int) int {
	steps := configured
	if steps <= 0 {
		steps = fallback
	}
	if steps <= 0 {
		steps = 12
	}
	if role == control.AIPRoleBuilder && steps < 48 {
		return 48
	}
	return steps
}

func aipRoleMaxSteps(role control.AIPRole, configured, fallback int) int {
	return RoleMaxSteps(role, configured, fallback)
}

// AIPRoleReasoningByteLimit keeps Reasonix's standard client guard for every
// internal role except the independent Critic. The Critic receives a larger,
// finite buffer because it must inspect frozen multi-case acceptance evidence
// and emit a mechanically applicable counterexample. Time, tool, and graph
// limits remain Host-controlled.
func AIPRoleReasoningByteLimit(role control.AIPRole) int {
	if role == control.AIPRoleCritic {
		return aipComplexCriticReasoningByteLimit
	}
	return 0
}

func isInternalAIPRole(role control.AIPRole) bool {
	switch role {
	case control.AIPRoleAligner, control.AIPRolePlanner, control.AIPRoleSpecChecker, control.AIPRoleVerifier,
		control.AIPRoleBuilder, control.AIPRoleChecker, control.AIPRoleCritic, control.AIPRoleReflector:
		return true
	default:
		return false
	}
}

func validateFactoryPolicy(root string, role control.AIPRole, policy control.AIPPolicySpec) error {
	if policy.AllowResearch && role != control.AIPRoleReflector && role != control.AIPRolePlanner {
		return errors.New("native AIP research authority is reserved for L2 planning or reflection")
	}
	if role == control.AIPRoleReflector && !policy.ReadOnly {
		return errors.New("native AIP reflector requires a read-only policy")
	}
	if role == control.AIPRoleBuilder {
		if policy.ReadOnly {
			return errors.New("native AIP builder cannot use a read-only policy")
		}
		if len(policy.WritePaths)+len(policy.CreatePaths)+len(policy.WriteRoots)+len(policy.CreateRoots) == 0 {
			return errors.New("native AIP builder requires a write or create scope")
		}
	} else if !policy.ReadOnly {
		return errors.New("native AIP aligner/checker requires a read-only policy")
	}
	paths := append(append(append([]string{}, policy.ReadPaths...), policy.WritePaths...), policy.CreatePaths...)
	if len(rootedPolicyPaths(root, paths)) != len(paths) {
		return errors.New("native AIP policy contains an invalid or out-of-workspace path")
	}
	roots := append(append(append([]string{}, policy.ReadRoots...), policy.WriteRoots...), policy.CreateRoots...)
	roots = append(roots, policy.DeniedRoots...)
	if len(rootedPolicyRoots(root, roots)) != len(roots) {
		return errors.New("native AIP policy contains an invalid or out-of-workspace root")
	}
	return nil
}

func rootedPolicyPaths(root string, paths []string) []string {
	root = filepath.Clean(root)
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if filepath.IsAbs(strings.TrimSpace(path)) {
			continue
		}
		path = filepath.Clean(path)
		if path == "." || path == "" {
			continue
		}
		candidate := filepath.Join(root, path)
		rel, err := filepath.Rel(root, candidate)
		if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		out = append(out, filepath.Clean(candidate))
	}
	return out
}

// rootedPolicyRoots validates directory authority. Unlike exact path lists,
// a root may be "." because the AIP workspace is already a materialized,
// denied-path-filtered task copy rather than the user's full checkout.
func rootedPolicyRoots(root string, paths []string) []string {
	root = filepath.Clean(root)
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if filepath.IsAbs(strings.TrimSpace(path)) {
			continue
		}
		path = filepath.Clean(path)
		if path == "" || path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator)) {
			continue
		}
		candidate := filepath.Join(root, path)
		rel, err := filepath.Rel(root, candidate)
		if err != nil || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		out = append(out, filepath.Clean(candidate))
	}
	return out
}

func SessionDir(root, role string) string {
	return filepath.Join(root, "aip", "agents", role)
}
