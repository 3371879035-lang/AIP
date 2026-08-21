package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/control"
)

// ReasonixMethodPlanner is the L2 responsibility view of the same Reasonix
// model. It proposes only extra reflection work; the host constructs node
// identities, edges, permissions, and all authority-bearing graph sections.
type ReasonixMethodPlanner struct{ Options ReasonixOptions }

var ErrMethodGraphFormat = errors.New("method-graph-format-invalid")

type MethodGraphResult struct {
	Proposal          graph.MethodGraphProposal
	Plan              graph.MethodPlan
	Rationale         []string
	CapabilityNeed    string
	SessionID         string
	Transcript        string
	Degraded          bool
	DegradationReason string
}

type methodGraphCandidate struct {
	Assurance      graph.AssuranceLevel `json:"assurance"`
	Alternatives   []string             `json:"alternatives"`
	Nodes          []graph.NodeKind     `json:"nodes"`
	CapabilityNeed string               `json:"capability_need"`
	WorkPackages   []graph.WorkPackage  `json:"work_packages"`
	Reason         string               `json:"reason"`
}

// Propose receives frozen semantics and project evidence only. The model may
// raise assurance and request a bounded alternative/meta-check lane, but may
// not invent graph IDs, edges, permissions, scope, tests, or success states.
func (p *ReasonixMethodPlanner) Propose(ctx context.Context, task graph.FrozenTask, vector graph.TaskVector, workspaceRoot string, evidencePaths []string) (MethodGraphResult, error) {
	if p.Options.Budget != nil {
		if err := p.Options.Budget.StartError(); err != nil {
			return MethodGraphResult{}, fmt.Errorf("AIP cannot start method graph planning: %w", err)
		}
	}
	sink := &captureSink{}
	policy := alignmentPolicy(evidencePaths)
	ctrl, err := buildController(ctx, workspaceRoot, p.Options, control.AIPRoleAligner, policy, sink)
	if err != nil {
		return MethodGraphResult{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := p.Options.Budget.BeginRoleCall("method-planner", ctrl.SessionPath()); err != nil {
		return MethodGraphResult{}, err
	}
	defer func() { p.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	prompt, err := methodGraphPrompt(task, vector)
	if err != nil {
		return MethodGraphResult{}, err
	}
	if err := p.Options.runAIPReadOnlyTurn(ctx, ctrl, prompt); err != nil {
		_ = p.Options.Budget.AddMoney(sink.Money())
		return MethodGraphResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	if err := p.Options.Budget.AddMoney(sink.Money()); err != nil {
		return MethodGraphResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	result, err := parseMethodGraphCandidate(sink.LastMessage(), vector)
	if err != nil {
		if !errors.Is(err, ErrMethodGraphFormat) {
			return MethodGraphResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
		}
		repaired, repairSession, repairTranscript, repairErr := p.repairProposal(ctx, workspaceRoot, sink.LastMessage(), err, vector)
		transcript := strings.TrimSpace(sink.JSONL() + "\n" + repairTranscript)
		if repairErr != nil {
			if errors.Is(repairErr, ErrMethodGraphFormat) {
				fallback, fallbackErr := fallbackMethodGraphResult(vector, repairSession, transcript, err, repairErr)
				if fallbackErr != nil {
					return MethodGraphResult{}, fallbackErr
				}
				return bindMethodPlan(fallback, task), nil
			}
			return MethodGraphResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("method graph format repair remained invalid after %v: %w", err, repairErr)
		}
		repaired = bindMethodPlan(repaired, task)
		repaired.SessionID = repairSession
		repaired.Transcript = transcript
		return repaired, nil
	}
	return completeMethodGraphResult(bindMethodPlan(result, task), ctrl.SessionPath(), sink.JSONL()), nil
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

// fallbackMethodGraphResult is deliberately narrower than a general planner
// fallback. It is valid only after two syntactically unusable model replies.
// The host keeps its fixed graph and deterministic assurance floor, and adds
// no model-proposed nodes, capabilities, permissions, or alternatives.
func fallbackMethodGraphResult(vector graph.TaskVector, sessionID, transcript string, initialErr, repairErr error) (MethodGraphResult, error) {
	if !errors.Is(initialErr, ErrMethodGraphFormat) || !errors.Is(repairErr, ErrMethodGraphFormat) {
		return MethodGraphResult{}, fmt.Errorf("method graph fallback requires two format failures: initial=%v repair=%v", initialErr, repairErr)
	}
	floor, err := vector.MinimumAssurance()
	if err != nil {
		return MethodGraphResult{}, err
	}
	const reason = "host fixed method graph retained after two model JSON format failures"
	return MethodGraphResult{
		Proposal: graph.MethodGraphProposal{
			Vector:    vector,
			Assurance: floor,
			Delta:     graph.GraphDelta{RequestedBy: graph.RoleAligner, Reason: reason},
		},
		Plan: graph.MethodPlan{
			Revision:  1,
			TaskHash:  "host-pending",
			Assurance: floor,
			Reason:    reason,
			WorkPackages: []graph.WorkPackage{{
				ID:                "implement",
				Goal:              "implement the frozen task",
				Responsibility:    graph.WorkL3,
				WriteScopeRefs:    []string{"frozen-write-scope"},
				ExpectedArtifacts: []string{"candidate-patch"},
				VerificationRefs:  []string{"frozen-acceptance"},
			}},
		},
		SessionID:         sessionID,
		Transcript:        transcript,
		Degraded:          true,
		DegradationReason: reason,
	}, nil
}

func (p *ReasonixMethodPlanner) repairProposal(ctx context.Context, workspaceRoot, invalidOutput string, parseErr error, vector graph.TaskVector) (MethodGraphResult, string, string, error) {
	if p.Options.Budget != nil {
		if err := p.Options.Budget.StartError(); err != nil {
			return MethodGraphResult{}, "", "", fmt.Errorf("AIP cannot start method graph format repair: %w", err)
		}
	}
	sink := &captureSink{}
	policy := control.AIPPolicySpec{ReadOnly: true}
	ctrl, err := buildController(ctx, workspaceRoot, p.Options, control.AIPRoleAligner, policy, sink)
	if err != nil {
		return MethodGraphResult{}, "", "", err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := p.Options.Budget.BeginRoleCall("method-planner-format-repair", ctrl.SessionPath()); err != nil {
		return MethodGraphResult{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	defer func() { p.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	prompt := fmt.Sprintf(`You are performing one constrained AIP method graph format repair.
Convert the invalid output below into the exact JSON contract. Preserve its
	assurance level, alternatives, requested node kinds, capability need, work
packages, and reason; do not add
new node kinds, graph edges, permissions, task requirements, scope, tests, or
success claims. Return JSON only.
{"assurance":"A0|A1|A2|A3|A4","alternatives":["string"],"nodes":["generate-alternative|meta-check"],"capability_need":"string or empty","work_packages":[{"id":"lowercase-id","goal":"bounded goal","dependencies":["package-id"],"responsibility":"L2|L3|research|critic","context_refs":["evidence ref"],"tool_requests":["capability request"],"write_scope_refs":["frozen-write-scope for L3 only"],"expected_artifacts":["artifact"],"verification_refs":["frozen-acceptance"],"parallel_group":"read-only group or empty"}],"reason":"string"}
Parse error: %s
Invalid output:
%s`, parseErr.Error(), invalidOutput)
	if err := p.Options.runAIPReadOnlyTurn(ctx, ctrl, prompt); err != nil {
		_ = p.Options.Budget.AddMoney(sink.Money())
		return MethodGraphResult{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	if err := p.Options.Budget.AddMoney(sink.Money()); err != nil {
		return MethodGraphResult{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	result, err := parseMethodGraphCandidate(sink.LastMessage(), vector)
	return result, ctrl.SessionPath(), sink.JSONL(), err
}

func methodGraphPrompt(task graph.FrozenTask, vector graph.TaskVector) (string, error) {
	floor, err := vector.MinimumAssurance()
	if err != nil {
		return "", err
	}
	payload, err := contract.CanonicalJSON(struct {
		Task       graph.FrozenTask `json:"frozen_task"`
		TaskVector graph.TaskVector `json:"task_vector"`
	}{Task: task, TaskVector: vector})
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
node kinds only: "generate-alternative" and "meta-check". If factual
research is needed to evaluate a possible Skill, MCP, or agent helper, state
one short capability_need. This requests read-only research only, never a
download, installation, credential, external write, or enablement.

You cannot change the task, scope, permissions, acceptance, test commands,
worker plan, Harness, Checker, delivery, readiness, graph IDs, or graph edges.
Do not claim that work is verified. Return exactly one JSON object, no prose:
{"assurance":"A0|A1|A2|A3|A4","alternatives":["short advisory alternative"],"nodes":["generate-alternative|meta-check"],"capability_need":"string or empty","work_packages":[{"id":"lowercase-id","goal":"bounded goal","dependencies":["package-id"],"responsibility":"L2|L3|research|critic","context_refs":["evidence ref"],"tool_requests":["capability request"],"write_scope_refs":["frozen-write-scope for L3 only"],"expected_artifacts":["artifact"],"verification_refs":["frozen-acceptance"],"parallel_group":"read-only group or empty"}],"reason":"evidence-based reason"}

The host-computed minimum assurance is %s. Your assurance value must be %s or
higher. This is a mechanical safety floor, not a suggestion.

Frozen task and deterministic task vector:
%s`, floor, floor, string(payload)), nil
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
	workPackages := append([]graph.WorkPackage(nil), candidate.WorkPackages...)
	if len(workPackages) == 0 {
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
		Revision:     1,
		TaskHash:     "host-pending",
		Assurance:    candidate.Assurance,
		Reason:       strings.TrimSpace(candidate.Reason),
		WorkPackages: workPackages,
	}.Normalize()
	if err := plan.Validate(graph.DefaultMethodGraphPolicy()); err != nil {
		return MethodGraphResult{}, fmt.Errorf("invalid task method plan: %w", err)
	}
	result := MethodGraphResult{Proposal: proposal, Plan: plan, Rationale: alternatives, CapabilityNeed: capabilityNeed}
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

// normalizeJSONObject accepts only a single JSON object or a single fenced
// JSON object. It does not search arbitrary prose for a JSON fragment, which
// would turn an explanation into an ambiguous authority-bearing proposal.
func normalizeJSONObject(raw string) string {
	value := strings.TrimSpace(raw)
	if !strings.HasPrefix(value, "```") {
		return value
	}
	newline := strings.IndexByte(value, '\n')
	if newline < 0 {
		return value
	}
	inner := strings.TrimSpace(value[newline+1:])
	if !strings.HasSuffix(inner, "```") {
		return value
	}
	return strings.TrimSpace(strings.TrimSuffix(inner, "```"))
}
