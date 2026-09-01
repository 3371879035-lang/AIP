package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/control"
	"reasonix/internal/shellparse"
)

// ReasonixMethodPlanner is the isolated L2 responsibility view of the same
// configured Reasonix model. It proposes a task-local method plan and exact
// technical scope inside an AuthorityEnvelope; the Host constructs node
// identities, edges, permissions, and all authority-bearing graph sections.
type ReasonixMethodPlanner struct {
	Options           ReasonixOptions
	ProjectPaths      []string
	ProjectCommandIDs []string
	Capabilities      aipruntime.ExecutionCapabilities
	RejectedExecution string
	AllowResearch     bool
}

var ErrMethodGraphFormat = errors.New("method-graph-format-invalid")
var ErrMethodRuntimeUnavailable = errors.New("method-runtime-unavailable")
var ErrMethodExecutionPrerequisite = errors.New("method-execution-prerequisite")

type MethodRuntimeUnavailableError struct {
	Executable string
	Command    string
}

func (e *MethodRuntimeUnavailableError) Error() string {
	return fmt.Sprintf("%s: executable %q is not available to this AIP run", ErrMethodRuntimeUnavailable, e.Executable)
}

func (e *MethodRuntimeUnavailableError) Unwrap() error { return ErrMethodRuntimeUnavailable }

type MethodGraphResult struct {
	Proposal              graph.MethodGraphProposal
	Plan                  graph.MethodPlan
	Scope                 contract.MethodScopeProposal
	Rationale             []string
	CapabilityNeed        string
	ExecutionPrerequisite string
	SessionID             string
	Transcript            string
	Degraded              bool
	DegradationReason     string
}

type methodGraphCandidate struct {
	Assurance             graph.AssuranceLevel         `json:"assurance"`
	Alternatives          []string                     `json:"alternatives"`
	Nodes                 []graph.NodeKind             `json:"nodes"`
	CapabilityNeed        string                       `json:"capability_need"`
	ExecutionPrerequisite string                       `json:"execution_prerequisite"`
	Scope                 contract.MethodScopeProposal `json:"scope"`
	WorkPackages          []graph.WorkPackage          `json:"work_packages"`
	Reason                string                       `json:"reason"`
}

// Propose receives frozen semantics, bounded project evidence, and an optional
// AuthorityEnvelope. The model may raise assurance and propose a local method
// plan and exact scope within that envelope, but may not invent governance
// nodes, broader permissions, acceptance tests, or success states.
func (p *ReasonixMethodPlanner) Propose(ctx context.Context, task graph.FrozenTask, vector graph.TaskVector, workspaceRoot string, evidencePaths []string, authority ...contract.AuthorityEnvelope) (MethodGraphResult, error) {
	if p.Options.Budget != nil {
		if err := p.Options.Budget.StartError(); err != nil {
			return MethodGraphResult{}, fmt.Errorf("AIP cannot start method graph planning: %w", err)
		}
	}
	prompt, err := methodGraphPromptWithInputs(task, vector, p.ProjectPaths, p.Capabilities, p.RejectedExecution, authority...)
	if err != nil {
		return MethodGraphResult{}, err
	}
	prompt += methodScopeCommandIDInstructions(p.ProjectCommandIDs)
	result, err := runStructuredRoleWithReceipt(ctx, structuredRoleCall[MethodGraphResult]{
		Options: p.Options, Workspace: workspaceRoot, Role: control.AIPRolePlanner,
		Label: "method-planner", RepairLabel: "method-planner-format-repair", ContractName: "Method graph",
		Prompt: prompt, ReadPaths: evidencePaths, AllowResearch: p.AllowResearch,
		Parse: func(raw string) (MethodGraphResult, error) {
			result, parseErr := parseMethodGraphCandidate(raw, vector)
			if parseErr != nil {
				return MethodGraphResult{}, parseErr
			}
			if result.ExecutionPrerequisite != "" {
				return result, nil
			}
			if scopeErr := validateMethodScopeRepresentation(result.Scope, p.ProjectPaths); scopeErr != nil {
				return MethodGraphResult{}, scopeErr
			}
			result, parseErr = normalizeMethodScopeCommandIDs(result, p.ProjectCommandIDs)
			if parseErr != nil {
				return MethodGraphResult{}, parseErr
			}
			if runtimeErr := validateMethodScopeRuntime(result.Scope, p.Capabilities); runtimeErr != nil {
				return MethodGraphResult{}, runtimeErr
			}
			return result, nil
		},
		ShouldRepair: func(err error) bool {
			return errors.Is(err, ErrMethodGraphFormat)
		},
		RepairPrompt: func(raw string, parseErr error) (string, error) {
			prompt, err := methodGraphFormatRepairPromptWithInputs(raw, parseErr, p.ProjectPaths, p.Capabilities, p.RejectedExecution)
			if err != nil {
				return "", err
			}
			return prompt + methodScopeCommandIDInstructions(p.ProjectCommandIDs), nil
		},
	})
	if err != nil {
		return MethodGraphResult{SessionID: result.SessionID, Transcript: result.Transcript}, err
	}
	return completeMethodGraphResult(bindMethodPlan(result.Value, task), result.SessionID, result.Transcript), nil
}

func methodScopeCommandIDInstructions(commandIDs []string) string {
	encoded, _ := json.Marshal(contract.NormalizeStrings(commandIDs))
	return fmt.Sprintf(`

Host-authorized existing command IDs: %s
command_ids may contain only exact values from that list. When the list is
empty, command_ids must be []. A new task-specific command is not a command ID;
put its complete static command only in verification_commands. Do not create an
alias for a verification_commands entry.`, encoded)
}

func normalizeMethodScopeCommandIDs(result MethodGraphResult, knownIDs []string) (MethodGraphResult, error) {
	known := make(map[string]struct{}, len(knownIDs))
	for _, id := range contract.NormalizeStrings(knownIDs) {
		known[id] = struct{}{}
	}
	kept := make([]string, 0, len(result.Scope.CommandIDs))
	unknown := make([]string, 0, len(result.Scope.CommandIDs))
	for _, id := range contract.NormalizeStrings(result.Scope.CommandIDs) {
		if _, ok := known[id]; ok {
			kept = append(kept, id)
			continue
		}
		unknown = append(unknown, id)
	}
	if len(unknown) == 0 {
		result.Scope.CommandIDs = kept
		return result, nil
	}
	if len(result.Scope.VerificationCommands) == 0 {
		return MethodGraphResult{}, fmt.Errorf("%w: command_ids contains unregistered values %q without a static verification_commands fallback", ErrMethodGraphFormat, strings.Join(unknown, ", "))
	}
	result.Scope.CommandIDs = kept
	message := "Host ignored unregistered command_ids accompanied by explicit static verification_commands: " + strings.Join(unknown, ", ")
	if strings.TrimSpace(result.DegradationReason) != "" {
		result.DegradationReason = strings.TrimSpace(result.DegradationReason) + "; " + message
	} else {
		result.DegradationReason = message
	}
	result.Degraded = true
	return result, nil
}

// completeMethodGraphResult retains every constrained planner field when the
// host attaches session evidence. In particular, CapabilityNeed drives an
// already-authorized read-only research node later in the graph; dropping it
// here would leave that node without the request that justified it.
func completeMethodGraphResult(result MethodGraphResult, sessionID, transcript string) MethodGraphResult {
	result.SessionID = sessionID
	result.Transcript = transcript
	return result
}

func bindMethodPlan(result MethodGraphResult, task graph.FrozenTask) MethodGraphResult {
	result.Plan.TaskHash = graph.HashTaskSemantics(task)
	result.Plan = result.Plan.Normalize()
	return result
}

func methodGraphFormatRepairPrompt(invalidOutput string, parseErr error) (string, error) {
	return methodGraphFormatRepairPromptWithProjectPaths(invalidOutput, parseErr, nil)
}

func methodGraphFormatRepairPromptWithProjectPaths(invalidOutput string, parseErr error, projectPaths []string) (string, error) {
	return methodGraphFormatRepairPromptWithInputs(invalidOutput, parseErr, projectPaths, aipruntime.ExecutionCapabilities{}, "")
}

func methodGraphFormatRepairPromptWithInputs(invalidOutput string, parseErr error, projectPaths []string, capabilities aipruntime.ExecutionCapabilities, rejectedExecution string) (string, error) {
	if strings.TrimSpace(invalidOutput) == "" {
		return "", errors.New("method graph format repair requires the invalid output")
	}
	manifest := ""
	if normalized := contract.NormalizeStrings(projectPaths); len(normalized) > 0 {
		encoded, err := json.Marshal(normalized)
		if err != nil {
			return "", err
		}
		manifest = "\nAuthorized existing project files. Choose read_paths as exact entries from this list; never use directory roots or glob patterns:\n" + string(encoded)
	}
	capabilityFacts := ""
	if strings.TrimSpace(capabilities.Version) != "" {
		encoded, err := json.Marshal(capabilities.Normalize())
		if err != nil {
			return "", err
		}
		capabilityFacts = "\nHost-observed execution capabilities. A static verification command must start with an available executable unless it uses an authorized project command ID:\n" + string(encoded)
	}
	rejection := ""
	if reason := strings.TrimSpace(rejectedExecution); reason != "" {
		rejection = "\nThe previous execution choice was rejected by the Host. Preserve the task semantics and choose a different admissible method from the capability facts; do not merely rename the unavailable command:\n" + reason
	}
	return fmt.Sprintf(`You are performing one constrained AIP method graph format repair.
Convert the invalid output below into the exact JSON contract. Preserve its
	assurance level, alternatives, requested node kinds, capability need, work
packages, scope proposal, and reason; do not add
new node kinds, graph edges, permissions, task requirements, scope, tests, or
success claims. Each verification_commands item must be one complete command
string, never one argv token. It must be one static argv command and must not
contain cd, &&, pipes, redirects, or another shell command. Every read_paths,
write_paths, and create_paths item must name
one exact file; never use a directory root or glob such as src/**. Every L3 work
package must name at least one verification_refs entry. A read-only L2,
research, or critic package may use an empty verification_refs array only when
it names at least one context_refs evidence source, and it
must not claim verification. tool_requests may be ["web-research"] only for a
responsibility="research" package; every other responsibility must emit an
empty array. It cannot request shell execution. No work package can probe a
local runtime or install a dependency. If the parse error
identifies an unavailable L2 or critic tool request, remove that request and
remove or rewire any package that existed only to run the unavailable probe;
do not add a replacement permission, command, or scope. If no available method
can preserve the frozen task, set execution_prerequisite and leave scope and
work_packages empty. Return JSON only.
{"assurance":"A0|A1|A2|A3|A4","alternatives":["string"],"nodes":["generate-alternative|meta-check"],"capability_need":"string or empty","execution_prerequisite":"one-line missing required capability or empty","scope":{"read_paths":["existing/project/file"],"write_paths":["existing/project/file"],"create_paths":["new/project/file"],"command_ids":["known-command-id"],"verification_commands":["one complete static verification command"],"reason":"string"},"work_packages":[{"id":"lowercase-id","goal":"bounded goal","dependencies":["package-id"],"responsibility":"L2|L3|research|critic","context_refs":["evidence ref"],"tool_requests":["web-research"],"write_scope_refs":["frozen-write-scope for L3 only"],"expected_artifacts":["artifact"],"verification_refs":["frozen-acceptance"],"parallel_group":"read-only group or empty"}],"reason":"string"}
Parse error: %s
%s
%s
%s
Invalid output:
%s`, parseErr.Error(), manifest, capabilityFacts, rejection, invalidOutput), nil
}

func methodGraphPrompt(task graph.FrozenTask, vector graph.TaskVector, authority ...contract.AuthorityEnvelope) (string, error) {
	return methodGraphPromptWithProjectPaths(task, vector, nil, authority...)
}

func methodGraphPromptWithProjectPaths(task graph.FrozenTask, vector graph.TaskVector, projectPaths []string, authority ...contract.AuthorityEnvelope) (string, error) {
	return methodGraphPromptWithInputs(task, vector, projectPaths, aipruntime.ExecutionCapabilities{}, "", authority...)
}

func methodGraphPromptWithInputs(task graph.FrozenTask, vector graph.TaskVector, projectPaths []string, capabilities aipruntime.ExecutionCapabilities, rejectedExecution string, authority ...contract.AuthorityEnvelope) (string, error) {
	floor, err := vector.MinimumAssurance()
	if err != nil {
		return "", err
	}
	var envelope contract.AuthorityEnvelope
	if len(authority) > 0 {
		envelope = contract.NormalizeAuthorityEnvelope(authority[0])
	}
	payload, err := contract.CanonicalJSON(struct {
		Task                    graph.FrozenTask                 `json:"frozen_task"`
		TaskVector              graph.TaskVector                 `json:"task_vector"`
		Authority               contract.AuthorityEnvelope       `json:"authority_envelope,omitempty"`
		AuthorizedExistingFiles []string                         `json:"authorized_existing_files,omitempty"`
		ExecutionCapabilities   aipruntime.ExecutionCapabilities `json:"execution_capabilities"`
		RejectedExecution       string                           `json:"rejected_execution,omitempty"`
	}{
		Task: task, TaskVector: vector, Authority: envelope,
		AuthorizedExistingFiles: contract.NormalizeStrings(projectPaths),
		ExecutionCapabilities:   capabilities.Normalize(), RejectedExecution: strings.TrimSpace(rejectedExecution),
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`You are the AIP L2 method planner.
Read the frozen task and repository evidence. Produce a task-specific method
plan with 1 to 12 bounded work packages. A work package may have responsibility
L2, L3, research, or critic. Only L3 packages may request frozen write-scope
references, and all L3 packages must be dependency-serialized. Read-only
packages in this method plan must run before L3 and may use parallel_group,
with at most four packages per group. Do not add verification, reporting, or
Critic packages after an L3 package: the outer Harness, outcome Critic, and L1
delivery lane own those post-execution responsibilities. The
dependency depth must not exceed six. You may only raise the assurance level.
You may request at most five alternatives and these optional legacy reflection
node kinds only: "generate-alternative" and "meta-check". Use web research
only when the supplied repository evidence cannot answer a current external
API, documented platform, or maintained capability question. Treat sources as
advisory rather than authority. If factual research is needed to evaluate a
possible Skill, MCP, or agent helper, state
one short capability_need. This requests read-only research only, never a
download, installation, credential, external write, or enablement.

Tool boundary: tool_requests has one narrow meaning. A research package may
use exactly ["web-research"] for read-only external documentation or source
research. L2, L3, and critic packages must use tool_requests:[] and consume
only Host-projected repository facts and evidence.
No work package can run shell commands, probe a local runtime installation,
install a dependency, or change the environment. The Host has supplied
path-free execution capability facts below and owns exact command preflight
after planning. Choose a static verification command only when its executable
is listed as available, or choose an authorized existing command ID. Do not
create a pre-write package merely to probe or change the local environment.
If rejected_execution is present, choose a materially admissible method from
the supplied facts without changing the user's goal or constraints. If no
admissible method can preserve every frozen requirement, set one short
execution_prerequisite and leave scope and work_packages empty. Never replace
a frozen requirement merely to fit the environment.

You cannot change the task, authority envelope, permissions, acceptance, test commands,
worker plan, Harness, Checker, delivery, readiness, graph IDs, or graph edges.
Do not claim that work is verified. When an authority envelope is present,
propose the exact existing read/write files, new create files, and static
verification commands needed inside those roots. Each verification_commands
array entry is one complete command string, not a separate argv token. Do not
emit cd, &&, pipes, redirects, or multiple shell commands. Select existing read paths from
authorized_existing_files and never use directory roots or glob patterns. The Host validates them; a
path outside the envelope is a hard stop, not a request for broader authority.
For a pure existing runtime or probe task that must not modify source, use a
read-only runtime scope: name one or more exact existing read_paths, leave
write_paths and create_paths empty, and include a trusted command ID or one
static verification command. Do not invent an L3 package or a file change for
such a task; the Host will run the command and can surface a human prerequisite.
For a greenfield source-test task, include at least one command that can run
before L3 creates production files once the Verifier adds one approved test
file. Do not make every acceptance command depend on a test runner that L3
must create. Prefer directly executing a named approved test file or using an
already-existing test discoverer; compile-only commands remain useful
regression evidence but are not a generated-failure oracle.
Every L3 work package must name at least one verification_refs entry. A
read-only L2, research, or critic package may return an empty verification_refs
array only when it includes at least one context_refs evidence source; such a
package produces intermediate evidence and must not claim
verification.
Return exactly one JSON object, no prose:
{"assurance":"A0|A1|A2|A3|A4","alternatives":["short advisory alternative"],"nodes":["generate-alternative|meta-check"],"capability_need":"string or empty","execution_prerequisite":"one-line missing required capability or empty","scope":{"read_paths":["existing/project/file"],"write_paths":["existing/project/file"],"create_paths":["new/project/file"],"command_ids":["known-command-id"],"verification_commands":["one complete static verification command"],"reason":"why these exact paths and commands are needed"},"work_packages":[{"id":"lowercase-id","goal":"bounded goal","dependencies":["package-id"],"responsibility":"L2|L3|research|critic","context_refs":["evidence ref"],"tool_requests":["web-research"],"write_scope_refs":["frozen-write-scope for L3 only"],"expected_artifacts":["artifact"],"verification_refs":["frozen-acceptance"],"parallel_group":"read-only group or empty"}],"reason":"evidence-based reason"}

The host-computed minimum assurance is %s. Your assurance value must be %s or
higher. This is a mechanical safety floor, not a suggestion.

Frozen task and deterministic task vector:
%s`, floor, floor, string(payload)), nil
}

func validateMethodScopeRepresentation(scope contract.MethodScopeProposal, projectPaths []string) error {
	scope = contract.NormalizeMethodScopeProposal(scope)
	if scope.Reason == "" {
		return fmt.Errorf("%w: method scope requires a reason", ErrMethodGraphFormat)
	}
	if len(scope.WritePaths)+len(scope.CreatePaths) == 0 && len(scope.ReadPaths) == 0 {
		return fmt.Errorf("%w: read-only method scope requires at least one exact read path", ErrMethodGraphFormat)
	}
	known := make(map[string]struct{}, len(projectPaths))
	for _, path := range contract.NormalizeStrings(projectPaths) {
		known[filepath.ToSlash(filepath.Clean(path))] = struct{}{}
	}
	pathGroups := []struct {
		label string
		paths []string
	}{
		{label: "read_paths", paths: scope.ReadPaths},
		{label: "write_paths", paths: scope.WritePaths},
		{label: "create_paths", paths: scope.CreatePaths},
	}
	for _, group := range pathGroups {
		for _, path := range group.paths {
			clean := filepath.ToSlash(filepath.Clean(path))
			if strings.ContainsAny(clean, "*?[") {
				return fmt.Errorf("%w: %s must name one exact file, got %q", ErrMethodGraphFormat, group.label, path)
			}
			if group.label == "read_paths" && len(known) > 0 {
				if _, ok := known[clean]; !ok {
					return fmt.Errorf("%w: read_paths must select an exact authorized existing file, got %q", ErrMethodGraphFormat, path)
				}
			}
		}
	}
	if len(scope.CommandIDs)+len(scope.VerificationCommands) == 0 {
		return fmt.Errorf("%w: method scope requires at least one verification command", ErrMethodGraphFormat)
	}
	for _, raw := range scope.VerificationCommands {
		static, err := shellparse.ParseStaticCommand(raw, shellparse.StaticCommandPolicy{})
		if err != nil || len(static.Argv) == 0 {
			return fmt.Errorf("%w: verification command must be one static argv: %q", ErrMethodGraphFormat, raw)
		}
		if strings.HasPrefix(strings.TrimSpace(static.Argv[0]), "-") {
			return fmt.Errorf("%w: verification command executable is invalid: %q", ErrMethodGraphFormat, static.Argv[0])
		}
	}
	return nil
}

func validateMethodScopeRuntime(scope contract.MethodScopeProposal, capabilities aipruntime.ExecutionCapabilities) error {
	if strings.TrimSpace(capabilities.Version) == "" {
		return nil
	}
	for _, raw := range contract.NormalizeStrings(scope.VerificationCommands) {
		executable, err := aipruntime.CommandExecutable(raw)
		if err != nil || executable == "" {
			return fmt.Errorf("%w: verification command must be one static argv: %q", ErrMethodGraphFormat, raw)
		}
		if !capabilities.SupportsExecutable(executable) {
			return &MethodRuntimeUnavailableError{Executable: executable, Command: strings.TrimSpace(raw)}
		}
	}
	return nil
}

func parseMethodGraphCandidate(raw string, vector graph.TaskVector) (MethodGraphResult, error) {
	var candidate methodGraphCandidate
	if err := json.Unmarshal([]byte(normalizeJSONObject(raw)), &candidate); err != nil {
		return MethodGraphResult{}, fmt.Errorf("%w: invalid method graph JSON: %v", ErrMethodGraphFormat, err)
	}
	if strings.TrimSpace(candidate.Reason) == "" {
		return MethodGraphResult{}, errors.New("method graph reason is required")
	}
	resolvedAssurance, err := vector.ResolveAssurance(candidate.Assurance)
	if err != nil {
		return MethodGraphResult{}, err
	}
	// Assurance is host-resolved before it enters the graph. The planner can
	// request more scrutiny, but it cannot manufacture an A4 human-review
	// requirement without the task vector's corresponding risk evidence.
	candidate.Assurance = resolvedAssurance
	alternatives := contract.NormalizeStrings(candidate.Alternatives)
	if len(alternatives) > 5 {
		return MethodGraphResult{}, errors.New("method graph alternative count exceeds 5")
	}
	executionPrerequisite := strings.TrimSpace(candidate.ExecutionPrerequisite)
	if executionPrerequisite != "" {
		if len([]rune(executionPrerequisite)) > 280 || strings.ContainsAny(executionPrerequisite, "\r\n") {
			return MethodGraphResult{}, fmt.Errorf("%w: execution prerequisite must be one line and at most 280 characters", ErrMethodGraphFormat)
		}
		scope := contract.NormalizeMethodScopeProposal(candidate.Scope)
		if len(scope.ReadPaths)+len(scope.WritePaths)+len(scope.CreatePaths)+len(scope.CommandIDs)+len(scope.VerificationCommands) != 0 || scope.Reason != "" || len(candidate.WorkPackages) != 0 || len(candidate.Nodes) != 0 || strings.TrimSpace(candidate.CapabilityNeed) != "" {
			return MethodGraphResult{}, fmt.Errorf("%w: execution prerequisite must not include a method scope, work package, reflection node, or capability research request", ErrMethodGraphFormat)
		}
		return MethodGraphResult{
			Proposal:  graph.MethodGraphProposal{Vector: vector, Assurance: candidate.Assurance, Alternatives: len(alternatives), Delta: graph.GraphDelta{RequestedBy: graph.RoleAligner, Reason: strings.TrimSpace(candidate.Reason)}},
			Plan:      graph.MethodPlan{Revision: 1, TaskHash: "host-pending", Assurance: candidate.Assurance, Reason: strings.TrimSpace(candidate.Reason)},
			Rationale: alternatives, ExecutionPrerequisite: executionPrerequisite,
		}, nil
	}
	nodes := make([]graph.NodeTemplate, 0, len(candidate.Nodes))
	seen := map[graph.NodeKind]bool{}
	for _, kind := range candidate.Nodes {
		if seen[kind] {
			continue
		}
		seen[kind] = true
		switch kind {
		case graph.NodeAlternative:
			nodes = append(nodes, graph.NodeTemplate{ID: "method-alternatives", Kind: kind, Role: graph.RoleAligner, Contract: graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "method-alternatives", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance", "declare-success"}}})
		case graph.NodeMetaCheck:
			nodes = append(nodes, graph.NodeTemplate{ID: "method-meta-check", Kind: kind, Role: graph.RoleCritic, Contract: graph.PromptContract{Role: graph.RoleCritic, OutputSchema: "method-proposal-review", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance", "declare-success"}}})
		default:
			return MethodGraphResult{}, fmt.Errorf("method graph requested unsupported node kind %q", kind)
		}
	}
	capabilityNeed := strings.TrimSpace(candidate.CapabilityNeed)
	if capabilityNeed != "" {
		if len([]rune(capabilityNeed)) > 280 || strings.ContainsAny(capabilityNeed, "\r\n") {
			return MethodGraphResult{}, errors.New("capability need must be one line and at most 280 characters")
		}
		nodes = append(nodes, graph.NodeTemplate{ID: "method-capability-research", Kind: graph.NodeResearch, Role: graph.RoleAligner, Contract: graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "capability-research-request", ForbiddenPowers: []string{"modify-task", "modify-scope", "modify-acceptance", "install-capability", "declare-success"}}})
	}
	proposal := graph.MethodGraphProposal{
		Vector: vector, Assurance: candidate.Assurance, Alternatives: len(alternatives),
		Delta: graph.GraphDelta{RequestedBy: graph.RoleAligner, Reason: strings.TrimSpace(candidate.Reason), AddNodes: nodes},
	}
	candidate.Scope = contract.NormalizeMethodScopeProposal(candidate.Scope)
	readOnlyRuntime := len(candidate.Scope.WritePaths)+len(candidate.Scope.CreatePaths) == 0 && len(candidate.Scope.ReadPaths) > 0 && len(candidate.Scope.CommandIDs)+len(candidate.Scope.VerificationCommands) > 0
	workPackages := append([]graph.WorkPackage(nil), candidate.WorkPackages...)
	if len(workPackages) == 0 && !readOnlyRuntime {
		workPackages = []graph.WorkPackage{{
			ID:                "implement",
			Goal:              "implement the frozen task",
			Responsibility:    graph.WorkL3,
			WriteScopeRefs:    []string{"frozen-write-scope"},
			ExpectedArtifacts: []string{"candidate-patch"},
			VerificationRefs:  []string{"frozen-acceptance"},
		}}
	}
	workPackages, delegated, err := delegatePostWriteHostOwnedPackages(workPackages)
	if err != nil {
		return MethodGraphResult{}, err
	}
	plan := graph.MethodPlan{
		Revision:        1,
		TaskHash:        "host-pending",
		Assurance:       candidate.Assurance,
		Reason:          strings.TrimSpace(candidate.Reason),
		ReadOnlyRuntime: readOnlyRuntime,
		WorkPackages:    workPackages,
	}.Normalize()
	if err := plan.Validate(graph.DefaultMethodGraphPolicy()); err != nil {
		if errors.Is(err, graph.ErrUnsupportedReadOnlyToolRequest) {
			return MethodGraphResult{}, fmt.Errorf("%w: invalid task method plan: %v", ErrMethodGraphFormat, err)
		}
		return MethodGraphResult{}, fmt.Errorf("invalid task method plan: %w", err)
	}
	candidate.Scope.VerificationCommands = contract.NormalizeStrings(candidate.Scope.VerificationCommands)
	result := MethodGraphResult{Proposal: proposal, Plan: plan, Scope: contract.NormalizeMethodScopeProposal(candidate.Scope), Rationale: alternatives, CapabilityNeed: capabilityNeed}
	if len(delegated) != 0 {
		result.Degraded = true
		result.DegradationReason = "Host delegated terminal post-write packages to the outer Harness, outcome Critic, and L1 delivery lane: " + strings.Join(delegated, ", ")
	}
	return result, nil
}

// delegatePostWriteHostOwnedPackages removes terminal verification, review,
// and reporting packages that request no write authority after implementation.
// The trusted outer Harness -> OutcomeCritic -> L1 lane already owns those
// activities. An interleaved write -> Host-owned activity -> write plan cannot
// be represented by the single-candidate Builder and remains a hard error.
func delegatePostWriteHostOwnedPackages(packages []graph.WorkPackage) ([]graph.WorkPackage, []string, error) {
	items := make(map[string]graph.WorkPackage, len(packages))
	for _, item := range packages {
		if _, duplicate := items[item.ID]; duplicate {
			return nil, nil, fmt.Errorf("duplicate work package %q", item.ID)
		}
		items[item.ID] = item
	}
	memo := map[string]bool{}
	visiting := map[string]bool{}
	var dependsOnWrite func(string) (bool, error)
	dependsOnWrite = func(id string) (bool, error) {
		if value, ok := memo[id]; ok {
			return value, nil
		}
		if visiting[id] {
			return false, fmt.Errorf("method plan contains a cycle at %q", id)
		}
		item, ok := items[id]
		if !ok {
			return false, nil
		}
		if len(item.WriteScopeRefs) != 0 {
			memo[id] = true
			return true, nil
		}
		visiting[id] = true
		defer delete(visiting, id)
		for _, dependency := range item.Dependencies {
			found, err := dependsOnWrite(dependency)
			if err != nil {
				return false, err
			}
			if found {
				memo[id] = true
				return true, nil
			}
		}
		memo[id] = false
		return false, nil
	}

	delegated := map[string]bool{}
	delegatedIDs := make([]string, 0)
	for _, item := range packages {
		if len(item.WriteScopeRefs) != 0 {
			continue
		}
		found, err := dependsOnWrite(item.ID)
		if err != nil {
			return nil, nil, err
		}
		if found {
			delegated[item.ID] = true
			delegatedIDs = append(delegatedIDs, item.ID)
		}
	}
	for _, item := range packages {
		if len(item.WriteScopeRefs) == 0 {
			continue
		}
		for _, dependency := range item.Dependencies {
			if delegated[dependency] {
				return nil, nil, fmt.Errorf("method plan interleaves write package %q after delegated post-write package %q", item.ID, dependency)
			}
		}
	}
	if len(delegatedIDs) == 0 {
		return packages, nil, nil
	}
	projected := make([]graph.WorkPackage, 0, len(packages)-len(delegatedIDs))
	for _, item := range packages {
		if !delegated[item.ID] {
			projected = append(projected, item)
		}
	}
	return projected, delegatedIDs, nil
}

// normalizeJSONObject accepts only a single JSON object or one explicit JSON
// fence. A short repair note may precede that one fence, but arbitrary prose
// fragments, multiple fences, and trailing text stay invalid so a model cannot
// smuggle an ambiguous authority-bearing proposal through the parser.
func normalizeJSONObject(raw string) string {
	value := strings.TrimSpace(raw)
	if strings.HasPrefix(value, "{") {
		return value
	}
	open := strings.Index(value, "```")
	if open < 0 {
		return value
	}
	newline := strings.IndexByte(value[open:], '\n')
	if newline < 0 {
		return value
	}
	newline += open
	language := strings.TrimSpace(value[open+3 : newline])
	if language != "" && !strings.EqualFold(language, "json") {
		return value
	}
	inner := value[newline+1:]
	close := strings.LastIndex(inner, "```")
	if close < 0 || strings.TrimSpace(inner[close+3:]) != "" {
		return value
	}
	content := strings.TrimSpace(inner[:close])
	if content == "" || strings.Contains(content, "```") {
		return value
	}
	return content
}
