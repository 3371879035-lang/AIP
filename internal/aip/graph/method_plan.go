package graph

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const MethodPlanVersion = "aip.method-plan/v1"

type WorkResponsibility string

const (
	WorkL2       WorkResponsibility = "L2"
	WorkL3       WorkResponsibility = "L3"
	WorkResearch WorkResponsibility = "research"
	WorkCritic   WorkResponsibility = "critic"

	// ToolRequestWebResearch is the only non-empty tool request supported by a
	// pre-write method package. It grants no shell or installation capability.
	ToolRequestWebResearch = "web-research"
)

// ErrUnsupportedReadOnlyToolRequest means a plan assigned an action to a
// read-only responsibility that its Host recipe cannot actually perform. L2
// and Critic work consumes already-published repository and Host facts; only a
// dedicated research package may request external read-only research.
var ErrUnsupportedReadOnlyToolRequest = errors.New("read-only work package requested an unavailable tool")

type WorkPackage struct {
	ID                string             `json:"id"`
	Goal              string             `json:"goal"`
	Dependencies      []string           `json:"dependencies,omitempty"`
	Responsibility    WorkResponsibility `json:"responsibility"`
	ContextRefs       []string           `json:"context_refs,omitempty"`
	ToolRequests      []string           `json:"tool_requests,omitempty"`
	WriteScopeRefs    []string           `json:"write_scope_refs,omitempty"`
	ExpectedArtifacts []string           `json:"expected_artifacts"`
	VerificationRefs  []string           `json:"verification_refs"`
	ParallelGroup     string             `json:"parallel_group,omitempty"`
}

func (p WorkPackage) ReadOnly() bool { return p.Responsibility != WorkL3 }

type MethodPlan struct {
	Version         string         `json:"version"`
	Revision        int            `json:"revision"`
	TaskHash        string         `json:"task_hash"`
	Assurance       AssuranceLevel `json:"assurance"`
	Reason          string         `json:"reason"`
	ReadOnlyRuntime bool           `json:"read_only_runtime,omitempty"`
	WorkPackages    []WorkPackage  `json:"work_packages"`
}

type MethodPlanRevision struct {
	PreviousHash string     `json:"previous_hash,omitempty"`
	Plan         MethodPlan `json:"plan"`
	Reason       string     `json:"reason"`
}

type MethodGraphPolicy struct {
	MaxPackages         int `json:"max_packages"`
	MaxDepth            int `json:"max_depth"`
	MaxParallelReadOnly int `json:"max_parallel_read_only"`
}

func DefaultMethodGraphPolicy() MethodGraphPolicy {
	return MethodGraphPolicy{MaxPackages: 12, MaxDepth: 6, MaxParallelReadOnly: 4}
}

var workPackageIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

func (p MethodPlan) Normalize() MethodPlan {
	p.Version = MethodPlanVersion
	p.TaskHash = strings.TrimSpace(p.TaskHash)
	p.Reason = strings.TrimSpace(p.Reason)
	p.WorkPackages = append([]WorkPackage(nil), p.WorkPackages...)
	for index := range p.WorkPackages {
		item := &p.WorkPackages[index]
		item.ID = strings.TrimSpace(item.ID)
		item.Goal = strings.TrimSpace(item.Goal)
		item.Dependencies = sortedTrim(item.Dependencies)
		item.ContextRefs = sortedTrim(item.ContextRefs)
		item.ToolRequests = sortedTrim(item.ToolRequests)
		item.WriteScopeRefs = sortedTrim(item.WriteScopeRefs)
		item.ExpectedArtifacts = sortedTrim(item.ExpectedArtifacts)
		item.VerificationRefs = sortedTrim(item.VerificationRefs)
		item.ParallelGroup = strings.TrimSpace(item.ParallelGroup)
	}
	p.WorkPackages = stableDependencyOrder(p.WorkPackages)
	return p
}

// stableDependencyOrder makes the canonical representation independent of the
// planner's array order without confusing lexical ID order with execution
// order. Invalid plans still receive a deterministic lexical representation;
// Validate reports their unknown dependency or cycle afterward.
func stableDependencyOrder(packages []WorkPackage) []WorkPackage {
	items := make(map[string]WorkPackage, len(packages))
	indegree := make(map[string]int, len(packages))
	dependents := make(map[string][]string, len(packages))
	for _, item := range packages {
		if _, duplicate := items[item.ID]; duplicate {
			return lexicalWorkPackageOrder(packages)
		}
		items[item.ID] = item
		indegree[item.ID] = 0
	}
	for _, item := range packages {
		for _, dependency := range item.Dependencies {
			if _, known := items[dependency]; !known {
				continue
			}
			indegree[item.ID]++
			dependents[dependency] = append(dependents[dependency], item.ID)
		}
	}
	ready := make([]string, 0, len(packages))
	for id, degree := range indegree {
		if degree == 0 {
			ready = append(ready, id)
		}
	}
	sort.Strings(ready)
	ordered := make([]WorkPackage, 0, len(packages))
	for len(ready) != 0 {
		id := ready[0]
		ready = ready[1:]
		ordered = append(ordered, items[id])
		children := append([]string(nil), dependents[id]...)
		sort.Strings(children)
		for _, child := range children {
			indegree[child]--
			if indegree[child] == 0 {
				ready = append(ready, child)
				sort.Strings(ready)
			}
		}
	}
	if len(ordered) != len(packages) {
		return lexicalWorkPackageOrder(packages)
	}
	return ordered
}

func lexicalWorkPackageOrder(packages []WorkPackage) []WorkPackage {
	ordered := append([]WorkPackage(nil), packages...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	return ordered
}

func (p MethodPlan) Hash() (string, error) {
	normalized := p.Normalize()
	return HashJSON(normalized)
}

func (p MethodPlan) Validate(policy MethodGraphPolicy) error {
	p = p.Normalize()
	if policy.MaxPackages <= 0 || policy.MaxDepth <= 0 || policy.MaxParallelReadOnly <= 0 {
		return errors.New("method graph policy limits must be positive")
	}
	if p.Version != MethodPlanVersion || p.Revision < 1 || p.TaskHash == "" || p.Reason == "" {
		return errors.New("method plan requires version, revision, task hash and reason")
	}
	if len(p.WorkPackages) > policy.MaxPackages || (!p.ReadOnlyRuntime && len(p.WorkPackages) == 0) {
		return fmt.Errorf("method plan requires 1..%d work packages unless it is a read-only runtime plan", policy.MaxPackages)
	}
	ids := make(map[string]WorkPackage, len(p.WorkPackages))
	parallel := map[string]int{}
	for _, item := range p.WorkPackages {
		if !workPackageIDPattern.MatchString(item.ID) {
			return fmt.Errorf("invalid work package id %q", item.ID)
		}
		if _, duplicate := ids[item.ID]; duplicate {
			return fmt.Errorf("duplicate work package %q", item.ID)
		}
		if item.Goal == "" || len(item.ExpectedArtifacts) == 0 {
			return fmt.Errorf("work package %q requires a goal and expected artifacts", item.ID)
		}
		switch item.Responsibility {
		case WorkL2, WorkResearch, WorkCritic:
			if len(item.WriteScopeRefs) != 0 {
				return fmt.Errorf("read-only work package %q requested write scope", item.ID)
			}
			if err := validateMethodWorkToolRequests(item); err != nil {
				return err
			}
			// Read-only discovery and review can establish an intermediate
			// evidence artifact before a frozen acceptance check exists. It must
			// still be grounded in a declared source rather than becoming an
			// untraceable free-form model call.
			if len(item.VerificationRefs) == 0 && len(item.ContextRefs) == 0 {
				return fmt.Errorf("read-only work package %q without verification refs requires context evidence", item.ID)
			}
		case WorkL3:
			if p.ReadOnlyRuntime {
				return fmt.Errorf("read-only runtime plan cannot contain L3 work package %q", item.ID)
			}
			if err := validateMethodWorkToolRequests(item); err != nil {
				return err
			}
			if len(item.WriteScopeRefs) == 0 {
				return fmt.Errorf("L3 work package %q requires frozen write-scope refs", item.ID)
			}
			if len(item.VerificationRefs) == 0 {
				return fmt.Errorf("L3 work package %q requires verification refs", item.ID)
			}
		default:
			return fmt.Errorf("work package %q has unsupported responsibility %q", item.ID, item.Responsibility)
		}
		if item.ParallelGroup != "" {
			if !item.ReadOnly() {
				return fmt.Errorf("write package %q cannot run in parallel", item.ID)
			}
			parallel[item.ParallelGroup]++
			if parallel[item.ParallelGroup] > policy.MaxParallelReadOnly {
				return fmt.Errorf("parallel group %q exceeds %d read-only packages", item.ParallelGroup, policy.MaxParallelReadOnly)
			}
		}
		ids[item.ID] = item
	}
	for _, item := range p.WorkPackages {
		for _, dependency := range item.Dependencies {
			if dependency == item.ID {
				return fmt.Errorf("work package %q depends on itself", item.ID)
			}
			if _, ok := ids[dependency]; !ok {
				return fmt.Errorf("work package %q depends on unknown package %q", item.ID, dependency)
			}
			if item.ReadOnly() && !ids[dependency].ReadOnly() {
				return fmt.Errorf("read-only work package %q cannot depend on write package %q", item.ID, dependency)
			}
		}
	}
	depth, err := methodPlanDepth(ids)
	if err != nil {
		return err
	}
	if depth > policy.MaxDepth {
		return fmt.Errorf("method plan depth %d exceeds %d", depth, policy.MaxDepth)
	}
	if err := validateSerializedWrites(p.WorkPackages, ids); err != nil {
		return err
	}
	return nil
}

func validateMethodWorkToolRequests(item WorkPackage) error {
	if len(item.ToolRequests) == 0 {
		return nil
	}
	if item.Responsibility == WorkResearch && len(item.ToolRequests) == 1 && item.ToolRequests[0] == ToolRequestWebResearch {
		return nil
	}
	return fmt.Errorf("%w: %s work package %q may request only %q when it is a research package", ErrUnsupportedReadOnlyToolRequest, item.Responsibility, item.ID, ToolRequestWebResearch)
}

func methodPlanDepth(items map[string]WorkPackage) (int, error) {
	visiting := map[string]bool{}
	done := map[string]int{}
	var visit func(string) (int, error)
	visit = func(id string) (int, error) {
		if visiting[id] {
			return 0, fmt.Errorf("method plan contains a cycle at %q", id)
		}
		if depth := done[id]; depth > 0 {
			return depth, nil
		}
		visiting[id] = true
		depth := 1
		for _, dependency := range items[id].Dependencies {
			parentDepth, err := visit(dependency)
			if err != nil {
				return 0, err
			}
			if parentDepth+1 > depth {
				depth = parentDepth + 1
			}
		}
		delete(visiting, id)
		done[id] = depth
		return depth, nil
	}
	maxDepth := 0
	for id := range items {
		depth, err := visit(id)
		if err != nil {
			return 0, err
		}
		if depth > maxDepth {
			maxDepth = depth
		}
	}
	return maxDepth, nil
}

func validateSerializedWrites(packages []WorkPackage, items map[string]WorkPackage) error {
	writers := make([]string, 0)
	for _, item := range packages {
		if item.Responsibility == WorkL3 {
			writers = append(writers, item.ID)
		}
	}
	for index := 1; index < len(writers); index++ {
		if !methodDependsOn(items, writers[index], writers[index-1], map[string]bool{}) {
			return fmt.Errorf("write package %q must depend on prior write package %q", writers[index], writers[index-1])
		}
	}
	return nil
}

func methodDependsOn(items map[string]WorkPackage, current, target string, seen map[string]bool) bool {
	if seen[current] {
		return false
	}
	seen[current] = true
	for _, dependency := range items[current].Dependencies {
		if dependency == target || methodDependsOn(items, dependency, target, seen) {
			return true
		}
	}
	return false
}

// CompileMethodPlan inserts Host-derived work nodes around the mechanical
// precheck boundary. Read-only packages run before precheck; serialized L3
// packages run afterward and feed one Host-owned candidate finalizer. L2
// supplies package semantics, never node kinds, governance edges or powers.
func CompileMethodPlan(instance GraphInstance, plan MethodPlan, readAfterID, precheckID, builderID string, policy MethodGraphPolicy) (GraphInstance, error) {
	plan = plan.Normalize()
	if err := plan.Validate(policy); err != nil {
		return GraphInstance{}, err
	}
	if instance.FrozenTaskHash == "" || plan.TaskHash != instance.FrozenTaskHash {
		return GraphInstance{}, errors.New("method plan is not bound to the frozen task")
	}
	if _, ok := templateNode(instance.Template, readAfterID); !ok {
		return GraphInstance{}, fmt.Errorf("method read lane source %q does not exist", readAfterID)
	}
	if node, ok := templateNode(instance.Template, precheckID); !ok || node.Kind != NodePrecheck {
		return GraphInstance{}, fmt.Errorf("method precheck boundary %q does not exist", precheckID)
	}
	if node, ok := templateNode(instance.Template, builderID); !ok || node.Kind != NodeBuilder {
		return GraphInstance{}, fmt.Errorf("method Builder finalizer %q does not exist", builderID)
	}
	planHash, err := plan.Hash()
	if err != nil {
		return GraphInstance{}, err
	}
	planIDs := make(map[string]string, len(plan.WorkPackages))
	nodes := make([]NodeTemplate, 0, len(plan.WorkPackages))
	for _, item := range plan.WorkPackages {
		nodeID := "work-" + item.ID
		if _, exists := templateNode(instance.Template, nodeID); exists {
			return GraphInstance{}, fmt.Errorf("method node %q already exists", nodeID)
		}
		planIDs[item.ID] = nodeID
		kind, role := methodNodeAuthority(item.Responsibility)
		forbidden := []string{"modify-task", "modify-scope", "modify-acceptance", "declare-success", "connect-governance"}
		nodes = append(nodes, NodeTemplate{
			ID: nodeID, Kind: kind, Role: role, WorkPackageID: item.ID, ParallelKey: methodParallelKey(item),
			Contract: PromptContract{Role: role, VisibleEvidence: append([]string(nil), item.ContextRefs...), AllowedTools: append([]string(nil), item.ToolRequests...), OutputSchema: "work-package-receipt", ForbiddenPowers: forbidden, StopConditions: []string{"package-complete", "evidence-insufficient", "permission-required"}},
		})
	}
	template := normalizeTemplate(instance.Template)
	builderBound := false
	for index := range template.Nodes {
		if template.Nodes[index].ID != builderID || template.Nodes[index].Kind != NodeBuilder || template.Nodes[index].WorkPackageID != "" {
			continue
		}
		template.Nodes[index].WorkPackageID = "method-plan:" + planHash
		builderBound = true
		break
	}
	if !builderBound {
		return GraphInstance{}, errors.New("method plan requires one unbound Host Builder node")
	}
	edges := make([]Edge, 0, len(template.Edges)+len(nodes)*2)
	removedReadLane := false
	removedWriteLane := false
	hasReadOnly := false
	hasWrites := false
	for _, item := range plan.WorkPackages {
		hasReadOnly = hasReadOnly || item.ReadOnly()
		hasWrites = hasWrites || !item.ReadOnly()
	}
	for _, edge := range template.Edges {
		if hasReadOnly && edge.From == readAfterID && edge.To == precheckID && !edge.Loop {
			removedReadLane = true
			continue
		}
		if hasWrites && edge.From == precheckID && edge.To == builderID && !edge.Loop {
			removedWriteLane = true
			continue
		}
		edges = append(edges, edge)
	}
	if hasReadOnly && !removedReadLane {
		return GraphInstance{}, fmt.Errorf("method read lane %q -> %q does not exist", readAfterID, precheckID)
	}
	if hasWrites && !removedWriteLane {
		return GraphInstance{}, fmt.Errorf("method write lane %q -> %q does not exist", precheckID, builderID)
	}
	readDependents := map[string]int{}
	for _, item := range plan.WorkPackages {
		if !item.ReadOnly() {
			continue
		}
		if len(item.Dependencies) == 0 {
			edges = append(edges, Edge{From: readAfterID, To: planIDs[item.ID]})
		}
		for _, dependency := range item.Dependencies {
			dependencyItem := methodWorkPackage(plan.WorkPackages, dependency)
			if dependencyItem == nil || !dependencyItem.ReadOnly() {
				continue
			}
			edges = append(edges, Edge{From: planIDs[dependency], To: planIDs[item.ID]})
			readDependents[dependency]++
		}
	}
	for _, item := range plan.WorkPackages {
		if !item.ReadOnly() {
			continue
		}
		if readDependents[item.ID] == 0 {
			edges = append(edges, Edge{From: planIDs[item.ID], To: precheckID})
		}
	}
	writeDependents := map[string]int{}
	for _, item := range plan.WorkPackages {
		if item.ReadOnly() {
			continue
		}
		hasWriteDependency := false
		for _, dependency := range item.Dependencies {
			dependencyItem := methodWorkPackage(plan.WorkPackages, dependency)
			if dependencyItem == nil || dependencyItem.ReadOnly() {
				continue
			}
			hasWriteDependency = true
			edges = append(edges, Edge{From: planIDs[dependency], To: planIDs[item.ID], Condition: "builder_succeeded"})
			writeDependents[dependency]++
		}
		if !hasWriteDependency {
			edges = append(edges, Edge{From: precheckID, To: planIDs[item.ID]})
		}
	}
	for _, item := range plan.WorkPackages {
		if item.ReadOnly() || writeDependents[item.ID] != 0 {
			continue
		}
		edges = append(edges, Edge{From: planIDs[item.ID], To: builderID, Condition: "builder_succeeded"})
	}
	template.Nodes = append(template.Nodes, nodes...)
	template.Edges = edges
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
	instance.MethodPlanHash = planHash
	for _, node := range nodes {
		instance.State[node.ID] = GraphState{Status: Pending}
	}
	if err := refreshInstanceHash(&instance); err != nil {
		return GraphInstance{}, err
	}
	return instance, nil
}

func methodWorkPackage(packages []WorkPackage, id string) *WorkPackage {
	for index := range packages {
		if packages[index].ID == id {
			return &packages[index]
		}
	}
	return nil
}

func methodNodeAuthority(responsibility WorkResponsibility) (NodeKind, Role) {
	switch responsibility {
	case WorkL3:
		return NodeBuilder, RoleBuilder
	case WorkResearch:
		return NodeResearch, RoleAligner
	case WorkCritic:
		return NodeCritic, RoleCritic
	default:
		return NodePlan, RoleAligner
	}
}

func methodParallelKey(item WorkPackage) string {
	if item.ParallelGroup == "" {
		return ""
	}
	return "method-" + item.ParallelGroup
}
