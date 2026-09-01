package graph

import (
	"errors"
	"fmt"
	"sort"
)

var trustedKinds = map[NodeKind]bool{
	NodeInspect: true, NodeUnderstand: true, NodeGuidance: true, NodeFreezeTask: true, NodeScope: true,
	NodeMethodGraph: true,
	NodeBaseline:    true, NodeVerifier: true, NodeCritic: true, NodeFreezeAcceptance: true,
	NodePlan: true, NodePrecheck: true, NodeBuilder: true, NodeHarness: true, NodeChecker: true,
	NodeDeliver: true, NodeResearch: true, NodeAskValue: true, NodeAlternative: true,
	NodeDiagnose: true, NodeMemoryRecall: true, NodeMetaCheck: true, NodeArbitrate: true,
	NodeOutcomeCritic: true, NodeOutcomeInspect: true, NodeL1Arbitration: true, NodeL1Delivery: true,
}

var trustedRoles = map[NodeKind]Role{
	NodeInspect: RoleAligner, NodeUnderstand: RoleAligner, NodeGuidance: RoleAligner, NodeFreezeTask: RoleAligner,
	NodeScope: RoleAligner, NodeMethodGraph: RoleAligner, NodeBaseline: RoleHarness, NodeVerifier: RoleVerifier,
	NodeCritic: RoleCritic, NodeFreezeAcceptance: RoleHarness, NodePlan: RoleAligner,
	NodePrecheck: RoleHarness, NodeBuilder: RoleBuilder, NodeHarness: RoleHarness, NodeChecker: RoleChecker,
	NodeDeliver: RoleHarness, NodeResearch: RoleAligner, NodeAskValue: RoleAligner,
	NodeAlternative: RoleAligner, NodeDiagnose: RoleAligner, NodeMetaCheck: RoleCritic,
	NodeMemoryRecall: RoleAligner, NodeArbitrate: RoleAligner,
	NodeOutcomeCritic: RoleCritic, NodeOutcomeInspect: RoleHarness, NodeL1Arbitration: RoleAligner, NodeL1Delivery: RoleAligner,
}

func Compile(template GraphTemplate, task FrozenTask, execution ExecutionContract) (GraphInstance, error) {
	instance, err := Start(template, GraphSeed{})
	if err != nil {
		return GraphInstance{}, err
	}
	return Seal(instance, task, execution)
}

func Start(template GraphTemplate, seed GraphSeed) (GraphInstance, error) {
	if err := ValidateTemplate(template); err != nil {
		return GraphInstance{}, err
	}
	normalizedTemplate := normalizeTemplate(template)
	templateHash, err := HashJSON(normalizedTemplate)
	if err != nil {
		return GraphInstance{}, err
	}
	requestHash, err := HashJSON(seed)
	if err != nil {
		return GraphInstance{}, err
	}
	state := make(map[string]GraphState, len(template.Nodes))
	for _, node := range template.Nodes {
		state[node.ID] = GraphState{Status: Pending}
	}
	instance := GraphInstance{Template: normalizedTemplate, RequestHash: requestHash, TemplateHash: templateHash, State: state}
	if err := refreshInstanceHash(&instance); err != nil {
		return GraphInstance{}, err
	}
	return instance, nil
}

// FreezeTask freezes user-visible semantics before scope and acceptance work.
// It deliberately does not authorize execution.
func FreezeTask(instance GraphInstance, task FrozenTask) (GraphInstance, error) {
	if err := task.ValidateSemantics(); err != nil {
		return GraphInstance{}, fmt.Errorf("task: %w", err)
	}
	if err := ValidateTemplate(instance.Template); err != nil {
		return GraphInstance{}, err
	}
	templateHash, err := HashJSON(normalizeTemplate(instance.Template))
	if err != nil {
		return GraphInstance{}, err
	}
	if instance.TemplateHash != "" && instance.TemplateHash != templateHash {
		return GraphInstance{}, errors.New("graph template changed before task freeze")
	}
	taskSemanticHash := HashTaskSemantics(task)
	if taskSemanticHash == "" {
		return GraphInstance{}, errors.New("could not hash task semantics")
	}
	if instance.TaskFrozen && instance.TaskSemanticHash != taskSemanticHash {
		return GraphInstance{}, errors.New("task semantics changed after freeze")
	}
	instance.Template = normalizeTemplate(instance.Template)
	instance.TemplateHash = templateHash
	instance.TaskSemanticHash = taskSemanticHash
	instance.TaskHash = taskSemanticHash
	instance.FrozenTaskHash = taskSemanticHash
	instance.RevisionHash = task.RevisionHash
	instance.TaskFrozen = true
	if err := refreshInstanceHash(&instance); err != nil {
		return GraphInstance{}, err
	}
	return instance, nil
}

// FreezeAcceptance binds scope, commands, acceptance, and the graph template
// into the execution identity. Work nodes remain blocked until this succeeds.
func FreezeAcceptance(instance GraphInstance, task FrozenTask, execution ExecutionContract) (GraphInstance, error) {
	if !instance.TaskFrozen || instance.TaskSemanticHash == "" {
		return GraphInstance{}, errors.New("task must be frozen before acceptance")
	}
	if err := task.Validate(); err != nil {
		return GraphInstance{}, fmt.Errorf("task: %w", err)
	}
	if err := execution.Validate(task.Requirements); err != nil {
		return GraphInstance{}, fmt.Errorf("execution contract: %w", err)
	}
	if err := ValidateTemplate(instance.Template); err != nil {
		return GraphInstance{}, err
	}
	templateHash, err := HashJSON(normalizeTemplate(instance.Template))
	if err != nil {
		return GraphInstance{}, err
	}
	if instance.TemplateHash != templateHash {
		return GraphInstance{}, errors.New("graph template changed before acceptance freeze")
	}
	taskSemanticHash := HashTaskSemantics(task)
	if taskSemanticHash != instance.TaskSemanticHash || task.RevisionHash != instance.RevisionHash {
		return GraphInstance{}, errors.New("task semantics changed before acceptance freeze")
	}
	scopeHash := hashExecutionScope(execution)
	acceptanceHash := hashExecutionAcceptance(execution)
	executionHash, err := HashJSON(struct {
		TemplateHash     string `json:"template_hash"`
		TaskSemanticHash string `json:"task_semantic_hash"`
		RevisionHash     string `json:"revision_hash"`
		ScopeHash        string `json:"scope_hash"`
		AcceptanceHash   string `json:"acceptance_hash"`
	}{
		TemplateHash: templateHash, TaskSemanticHash: taskSemanticHash,
		RevisionHash: task.RevisionHash,
		ScopeHash:    scopeHash, AcceptanceHash: acceptanceHash,
	})
	if err != nil {
		return GraphInstance{}, err
	}
	instance.Template = normalizeTemplate(instance.Template)
	instance.TemplateHash = templateHash
	instance.TaskSemanticHash = taskSemanticHash
	instance.ScopeHash = scopeHash
	instance.AcceptanceHash = acceptanceHash
	instance.TaskHash = taskSemanticHash
	instance.FrozenTaskHash = taskSemanticHash
	instance.ExecutionHash = executionHash
	instance.RevisionHash = task.RevisionHash
	instance.TaskFrozen = true
	instance.AcceptanceFrozen = true
	instance.Sealed = true
	if err := refreshInstanceHash(&instance); err != nil {
		return GraphInstance{}, err
	}
	return instance, nil
}

// Seal is the compatibility helper used by callers that already hold a fully
// frozen task.
func Seal(instance GraphInstance, task FrozenTask, execution ExecutionContract) (GraphInstance, error) {
	var err error
	if !instance.TaskFrozen {
		instance, err = FreezeTask(instance, task)
		if err != nil {
			return GraphInstance{}, err
		}
	}
	return FreezeAcceptance(instance, task, execution)
}

// ValidateResume prevents a persisted graph from continuing after the
// frozen task or its revision changed. The caller separately validates the
// workspace baseline and acceptance snapshot.
func ValidateResume(instance GraphInstance, task FrozenTask, execution ExecutionContract) error {
	if !instance.AcceptanceFrozen || !instance.Sealed {
		return errors.New("revision-invalidated: acceptance is not frozen")
	}
	if err := task.Validate(); err != nil {
		return fmt.Errorf("task: %w", err)
	}
	if instance.TaskSemanticHash != HashTaskSemantics(task) {
		return fmt.Errorf("revision-invalidated: task semantics changed")
	}
	if err := execution.Validate(task.Requirements); err != nil {
		return fmt.Errorf("execution contract: %w", err)
	}
	if instance.ScopeHash != hashExecutionScope(execution) {
		return fmt.Errorf("revision-invalidated: scope changed")
	}
	if instance.AcceptanceHash != hashExecutionAcceptance(execution) {
		return fmt.Errorf("revision-invalidated: acceptance changed")
	}
	semanticHash := HashTaskSemantics(task)
	if instance.FrozenTaskHash != semanticHash && instance.TaskHash != semanticHash {
		return fmt.Errorf("revision-invalidated: frozen task hash changed")
	}
	if instance.RevisionHash != task.RevisionHash {
		return fmt.Errorf("revision-invalidated: revision changed")
	}
	return nil
}

func ValidateTemplate(template GraphTemplate) error {
	if template.Version == "" {
		return errors.New("graph template version is required")
	}
	if len(template.Nodes) == 0 {
		return errors.New("graph template requires nodes")
	}
	if err := template.BurstPolicy.Normalize().Validate(); err != nil {
		return fmt.Errorf("burst policy: %w", err)
	}
	nodes := make(map[string]NodeTemplate, len(template.Nodes))
	for _, node := range template.Nodes {
		if node.ID == "" {
			return errors.New("graph node id is required")
		}
		if _, exists := nodes[node.ID]; exists {
			return fmt.Errorf("duplicate graph node %q", node.ID)
		}
		if !trustedKinds[node.Kind] {
			return fmt.Errorf("node %q has untrusted kind %q", node.ID, node.Kind)
		}
		if trustedRoles[node.Kind] != node.Role {
			return fmt.Errorf("node %q role %q is not allowed for %q", node.ID, node.Role, node.Kind)
		}
		if node.Loop != nil && node.Loop.MaxIterations < 1 {
			return fmt.Errorf("node %q has invalid loop limit", node.ID)
		}
		if node.EventOnly && node.Loop == nil {
			return fmt.Errorf("event-only node %q requires a bounded loop policy", node.ID)
		}
		nodes[node.ID] = node
	}
	for _, edge := range template.Edges {
		if _, ok := nodes[edge.From]; !ok {
			return fmt.Errorf("edge references unknown source %q", edge.From)
		}
		if _, ok := nodes[edge.To]; !ok {
			return fmt.Errorf("edge references unknown target %q", edge.To)
		}
		if edge.Loop && nodes[edge.To].Loop == nil {
			return fmt.Errorf("loop edge to %q requires a loop policy", edge.To)
		}
		if nodes[edge.To].EventOnly && !edge.Loop {
			return fmt.Errorf("event-only node %q may only be activated by a bounded loop edge", edge.To)
		}
		if edge.From == edge.To && !edge.Loop {
			return fmt.Errorf("self edge %q must be bounded loop", edge.From)
		}
	}
	if err := validateCycles(nodes, template.Edges); err != nil {
		return err
	}
	return nil
}

func ApplyDelta(template GraphTemplate, delta GraphDelta) (GraphTemplate, error) {
	if delta.RequestedBy != RoleAligner && delta.RequestedBy != RoleCritic {
		return GraphTemplate{}, errors.New("only aligner or critic may propose graph deltas")
	}
	if delta.Reason == "" {
		return GraphTemplate{}, errors.New("graph delta reason is required")
	}
	for _, node := range delta.AddNodes {
		if node.EventOnly {
			return GraphTemplate{}, fmt.Errorf("delta cannot add host-owned event-only node %q", node.ID)
		}
		switch node.Kind {
		case NodeResearch, NodeAskValue, NodeAlternative, NodeDiagnose, NodeMemoryRecall, NodeMetaCheck, NodeArbitrate:
		default:
			return GraphTemplate{}, fmt.Errorf("delta cannot add authority or work node %q", node.Kind)
		}
	}
	added := make(map[string]struct{}, len(delta.AddNodes))
	for _, node := range delta.AddNodes {
		if node.ID == "" {
			return GraphTemplate{}, errors.New("delta node id is required")
		}
		added[node.ID] = struct{}{}
	}
	// A model may add a reflection step, but it may not splice that step
	// around host-owned acceptance, execution, checking, or delivery nodes.
	// Those edges are part of the trusted graph and remain under Harness
	// control.
	for _, edge := range delta.AddEdges {
		if _, fromAdded := added[edge.From]; fromAdded {
			switch edge.To {
			case "freeze-acceptance", "precheck", "builder", "harness", "checker", "deliver":
				return GraphTemplate{}, fmt.Errorf("delta cannot connect reflection node %q to host-owned node %q", edge.From, edge.To)
			}
		}
		if _, toAdded := added[edge.To]; toAdded {
			switch edge.From {
			case "freeze-acceptance", "precheck", "builder", "harness", "checker", "deliver":
				return GraphTemplate{}, fmt.Errorf("delta cannot connect host-owned node %q to reflection node %q", edge.From, edge.To)
			}
		}
	}
	copy := normalizeTemplate(template)
	copy.Nodes = append(copy.Nodes, delta.AddNodes...)
	copy.Edges = append(copy.Edges, delta.AddEdges...)
	if err := ValidateTemplate(copy); err != nil {
		return GraphTemplate{}, err
	}
	return normalizeTemplate(copy), nil
}

// ApplyMethodProposal applies the small L2-owned part of the graph after the
// user-visible task has frozen but before acceptance freezes. The caller owns
// the insertion lane: model-supplied edges are rejected so an L2 plan cannot
// route around the verifier, Harness, Checker, or delivery gate.
func ApplyMethodProposal(instance GraphInstance, proposal MethodGraphProposal, afterID, beforeID string) (GraphInstance, error) {
	return ApplyMethodProposalWithHostVector(instance, proposal, proposal.Vector, afterID, beforeID)
}

// ApplyMethodProposalWithHostVector applies a model-generated method graph
// using the TaskVector collected by the Host. The model vector remains on the
// proposal for audit, but it cannot become the authoritative assurance floor.
func ApplyMethodProposalWithHostVector(instance GraphInstance, proposal MethodGraphProposal, hostVector TaskVector, afterID, beforeID string) (GraphInstance, error) {
	if !instance.TaskFrozen || instance.AcceptanceFrozen || instance.Sealed {
		return GraphInstance{}, errors.New("method graph may only change after task freeze and before acceptance freeze")
	}
	if len(proposal.Delta.AddEdges) != 0 {
		return GraphInstance{}, errors.New("method graph proposal may not supply edges")
	}
	if err := proposal.Vector.Validate(); err != nil {
		return GraphInstance{}, err
	}
	if _, err := hostVector.ResolveAssurance(proposal.Assurance); err != nil {
		return GraphInstance{}, err
	}
	if _, ok := templateNode(instance.Template, afterID); !ok {
		return GraphInstance{}, fmt.Errorf("method graph insertion source %q does not exist", afterID)
	}
	if _, ok := templateNode(instance.Template, beforeID); !ok {
		return GraphInstance{}, fmt.Errorf("method graph insertion target %q does not exist", beforeID)
	}
	for _, node := range proposal.Delta.AddNodes {
		if node.ID == afterID || node.ID == beforeID {
			return GraphInstance{}, fmt.Errorf("method graph node id %q is reserved", node.ID)
		}
	}
	template, err := proposal.ApplyWithHostVector(instance.Template, hostVector)
	if err != nil {
		return GraphInstance{}, err
	}
	filtered := make([]Edge, 0, len(template.Edges)+len(proposal.Delta.AddNodes)+1)
	removed := false
	for _, edge := range template.Edges {
		if edge.From == afterID && edge.To == beforeID && !edge.Loop {
			removed = true
			continue
		}
		filtered = append(filtered, edge)
	}
	if !removed {
		return GraphInstance{}, fmt.Errorf("method graph insertion lane %q -> %q does not exist", afterID, beforeID)
	}
	previous := afterID
	for _, node := range proposal.Delta.AddNodes {
		filtered = append(filtered, Edge{From: previous, To: node.ID})
		previous = node.ID
	}
	filtered = append(filtered, Edge{From: previous, To: beforeID})
	template.Edges = filtered
	template = normalizeTemplate(template)
	if err := ValidateTemplate(template); err != nil {
		return GraphInstance{}, err
	}
	templateHash, err := HashJSON(template)
	if err != nil {
		return GraphInstance{}, err
	}
	instance.Template = template
	instance.TemplateHash = templateHash
	for _, node := range proposal.Delta.AddNodes {
		instance.State[node.ID] = GraphState{Status: Pending}
	}
	if err := refreshInstanceHash(&instance); err != nil {
		return GraphInstance{}, err
	}
	return instance, nil
}

func validateCycles(nodes map[string]NodeTemplate, edges []Edge) error {
	adj := make(map[string][]string)
	for _, edge := range edges {
		if !edge.Loop {
			adj[edge.From] = append(adj[edge.From], edge.To)
		}
	}
	state := make(map[string]uint8)
	var visit func(string) error
	visit = func(id string) error {
		if state[id] == 1 {
			return fmt.Errorf("unbounded graph cycle at %q", id)
		}
		if state[id] == 2 {
			return nil
		}
		state[id] = 1
		for _, next := range adj[id] {
			if err := visit(next); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	for id := range nodes {
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}

func normalizeTemplate(template GraphTemplate) GraphTemplate {
	template.Nodes = append([]NodeTemplate(nil), template.Nodes...)
	template.Edges = append([]Edge(nil), template.Edges...)
	template.BurstPolicy = template.BurstPolicy.Normalize()
	sort.Slice(template.Nodes, func(i, j int) bool { return template.Nodes[i].ID < template.Nodes[j].ID })
	sort.Slice(template.Edges, func(i, j int) bool {
		if template.Edges[i].From != template.Edges[j].From {
			return template.Edges[i].From < template.Edges[j].From
		}
		if template.Edges[i].To != template.Edges[j].To {
			return template.Edges[i].To < template.Edges[j].To
		}
		return template.Edges[i].Condition < template.Edges[j].Condition
	})
	return template
}

func refreshInstanceHash(instance *GraphInstance) error {
	copy := *instance
	copy.Hash = ""
	hash, err := HashJSON(copy)
	if err != nil {
		return err
	}
	instance.Hash = hash
	return nil
}
