// Package graph contains the small, host-owned execution graph used by AIP.
// It describes orchestration and evidence flow; it is not a second agent or
// programming language.
package graph

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type Role string

const (
	RoleAligner  Role = "aligner"
	RoleVerifier Role = "verifier"
	RoleBuilder  Role = "builder"
	RoleChecker  Role = "checker"
	RoleCritic   Role = "critic"
	RoleHarness  Role = "harness"
)

type NodeKind string

const (
	NodeInspect    NodeKind = "inspect"
	NodeUnderstand NodeKind = "understand"
	NodeGuidance   NodeKind = "guidance"
	NodeFreezeTask NodeKind = "freeze-task"
	NodeScope      NodeKind = "scope"
	// NodeMethodGraph is the L2 planning gate. It may only shape the bounded
	// reflection lane before acceptance is frozen; it never owns task, scope,
	// verification, execution, or delivery authority.
	NodeMethodGraph      NodeKind = "method-graph"
	NodeBaseline         NodeKind = "baseline"
	NodeVerifier         NodeKind = "verifier"
	NodeCritic           NodeKind = "critic"
	NodeFreezeAcceptance NodeKind = "freeze-acceptance"
	NodePlan             NodeKind = "plan"
	NodePrecheck         NodeKind = "precheck"
	NodeBuilder          NodeKind = "builder"
	NodeHarness          NodeKind = "harness"
	NodeChecker          NodeKind = "checker"
	NodeDeliver          NodeKind = "deliver"
	NodeResearch         NodeKind = "research"
	NodeAskValue         NodeKind = "ask-value-question"
	NodeAlternative      NodeKind = "generate-alternative"
	NodeDiagnose         NodeKind = "diagnose-failure"
	NodeMemoryRecall     NodeKind = "memory-recall"
	NodeMetaCheck        NodeKind = "meta-check"
	NodeArbitrate        NodeKind = "arbitrate"
	NodeOutcomeCritic    NodeKind = "outcome-critic"
	NodeOutcomeInspect   NodeKind = "outcome-inspect"
	NodeL1Arbitration    NodeKind = "l1-arbitration"
	NodeL1Delivery       NodeKind = "l1-delivery-report"
)

type NodeStatus string

const (
	Pending NodeStatus = "pending"
	Running NodeStatus = "running"
	Passed  NodeStatus = "passed"
	Failed  NodeStatus = "failed"
	Blocked NodeStatus = "blocked"
	Skipped NodeStatus = "skipped"
)

type UserProfile string

const (
	Concise      UserProfile = "concise"
	Guided       UserProfile = "guided"
	Foundational UserProfile = "foundational"
)

type FrozenTask struct {
	TaskID             string     `json:"task_id"`
	Goal               string     `json:"goal"`
	ObservableOutcomes []string   `json:"observable_outcomes"`
	Requirements       []string   `json:"requirements"`
	NonGoals           []string   `json:"non_goals"`
	Decisions          []Decision `json:"decisions"`
	RevisionHash       string     `json:"revision_hash"`
}

// ExecutionContract freezes Host-approved implementation authority after the
// user-visible task semantics are stable. It is intentionally separate from
// FrozenTask: paths, commands, and acceptance are HOW, not user intent.
type ExecutionContract struct {
	ReadPaths   []string         `json:"read_paths"`
	WritePaths  []string         `json:"write_paths"`
	CreatePaths []string         `json:"create_paths"`
	Commands    []string         `json:"commands"`
	Acceptance  []AcceptanceItem `json:"acceptance"`
}

type Decision struct {
	Question     string   `json:"question"`
	Choice       string   `json:"choice"`
	Alternatives []string `json:"alternatives"`
	Reason       string   `json:"reason"`
	Consequences []string `json:"consequences"`
	Costs        []string `json:"costs"`
	Risks        []string `json:"risks"`
	Reversible   bool     `json:"reversible"`
	EvidenceIDs  []string `json:"evidence_ids"`
}

type AcceptanceItem struct {
	ID          string   `json:"id"`
	Requirement string   `json:"requirement"`
	Kind        string   `json:"kind"`
	Command     string   `json:"command,omitempty"`
	Expected    string   `json:"expected"`
	EvidenceIDs []string `json:"evidence_ids"`
}

type PromptContract struct {
	Role              Role     `json:"role"`
	VisibleEvidence   []string `json:"visible_evidence"`
	AllowedTools      []string `json:"allowed_tools"`
	ForbiddenPowers   []string `json:"forbidden_powers"`
	OutputSchema      string   `json:"output_schema"`
	StopConditions    []string `json:"stop_conditions"`
	HiddenEvidenceIDs []string `json:"hidden_evidence_ids,omitempty"`
}

type NodeTemplate struct {
	ID          string         `json:"id"`
	Kind        NodeKind       `json:"kind"`
	Role        Role           `json:"role"`
	Contract    PromptContract `json:"contract"`
	Loop        *LoopPolicy    `json:"loop,omitempty"`
	ParallelKey string         `json:"parallel_key,omitempty"`
	// WorkPackageID binds a Host-compiled method node to the immutable L2
	// package that justified it. Empty means the node belongs to governance.
	WorkPackageID string `json:"work_package_id,omitempty"`
	// EventOnly nodes remain dormant until a bounded loop edge explicitly
	// activates them. They are never implicit graph roots.
	EventOnly bool `json:"event_only,omitempty"`
}

type Edge struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Condition string `json:"condition,omitempty"`
	JoinKey   string `json:"join_key,omitempty"`
	Loop      bool   `json:"loop,omitempty"`
}

type LoopPolicy struct {
	MaxIterations int `json:"max_iterations"`
}

type GraphTemplate struct {
	Version     string         `json:"version"`
	Nodes       []NodeTemplate `json:"nodes"`
	Edges       []Edge         `json:"edges"`
	BurstPolicy BurstPolicy    `json:"burst_policy"`
}

type GraphInstance struct {
	Template         GraphTemplate         `json:"template"`
	RequestHash      string                `json:"request_hash,omitempty"`
	TaskHash         string                `json:"task_hash"` // compatibility alias for FrozenTaskHash
	TemplateHash     string                `json:"template_hash"`
	TaskSemanticHash string                `json:"task_semantic_hash,omitempty"`
	ScopeHash        string                `json:"scope_hash,omitempty"`
	AcceptanceHash   string                `json:"acceptance_hash,omitempty"`
	FrozenTaskHash   string                `json:"frozen_task_hash"`
	ExecutionHash    string                `json:"execution_hash"`
	MethodPlanHash   string                `json:"method_plan_hash,omitempty"`
	RevisionHash     string                `json:"revision_hash,omitempty"`
	TaskFrozen       bool                  `json:"task_frozen"`
	AcceptanceFrozen bool                  `json:"acceptance_frozen"`
	Sealed           bool                  `json:"sealed"` // compatibility alias for AcceptanceFrozen
	State            map[string]GraphState `json:"state"`
	Hash             string                `json:"hash"`
}

type GraphSeed struct {
	Request           string `json:"request"`
	WorkspaceRoot     string `json:"workspace_root"`
	ParentSessionID   string `json:"parent_session_id,omitempty"`
	Route             string `json:"route"`
	WorkspaceSnapshot string `json:"workspace_snapshot,omitempty"`
}

type GraphState struct {
	Status     NodeStatus        `json:"status"`
	Iterations int               `json:"iterations"`
	Reason     string            `json:"reason,omitempty"`
	Signals    map[string]string `json:"signals,omitempty"`
}

type GraphDelta struct {
	AddNodes    []NodeTemplate `json:"add_nodes,omitempty"`
	AddEdges    []Edge         `json:"add_edges,omitempty"`
	Reason      string         `json:"reason"`
	RequestedBy Role           `json:"requested_by"`
}

type NodeReceipt struct {
	NodeID      string            `json:"node_id"`
	Role        Role              `json:"role"`
	Status      NodeStatus        `json:"status"`
	InputHash   string            `json:"input_hash"`
	PromptHash  string            `json:"prompt_hash"`
	Model       string            `json:"model,omitempty"`
	OutputHash  string            `json:"output_hash,omitempty"`
	Cost        string            `json:"cost,omitempty"`
	LatencyMS   int64             `json:"latency_ms,omitempty"`
	Artifacts   []string          `json:"artifacts,omitempty"`
	EvidenceIDs []string          `json:"evidence_ids,omitempty"`
	StopReason  string            `json:"stop_reason,omitempty"`
	Signals     map[string]string `json:"signals,omitempty"`
}

func HashJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

func HashJSONOrEmpty(v any) string {
	h, err := HashJSON(v)
	if err != nil {
		return ""
	}
	return h
}

func (t FrozenTask) Normalize() FrozenTask {
	t.TaskID = strings.TrimSpace(t.TaskID)
	t.Goal = strings.TrimSpace(t.Goal)
	t.ObservableOutcomes = sortedTrim(t.ObservableOutcomes)
	t.Requirements = sortedTrim(t.Requirements)
	t.NonGoals = sortedTrim(t.NonGoals)
	sort.Slice(t.Decisions, func(i, j int) bool { return t.Decisions[i].Question < t.Decisions[j].Question })
	return t
}

func (c ExecutionContract) Normalize() ExecutionContract {
	c.ReadPaths = sortedTrim(c.ReadPaths)
	c.WritePaths = sortedTrim(c.WritePaths)
	c.CreatePaths = sortedTrim(c.CreatePaths)
	c.Commands = sortedTrim(c.Commands)
	sort.Slice(c.Acceptance, func(i, j int) bool { return c.Acceptance[i].ID < c.Acceptance[j].ID })
	return c
}

func (t FrozenTask) Hash() (string, error) {
	n := t.Normalize()
	return HashJSON(n)
}

// HashTaskSemantics is the identity frozen before scope discovery and
// verification. It deliberately excludes task IDs, revision IDs, model
// explanations, evidence descriptions, and offered alternatives: those are
// audit material, not the user-visible meaning of the task. Scope and
// acceptance are also excluded so the graph can distinguish a changed user
// task from a changed execution contract.
func HashTaskSemantics(t FrozenTask) string {
	n := t.Normalize()
	type semanticDecision struct {
		Question string `json:"question"`
		Choice   string `json:"choice"`
	}
	decisions := make([]semanticDecision, 0, len(n.Decisions))
	for _, decision := range n.Decisions {
		decisions = append(decisions, semanticDecision{
			Question: strings.TrimSpace(decision.Question),
			Choice:   strings.TrimSpace(decision.Choice),
		})
	}
	return HashJSONOrEmpty(struct {
		Goal               string             `json:"goal"`
		ObservableOutcomes []string           `json:"observable_outcomes"`
		Requirements       []string           `json:"requirements"`
		NonGoals           []string           `json:"non_goals"`
		Decisions          []semanticDecision `json:"decisions"`
	}{
		Goal: n.Goal, ObservableOutcomes: n.ObservableOutcomes,
		Requirements: n.Requirements, NonGoals: n.NonGoals, Decisions: decisions,
	})
}

func hashExecutionScope(contract ExecutionContract) string {
	n := contract.Normalize()
	return HashJSONOrEmpty(struct {
		ReadPaths   []string `json:"read_paths"`
		WritePaths  []string `json:"write_paths"`
		CreatePaths []string `json:"create_paths"`
		Commands    []string `json:"commands"`
	}{ReadPaths: n.ReadPaths, WritePaths: n.WritePaths, CreatePaths: n.CreatePaths, Commands: n.Commands})
}

func hashExecutionAcceptance(contract ExecutionContract) string {
	n := contract.Normalize()
	return HashJSONOrEmpty(n.Acceptance)
}

func (t FrozenTask) ValidateSemantics() error {
	if strings.TrimSpace(t.Goal) == "" {
		return errors.New("frozen task goal is required")
	}
	if len(t.Requirements) == 0 {
		return errors.New("frozen task requires at least one requirement")
	}
	return nil
}

func (t FrozenTask) Validate() error {
	return t.ValidateSemantics()
}

func (c ExecutionContract) Validate(requirements []string) error {
	c = c.Normalize()
	seen := map[string]bool{}
	for _, a := range c.Acceptance {
		if strings.TrimSpace(a.ID) == "" || strings.TrimSpace(a.Requirement) == "" {
			return errors.New("acceptance item requires id and requirement")
		}
		if seen[a.ID] {
			return fmt.Errorf("duplicate acceptance item %q", a.ID)
		}
		seen[a.ID] = true
	}
	for _, req := range sortedTrim(requirements) {
		matched := false
		for _, a := range c.Acceptance {
			if a.Requirement == req {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("requirement %q has no acceptance item", req)
		}
	}
	return nil
}

func sortedTrim(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}
