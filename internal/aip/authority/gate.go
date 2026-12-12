package authority

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"reasonix/internal/permission"
	"reasonix/internal/sandbox"
	"reasonix/internal/tool"
)

type requestSink func(Request)

// ActionApprover resolves one permission.Policy Ask decision. It cannot grant
// capabilities, change the Grant, or remember a broader rule.
type ActionApprover interface {
	ApproveAction(context.Context, Request, json.RawMessage) (allow bool, reason string, err error)
}

type Gate struct {
	grant             Grant
	tools             *tool.Registry
	workDir           string
	onDeny            requestSink
	approver          ActionApprover
	plugins           map[string]actionPolicy
	readScope         *validatedScope
	verificationScope *validatedScope
}

func (g *Gate) SetApprover(approver ActionApprover) {
	if g != nil {
		g.approver = approver
	}
}

func NewGate(grant Grant, tools *tool.Registry, workDir string, onDeny func(Request)) (*Gate, error) {
	if err := validateGrant(grant); err != nil {
		return nil, err
	}
	if tools == nil {
		return nil, fmt.Errorf("tool registry is required")
	}
	resolved, err := resolvePathWithExistingParent(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve execution workspace: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("inspect execution workspace: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("execution workspace is not a directory")
	}
	return &Gate{grant: grant, tools: tools, workDir: resolved, onDeny: onDeny}, nil
}

// RestrictReads narrows a verifier's observation surface during composition.
// It does not change the parent Grant or normal task execution permissions.
func (g *Gate) RestrictReads(roots, files []string) error {
	scope, err := validateScope(Scope{Capabilities: []Capability{ReadLocal}, ReadRoots: roots, ReadFiles: files})
	if err != nil {
		return err
	}
	g.readScope = &scope
	return nil
}

// RestrictVerification confines an independent verifier to one disposable
// workspace plus already-authorized input files. It projects the immutable
// parent Grant onto derived candidate bytes and never adds a capability.
func (g *Gate) RestrictVerification(root string, inputFiles []string) error {
	if g == nil || !g.grant.Allows(ReadLocal) || !g.grant.Allows(DiscloseToModel) {
		return fmt.Errorf("verification requires local read and model disclosure Authority")
	}
	resolved, err := resolvePathWithExistingParent(root)
	if err != nil {
		return err
	}
	if resolved != g.workDir {
		return fmt.Errorf("verification root must be the execution workspace")
	}
	for _, path := range inputFiles {
		if !g.grant.AllowsReadPath(path) || !g.grant.AllowsDisclosurePath(path) {
			return fmt.Errorf("verification input is outside parent Authority")
		}
	}
	capabilities := []Capability{ReadLocal, DiscloseToModel}
	writeRoots := []string(nil)
	if g.grant.Allows(WriteOrDelete) {
		capabilities = append(capabilities, WriteOrDelete)
		writeRoots = []string{resolved}
	}
	scope, err := validateScope(Scope{
		Capabilities: capabilities, ReadRoots: []string{resolved}, ReadFiles: inputFiles,
		DisclosureRoots: []string{resolved}, DisclosureFiles: inputFiles, WriteRoots: writeRoots,
	})
	if err != nil {
		return err
	}
	g.verificationScope = &scope
	return nil
}

type actionPolicy struct {
	readOnly  bool
	pathBound bool
	required  []Capability
}

var actionPolicies = map[string]actionPolicy{
	// These tools are bound to product-owned records, never arbitrary file paths.
	// Mutations still use the same allow/ask/deny policy as all other tools.
	"memory":                      {readOnly: true},
	"remember":                    {},
	"forget":                      {},
	"aip_set_delivery_preference": {},
	"read_file":                   {readOnly: true, pathBound: true, required: []Capability{ReadLocal, DiscloseToModel}},
	"ls":                          {readOnly: true, pathBound: true, required: []Capability{ReadLocal, DiscloseToModel}},
	"glob":                        {readOnly: true, pathBound: true, required: []Capability{ReadLocal, DiscloseToModel}},
	"grep":                        {readOnly: true, pathBound: true, required: []Capability{ReadLocal, DiscloseToModel}},
	"web_fetch":                   {readOnly: true, required: []Capability{SendToNetwork, DiscloseToModel}},
	"inspect_artifact":            {readOnly: true, pathBound: true, required: []Capability{ReadLocal, DiscloseToModel}},
	"write_file":                  {pathBound: true, required: []Capability{WriteOrDelete}},
	"edit_file":                   {pathBound: true, required: []Capability{WriteOrDelete}},
	"bash":                        {required: []Capability{ExecuteLocalProcess}},
	"bash_output":                 {readOnly: true, required: []Capability{DiscloseToModel}},
	"wait":                        {readOnly: true, required: []Capability{DiscloseToModel}},
	"kill_shell":                  {required: []Capability{ExecuteLocalProcess}},
}

// ValidateTool checks composition against the same action catalog used by Gate.
// Tool availability never grants a capability.
func ValidateTool(candidate tool.Tool) error {
	if candidate == nil {
		return fmt.Errorf("tool is required")
	}
	policy, ok := actionPolicies[candidate.Name()]
	if !ok {
		return fmt.Errorf("tool %q has not been integrated with AIP Authority", candidate.Name())
	}
	if candidate.ReadOnly() != policy.readOnly {
		return fmt.Errorf("registered tool metadata does not match the AIP action")
	}
	return nil
}

// A tool with no possible grant should not be advertised. This is the same
// capability check as dispatch; path and approval decisions need actual args.
func (g *Gate) CanOfferTool(name string) bool {
	_, reason := g.action(name)
	return reason == ""
}

func (g *Gate) action(name string) (actionPolicy, string) {
	policy, supported := actionPolicies[name]
	if !supported {
		policy, supported = g.plugins[name]
	}
	if !supported {
		return policy, "tool is unavailable in this AIP runtime"
	}
	if g.readScope != nil && (!policy.readOnly || !policy.pathBound) {
		return policy, "tool is not an inspection read"
	}
	if name == "bash" && !sandbox.Available() {
		policy.required = append(policy.required, UnconfinedHostProcess)
	}
	for _, capability := range policy.required {
		if !g.grant.Allows(capability) {
			return policy, fmt.Sprintf("current Authority does not grant %s", capability)
		}
	}
	return policy, ""
}

func (g Grant) toolDecision(name string, readOnly bool, args json.RawMessage) permission.Decision {
	if g.toolPolicy == nil {
		return permission.Allow
	}
	return g.toolPolicy.Decide(name, readOnly, args)
}

// Background context cannot prompt for a memory read or silently approve Ask.
func (g Grant) AllowsMemoryBackground() bool {
	return g.ID() != "" && g.toolDecision("memory", true, json.RawMessage(`{"operation":"list"}`)) == permission.Allow
}

// Check implements agent.Gate. The mapping describes generic execution
// capabilities, not tasks, languages, command forms, or user types.
func (g *Gate) Check(ctx context.Context, toolName string, args json.RawMessage, readOnly bool) (bool, string, error) {
	if err := ctx.Err(); err != nil {
		return false, "authority check cancelled", err
	}
	if g == nil || g.tools == nil {
		return false, "tool is unavailable in this AIP runtime", nil
	}
	registered, exists := g.tools.Get(toolName)
	policy, reason := g.action(toolName)
	if !exists {
		reason = "tool is unavailable in this AIP runtime"
	}
	if reason != "" {
		return g.deny(toolName, "", policy.required, reason), reason, nil
	}
	if readOnly != policy.readOnly || registered.ReadOnly() != policy.readOnly {
		reason := "registered tool metadata does not match the AIP action"
		return g.deny(toolName, "", policy.required, reason), reason, nil
	}
	required := policy.required
	decision := g.grant.toolDecision(toolName, readOnly, args)
	if !policy.pathBound {
		return g.resolvePolicyDecision(ctx, decision, toolName, "", required, args)
	}
	var parameters struct {
		Path    string `json:"path"`
		Pattern string `json:"pattern"`
	}
	if err := json.Unmarshal(args, &parameters); err != nil {
		reason := "tool path is missing or malformed"
		return g.deny(toolName, "", required, reason), reason, nil
	}
	path := strings.TrimSpace(parameters.Path)
	if path == "" && toolName == "glob" {
		root, _ := doublestar.SplitPattern(filepath.ToSlash(filepath.Join(g.workDir, parameters.Pattern)))
		if filepath.IsAbs(parameters.Pattern) {
			root, _ = doublestar.SplitPattern(filepath.ToSlash(parameters.Pattern))
		}
		path = filepath.FromSlash(root)
	}
	if path == "" && (toolName == "ls" || toolName == "grep") {
		path = "."
	}
	if path == "" {
		reason := "tool path is missing or malformed"
		return g.deny(toolName, "", required, reason), reason, nil
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(g.workDir, path)
	}
	if g.readScope != nil && !g.readScope.allowsPath(ReadLocal, path) {
		reason := "path is outside this independent inspection's artifacts"
		return g.deny(toolName, path, required, reason), reason, nil
	}
	if g.grant.toolPolicy != nil {
		resolved, err := resolvePathWithExistingParent(path)
		if err != nil {
			return false, "cannot resolve tool path", err
		}
		// Aliases are the same resource, not additional authorization requests.
		// Retain explicit deny/ask rules on canonical paths without applying a
		// second writer fallback after the raw call was already allowed.
		aliases := *g.grant.toolPolicy
		aliases.Mode = permission.Allow
		decision = mergeDecision(decision, aliases.DecideSubjects(toolName, readOnly, []string{path, resolved}))
	}
	allowed := false
	switch toolName {
	case "read_file", "inspect_artifact", "ls", "glob", "grep":
		if g.verificationScope != nil {
			allowed = g.verificationScope.allowsPath(ReadLocal, path) &&
				g.verificationScope.allowsPath(DiscloseToModel, path)
		} else {
			allowed = g.grant.AllowsReadPath(path) && g.grant.AllowsDisclosurePath(path)
		}
	case "write_file", "edit_file":
		if g.verificationScope != nil {
			allowed = g.verificationScope.allowsPath(WriteOrDelete, path)
		} else {
			allowed = g.grant.AllowsWritePath(path)
		}
	}
	if !allowed {
		reason := "path is outside the roots authorized for this action"
		return g.deny(toolName, path, required, reason), reason, nil
	}
	return g.resolvePolicyDecision(ctx, decision, toolName, path, required, args)
}

func mergeDecision(left, right permission.Decision) permission.Decision {
	if left == permission.Deny || right == permission.Deny {
		return permission.Deny
	}
	if left == permission.Ask || right == permission.Ask {
		return permission.Ask
	}
	return permission.Allow
}

func (g *Gate) resolvePolicyDecision(ctx context.Context, decision permission.Decision, toolName, path string, required []Capability, args json.RawMessage) (bool, string, error) {
	if decision == permission.Allow {
		return true, "", nil
	}
	reason := "tool permission: " + decision.String()
	request := g.request(toolName, path, required, reason)
	if decision == permission.Deny || g.approver == nil {
		return g.denyRequest(request), reason, nil
	}
	allowed, approvalReason, err := g.approver.ApproveAction(ctx, request, append(json.RawMessage(nil), args...))
	if err != nil {
		return false, "approval aborted", err
	}
	if !allowed {
		if strings.TrimSpace(approvalReason) != "" {
			reason = strings.TrimSpace(approvalReason)
		}
		return g.denyRequest(g.request(toolName, path, required, reason)), reason, nil
	}
	return true, "", nil
}

func (g *Gate) request(toolName, path string, required []Capability, reason string) Request {
	return Request{
		GrantID: g.grant.ID(), RunID: g.grant.RunID(), RunLineageID: g.grant.RunLineageID(),
		ConversationID: g.grant.ConversationID(), TurnID: g.grant.TurnID(), ToolName: toolName, Path: path,
		RequiredCapabilities: append([]Capability(nil), required...), Reason: reason,
	}
}

func (g *Gate) denyRequest(request Request) bool {
	if g.onDeny != nil {
		g.onDeny(request)
	}
	return false
}

func (g *Gate) deny(toolName, path string, required []Capability, reason string) bool {
	return g.denyRequest(g.request(toolName, path, required, reason))
}
