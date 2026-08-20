package graph

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// BurstRole is a temporary responsibility activated inside the host-owned
// graph. It is deliberately separate from Role: L1/L2/L3 describe how the
// same configured model is constrained, while Role remains the authority
// class of a graph node.
type BurstRole string

const (
	BurstL1       BurstRole = "l1"
	BurstL2       BurstRole = "l2"
	BurstL3       BurstRole = "l3"
	BurstVerifier BurstRole = "verifier"
	BurstCritic   BurstRole = "critic"
	BurstResearch BurstRole = "research"
	BurstHarness  BurstRole = "harness"
	BurstChecker  BurstRole = "checker"
)

type ActivationReason string

const (
	ActivationTaskClassified  ActivationReason = "task-classified"
	ActivationUserRequested   ActivationReason = "user-requested"
	ActivationHarnessFailure  ActivationReason = "harness-failure"
	ActivationCheckerFailure  ActivationReason = "checker-failure"
	ActivationCapabilityGap   ActivationReason = "capability-gap"
	ActivationRevisionChanged ActivationReason = "revision-changed"
	ActivationDelivery        ActivationReason = "delivery"
)

// ActivationEvent is the evidence-backed reason the Host considered a
// temporary collaboration burst. It cannot add graph edges or authority.
type ActivationEvent struct {
	ID           string           `json:"id"`
	Reason       ActivationReason `json:"reason"`
	EvidenceIDs  []string         `json:"evidence_ids"`
	TaskHash     string           `json:"task_hash"`
	RevisionHash string           `json:"revision_hash"`
	Attempt      int              `json:"attempt"`
	Assurance    AssuranceLevel   `json:"assurance"`
}

func (e ActivationEvent) Validate() error {
	if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.TaskHash) == "" || strings.TrimSpace(e.RevisionHash) == "" {
		return errors.New("activation event requires id, task hash and revision hash")
	}
	if e.Attempt < 0 || assuranceRank(e.Assurance) < 0 {
		return errors.New("activation event requires a non-negative attempt and valid assurance")
	}
	switch e.Reason {
	case ActivationTaskClassified, ActivationUserRequested, ActivationHarnessFailure, ActivationCheckerFailure, ActivationCapabilityGap, ActivationRevisionChanged, ActivationDelivery:
	default:
		return fmt.Errorf("unknown activation reason %q", e.Reason)
	}
	return nil
}

// RoleActivationRequest is only a request to raise collaboration depth. The
// Host resolves it against BurstPolicy; a model cannot remove required roles,
// change a PromptContract, or connect a new graph edge.
type RoleActivationRequest struct {
	RequestedBy Responsibility `json:"requested_by"`
	Roles       []BurstRole    `json:"roles"`
	Reason      string         `json:"reason"`
	EvidenceIDs []string       `json:"evidence_ids"`
}

func (r RoleActivationRequest) Validate() error {
	if r.RequestedBy != ResponsibilityL1 && r.RequestedBy != ResponsibilityL2 && r.RequestedBy != ResponsibilityL3 {
		return errors.New("role activation request requires L1, L2 or L3")
	}
	if strings.TrimSpace(r.Reason) == "" || len(r.Roles) == 0 {
		return errors.New("role activation request requires a reason and at least one role")
	}
	seen := map[BurstRole]bool{}
	for _, role := range r.Roles {
		if !validBurstRole(role) || seen[role] {
			return fmt.Errorf("invalid or duplicate burst role %q", role)
		}
		seen[role] = true
	}
	return nil
}

// RoleRecipe is host policy for one responsibility in a CollaborationBurst.
// It names the context banks that may be arbitrated, but never includes a
// transcript or a hidden-test source path.
type RoleRecipe struct {
	Role         BurstRole      `json:"role"`
	Contract     PromptContract `json:"contract"`
	VisibleBanks []ContextBank  `json:"visible_banks"`
	AllowedTools []string       `json:"allowed_tools,omitempty"`
	MaxCalls     int            `json:"max_calls"`
}

func (r RoleRecipe) Validate() error {
	if !validBurstRole(r.Role) || r.MaxCalls < 1 {
		return errors.New("role recipe requires a valid role and positive call limit")
	}
	if r.Contract.Role == "" || r.Contract.OutputSchema == "" {
		return errors.New("role recipe requires a host prompt contract")
	}
	if len(r.VisibleBanks) == 0 {
		return errors.New("role recipe requires visible memory banks")
	}
	for _, bank := range r.VisibleBanks {
		if !validContextBank(bank) {
			return fmt.Errorf("role recipe has invalid context bank %q", bank)
		}
	}
	return nil
}

// BurstPolicy is part of GraphTemplate and therefore part of TemplateHash.
// It is a stable outer boundary: individual bursts can only select from its
// already-approved recipes.
type BurstPolicy struct {
	AllowedRoles []BurstRole `json:"allowed_roles"`
	MaxCalls     int         `json:"max_calls"`
	ExpiryNodes  []string    `json:"expiry_nodes"`
}

func DefaultBurstPolicy() BurstPolicy {
	return BurstPolicy{
		AllowedRoles: []BurstRole{BurstL1, BurstL2, BurstL3, BurstVerifier, BurstCritic, BurstResearch, BurstHarness, BurstChecker},
		MaxCalls:     8,
		ExpiryNodes:  []string{"freeze-acceptance", "builder", "harness", "checker", "deliver"},
	}
}

func (p BurstPolicy) Normalize() BurstPolicy {
	if len(p.AllowedRoles) == 0 {
		p = DefaultBurstPolicy()
	}
	p.AllowedRoles = normalizeBurstRoles(p.AllowedRoles)
	p.ExpiryNodes = normalizeStrings(p.ExpiryNodes)
	if p.MaxCalls == 0 {
		p.MaxCalls = DefaultBurstPolicy().MaxCalls
	}
	return p
}

func (p BurstPolicy) Validate() error {
	p = p.Normalize()
	if p.MaxCalls < 1 || p.MaxCalls > 32 || len(p.AllowedRoles) == 0 || len(p.ExpiryNodes) == 0 {
		return errors.New("burst policy requires bounded roles, calls and expiry nodes")
	}
	for _, role := range p.AllowedRoles {
		if !validBurstRole(role) {
			return fmt.Errorf("burst policy has invalid role %q", role)
		}
	}
	return nil
}

// CollaborationBurst represents one short-lived collaboration window. Its
// recipes are derived by the Host and expire at a fixed graph boundary.
type CollaborationBurst struct {
	ID               string          `json:"id"`
	Event            ActivationEvent `json:"event"`
	TemplateHash     string          `json:"template_hash"`
	JoinKey          string          `json:"join_key"`
	ExpiresAfterNode string          `json:"expires_after_node"`
	Recipes          []RoleRecipe    `json:"recipes"`
	MaxCalls         int             `json:"max_calls"`
}

func (b CollaborationBurst) Normalize() CollaborationBurst {
	b.ID = strings.TrimSpace(b.ID)
	b.TemplateHash = strings.TrimSpace(b.TemplateHash)
	b.JoinKey = strings.TrimSpace(b.JoinKey)
	b.ExpiresAfterNode = strings.TrimSpace(b.ExpiresAfterNode)
	b.Recipes = append([]RoleRecipe(nil), b.Recipes...)
	for index := range b.Recipes {
		b.Recipes[index].VisibleBanks = append([]ContextBank(nil), b.Recipes[index].VisibleBanks...)
		sort.Slice(b.Recipes[index].VisibleBanks, func(i, j int) bool { return b.Recipes[index].VisibleBanks[i] < b.Recipes[index].VisibleBanks[j] })
	}
	sort.Slice(b.Recipes, func(i, j int) bool { return b.Recipes[i].Role < b.Recipes[j].Role })
	return b
}

func (b CollaborationBurst) Validate(policy BurstPolicy) error {
	if err := b.Event.Validate(); err != nil {
		return err
	}
	b = b.Normalize()
	policy = policy.Normalize()
	if strings.TrimSpace(b.ID) == "" || strings.TrimSpace(b.TemplateHash) == "" || strings.TrimSpace(b.JoinKey) == "" || strings.TrimSpace(b.ExpiresAfterNode) == "" {
		return errors.New("collaboration burst requires id, template hash, join key and expiry node")
	}
	if b.MaxCalls < 1 || b.MaxCalls > policy.MaxCalls || !containsString(policy.ExpiryNodes, b.ExpiresAfterNode) {
		return errors.New("collaboration burst exceeds host policy")
	}
	seen := map[BurstRole]bool{}
	for _, recipe := range b.Recipes {
		if err := recipe.Validate(); err != nil {
			return err
		}
		if !containsBurstRole(policy.AllowedRoles, recipe.Role) || seen[recipe.Role] {
			return fmt.Errorf("collaboration burst role %q is not permitted", recipe.Role)
		}
		seen[recipe.Role] = true
	}
	return nil
}

// BurstPacket is the only role-to-role payload AIP may publish. It carries
// frozen references and evidence, not a role's raw chat transcript.
type BurstPacket struct {
	BurstID          string   `json:"burst_id"`
	TaskHash         string   `json:"task_hash"`
	RevisionHash     string   `json:"revision_hash"`
	Attempt          int      `json:"attempt"`
	Question         string   `json:"question"`
	Facts            []string `json:"facts"`
	Constraints      []string `json:"constraints"`
	EvidenceIDs      []string `json:"evidence_ids"`
	ExpiresAfterNode string   `json:"expires_after_node"`
}

func (p BurstPacket) Validate() error {
	if strings.TrimSpace(p.BurstID) == "" || strings.TrimSpace(p.TaskHash) == "" || strings.TrimSpace(p.RevisionHash) == "" || strings.TrimSpace(p.Question) == "" || p.Attempt < 0 {
		return errors.New("burst packet requires identity, question and non-negative attempt")
	}
	for _, value := range append(append([]string{}, p.Facts...), p.Constraints...) {
		if strings.Contains(strings.ToLower(value), "transcript") || strings.Contains(strings.ToLower(value), "hidden overlay") {
			return errors.New("burst packet may not carry private transcript or hidden overlay content")
		}
	}
	return nil
}

// BurstReceipt demonstrates that a temporary role had its own session and
// context view. It is evidence of an invocation boundary, never a transcript.
type BurstReceipt struct {
	BurstID         string    `json:"burst_id"`
	Role            BurstRole `json:"role"`
	ModelIdentity   string    `json:"model_identity"`
	SessionID       string    `json:"session_id"`
	ContextViewHash string    `json:"context_view_hash"`
	OutputHash      string    `json:"output_hash,omitempty"`
	Cost            string    `json:"cost,omitempty"`
	LatencyMS       int64     `json:"latency_ms,omitempty"`
	ExpiredAtNode   string    `json:"expired_at_node"`
}

func (r BurstReceipt) Validate() error {
	if strings.TrimSpace(r.BurstID) == "" || !validBurstRole(r.Role) || strings.TrimSpace(r.ModelIdentity) == "" || strings.TrimSpace(r.SessionID) == "" || strings.TrimSpace(r.ContextViewHash) == "" || strings.TrimSpace(r.ExpiredAtNode) == "" {
		return errors.New("burst receipt requires burst, role, model, session, context hash and expiry")
	}
	return nil
}

// BuildCollaborationBurst applies the stable policy to one event. A request
// can add only approved roles; it can never reduce an Assurance minimum.
func BuildCollaborationBurst(policy BurstPolicy, templateHash string, event ActivationEvent, request *RoleActivationRequest) (CollaborationBurst, error) {
	if err := event.Validate(); err != nil {
		return CollaborationBurst{}, err
	}
	policy = policy.Normalize()
	if err := policy.Validate(); err != nil {
		return CollaborationBurst{}, err
	}
	roles := defaultBurstRoles(event)
	if request != nil {
		if err := request.Validate(); err != nil {
			return CollaborationBurst{}, err
		}
		for _, role := range request.Roles {
			if !containsBurstRole(policy.AllowedRoles, role) {
				return CollaborationBurst{}, fmt.Errorf("requested burst role %q is not allowed", role)
			}
			roles = appendUniqueBurstRole(roles, role)
		}
	}
	recipes := make([]RoleRecipe, 0, len(roles))
	for _, role := range roles {
		recipes = append(recipes, defaultRoleRecipe(role))
	}
	expiry := "deliver"
	if !containsString(policy.ExpiryNodes, expiry) {
		expiry = policy.ExpiryNodes[0]
	}
	if event.Reason == ActivationHarnessFailure || event.Reason == ActivationCheckerFailure || event.Reason == ActivationCapabilityGap {
		expiry = "checker"
	}
	burst := CollaborationBurst{
		ID:               "burst-" + event.ID,
		Event:            event,
		TemplateHash:     strings.TrimSpace(templateHash),
		JoinKey:          "burst-" + event.ID,
		ExpiresAfterNode: expiry,
		Recipes:          recipes,
		MaxCalls:         min(policy.MaxCalls, len(recipes)),
	}
	if err := burst.Validate(policy); err != nil {
		return CollaborationBurst{}, err
	}
	return burst.Normalize(), nil
}

func defaultBurstRoles(event ActivationEvent) []BurstRole {
	roles := []BurstRole{BurstL1, BurstL3, BurstHarness}
	switch event.Assurance {
	case AssuranceA1:
		roles = append(roles, BurstVerifier, BurstChecker)
	case AssuranceA2:
		roles = append(roles, BurstVerifier, BurstChecker, BurstL2)
	case AssuranceA3, AssuranceA4:
		roles = append(roles, BurstVerifier, BurstChecker, BurstL2, BurstCritic, BurstResearch)
	}
	// A failed mechanical check is itself an activation event. Even an A0
	// task must gain an independent L2/Critic recovery view before the L1
	// chooses whether another Builder attempt is justified. This changes only
	// temporary responsibility availability; it never changes graph edges.
	switch event.Reason {
	case ActivationHarnessFailure, ActivationCheckerFailure:
		roles = append(roles, BurstL1, BurstL2, BurstCritic)
	case ActivationCapabilityGap:
		roles = append(roles, BurstL1, BurstL2, BurstCritic, BurstResearch)
	}
	return normalizeBurstRoles(roles)
}

func defaultRoleRecipe(role BurstRole) RoleRecipe {
	contract := PromptContract{OutputSchema: string(role) + "-burst-packet", ForbiddenPowers: []string{"modify-frozen-task", "modify-scope", "declare-success", "read-private-transcript", "read-hidden-overlay"}}
	recipe := RoleRecipe{Role: role, MaxCalls: 1}
	switch role {
	case BurstL1:
		contract.Role = RoleAligner
		recipe.VisibleBanks = []ContextBank{ContextGoal, ContextTaskState, ContextConstraint, ContextMethod, ContextEpisodic, ContextPreference}
	case BurstL2:
		contract.Role = RoleAligner
		recipe.VisibleBanks = []ContextBank{ContextGoal, ContextTaskState, ContextConstraint, ContextMethod, ContextEpisodic, ContextReference}
	case BurstL3:
		contract.Role = RoleBuilder
		contract.AllowedTools = []string{"read_file", "edit_file", "multi_edit", "write_file"}
		recipe.AllowedTools = append([]string(nil), contract.AllowedTools...)
		recipe.VisibleBanks = []ContextBank{ContextGoal, ContextTaskState, ContextConstraint, ContextMethod, ContextEpisodic}
	case BurstVerifier:
		contract.Role = RoleVerifier
		recipe.VisibleBanks = []ContextBank{ContextGoal, ContextConstraint, ContextReference}
	case BurstCritic:
		contract.Role = RoleCritic
		recipe.VisibleBanks = []ContextBank{ContextGoal, ContextTaskState, ContextConstraint, ContextMethod, ContextEpisodic}
	case BurstResearch:
		contract.Role = RoleAligner
		contract.AllowedTools = []string{"web_search", "read_file"}
		recipe.AllowedTools = append([]string(nil), contract.AllowedTools...)
		recipe.VisibleBanks = []ContextBank{ContextGoal, ContextConstraint, ContextReference}
	case BurstHarness:
		contract.Role = RoleHarness
		recipe.VisibleBanks = []ContextBank{ContextGoal, ContextTaskState, ContextConstraint}
	case BurstChecker:
		contract.Role = RoleChecker
		recipe.VisibleBanks = []ContextBank{ContextGoal, ContextConstraint, ContextEpisodic}
	}
	recipe.Contract = contract
	return recipe
}

func validBurstRole(role BurstRole) bool {
	switch role {
	case BurstL1, BurstL2, BurstL3, BurstVerifier, BurstCritic, BurstResearch, BurstHarness, BurstChecker:
		return true
	default:
		return false
	}
}

func normalizeBurstRoles(values []BurstRole) []BurstRole {
	seen := map[BurstRole]bool{}
	result := make([]BurstRole, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

func appendUniqueBurstRole(values []BurstRole, value BurstRole) []BurstRole {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func containsBurstRole(values []BurstRole, value BurstRole) bool {
	for _, existing := range values {
		if existing == value {
			return true
		}
	}
	return false
}

func containsString(values []string, value string) bool {
	for _, existing := range values {
		if existing == value {
			return true
		}
	}
	return false
}

func normalizeStrings(values []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	sort.Strings(result)
	return result
}

func min(left, right int) int {
	if left < right {
		return left
	}
	return right
}
