package native

import (
	"fmt"
	"strings"
	"sync"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/graph"
)

// burstContextHashes is intentionally hashes only. The role-specific context
// bodies stay in their own ContextView artifacts and are not copied between
// L1, L2 and L3 merely to make collaboration convenient.
type burstContextHashes struct {
	L1 string
	L2 string
	L3 string
}

func buildTaskCollaborationBurst(instance graph.GraphInstance, task graph.FrozenTask, assurance graph.AssuranceLevel, userRaised bool, method *adapter.MethodGraphResult) (graph.CollaborationBurst, error) {
	reason := graph.ActivationTaskClassified
	if userRaised {
		reason = graph.ActivationUserRequested
	}
	evidence := []string{"frozen-task", "task-vector", "assurance-level"}
	var request *graph.RoleActivationRequest
	if method != nil {
		evidence = append(evidence, "method-graph-proposal")
		roles := make([]graph.BurstRole, 0, 2)
		if len(method.Proposal.Delta.AddNodes) > 0 {
			roles = append(roles, graph.BurstCritic)
		}
		if strings.TrimSpace(method.CapabilityNeed) != "" {
			roles = append(roles, graph.BurstResearch)
		}
		if len(roles) > 0 {
			request = &graph.RoleActivationRequest{
				RequestedBy: graph.ResponsibilityL2,
				Roles:       roles,
				Reason:      "L2 requested bounded reflection or capability research from frozen task evidence.",
				EvidenceIDs: []string{"method-graph-proposal"},
			}
		}
	}
	burst, err := graph.BuildCollaborationBurst(instance.Template.BurstPolicy, instance.TemplateHash, graph.ActivationEvent{
		ID:           "task-" + shortBurstHash(instance.FrozenTaskHash),
		Reason:       reason,
		EvidenceIDs:  evidence,
		TaskHash:     instance.FrozenTaskHash,
		RevisionHash: task.RevisionHash,
		Attempt:      0,
		Assurance:    assurance,
	}, request)
	if err != nil {
		return graph.CollaborationBurst{}, err
	}
	return setBurstExpiry(instance.Template.BurstPolicy, burst, "harness")
}

// buildRecoveryCollaborationBurst records a later, short-lived activation
// caused by mechanical failure evidence. It exists separately from the
// task-classification burst so a Critic receipt cannot be mistaken for a
// role that was always running throughout the task.
func buildRecoveryCollaborationBurst(instance graph.GraphInstance, task graph.FrozenTask, assurance graph.AssuranceLevel, reason graph.ActivationReason, attempt int, evidenceIDs []string) (graph.CollaborationBurst, error) {
	if len(evidenceIDs) == 0 {
		evidenceIDs = []string{"harness"}
	}
	return graph.BuildCollaborationBurst(instance.Template.BurstPolicy, instance.TemplateHash, graph.ActivationEvent{
		ID:           fmt.Sprintf("recovery-%s-%d-%s", shortBurstHash(instance.FrozenTaskHash), attempt, reason),
		Reason:       reason,
		EvidenceIDs:  append([]string(nil), evidenceIDs...),
		TaskHash:     instance.FrozenTaskHash,
		RevisionHash: task.RevisionHash,
		Attempt:      attempt,
		Assurance:    assurance,
	}, nil)
}

func buildDeliveryCollaborationBurst(instance graph.GraphInstance, task graph.FrozenTask, assurance graph.AssuranceLevel, attempt int, evidenceIDs []string) (graph.CollaborationBurst, error) {
	if len(evidenceIDs) == 0 {
		evidenceIDs = []string{"harness", "checker"}
	}
	return graph.BuildCollaborationBurst(instance.Template.BurstPolicy, instance.TemplateHash, graph.ActivationEvent{
		ID:           fmt.Sprintf("delivery-%s-%d", shortBurstHash(instance.FrozenTaskHash), attempt),
		Reason:       graph.ActivationDelivery,
		EvidenceIDs:  append([]string(nil), evidenceIDs...),
		TaskHash:     instance.FrozenTaskHash,
		RevisionHash: task.RevisionHash,
		Attempt:      attempt,
		Assurance:    assurance,
	}, nil)
}

func setBurstExpiry(policy graph.BurstPolicy, burst graph.CollaborationBurst, expiry string) (graph.CollaborationBurst, error) {
	burst.ExpiresAfterNode = strings.TrimSpace(expiry)
	if err := burst.Validate(policy); err != nil {
		return graph.CollaborationBurst{}, err
	}
	return burst, nil
}

func burstPackets(burst graph.CollaborationBurst, task graph.FrozenTask, execution graph.ExecutionContract, hashes burstContextHashes) (map[graph.BurstRole]graph.BurstPacket, map[graph.BurstRole]string, error) {
	packets := make(map[graph.BurstRole]graph.BurstPacket, len(burst.Recipes))
	contextHashes := make(map[graph.BurstRole]string, len(burst.Recipes))
	facts := []string{
		"Frozen task goal: " + strings.TrimSpace(task.Goal),
		"Assurance level: " + string(burst.Event.Assurance),
	}
	constraints := []string{
		"Frozen task, scope, acceptance, permissions and success state cannot be changed by this burst.",
		"Only structured facts, constraints and evidence identifiers may cross role boundaries.",
	}
	writes := append(append([]string{}, execution.WritePaths...), execution.CreatePaths...)
	if len(writes) > 0 {
		constraints = append(constraints, "Approved write/create paths: "+strings.Join(writes, ", ")+".")
	}
	for _, recipe := range burst.Recipes {
		packet := graph.BurstPacket{
			BurstID: burst.ID, TaskHash: burst.Event.TaskHash, RevisionHash: task.RevisionHash,
			Attempt: burst.Event.Attempt, Question: burstQuestion(recipe.Role),
			Facts: append([]string(nil), facts...), Constraints: append([]string(nil), constraints...),
			EvidenceIDs: append([]string(nil), burst.Event.EvidenceIDs...), ExpiresAfterNode: burst.ExpiresAfterNode,
		}
		if err := packet.Validate(); err != nil {
			return nil, nil, err
		}
		packets[recipe.Role] = packet
		contextHashes[recipe.Role] = graph.HashJSONOrEmpty(packet)
	}
	if hashes.L1 != "" {
		contextHashes[graph.BurstL1] = hashes.L1
	}
	if hashes.L2 != "" {
		contextHashes[graph.BurstL2] = hashes.L2
	}
	if hashes.L3 != "" {
		contextHashes[graph.BurstL3] = hashes.L3
	}
	return packets, contextHashes, nil
}

func burstQuestion(role graph.BurstRole) string {
	switch role {
	case graph.BurstL1:
		return "What is the next evidence-bound coordination decision?"
	case graph.BurstL2:
		return "What bounded method best serves the frozen task?"
	case graph.BurstL3:
		return "What authorized implementation action is required now?"
	case graph.BurstVerifier:
		return "What observable verification proves the frozen requirements?"
	case graph.BurstCritic:
		return "What published failure, assumption or alternative requires scrutiny?"
	case graph.BurstResearch:
		return "What unresolved external fact is necessary for the bounded task?"
	case graph.BurstHarness:
		return "What mechanical evidence does the isolated workspace provide?"
	case graph.BurstChecker:
		return "Does the published patch satisfy the frozen task independently?"
	default:
		return "What evidence-backed contribution is needed?"
	}
}

func shortBurstHash(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 12 {
		return value[:12]
	}
	if value == "" {
		return "unknown"
	}
	return value
}

// burstAudit retains only invocation metadata. It is safe to persist beside
// graph receipts because no private transcript is copied into it.
type burstAudit struct {
	mu            sync.Mutex
	burst         graph.CollaborationBurst
	modelIdentity string
	contextHashes map[graph.BurstRole]string
	receipts      []graph.BurstReceipt
}

func newBurstAudit(burst graph.CollaborationBurst, modelIdentity string, contextHashes map[graph.BurstRole]string) *burstAudit {
	if strings.TrimSpace(modelIdentity) == "" {
		modelIdentity = "reasonix-configured-model"
	}
	return &burstAudit{burst: burst, modelIdentity: modelIdentity, contextHashes: contextHashes}
}

func (a *burstAudit) Record(nodeID string, receipt graph.NodeReceipt, sessionID string) (graph.BurstReceipt, bool) {
	if a == nil {
		return graph.BurstReceipt{}, false
	}
	role, ok := burstRoleForNode(nodeID)
	if !ok || !burstContainsRole(a.burst, role) {
		return graph.BurstReceipt{}, false
	}
	if strings.TrimSpace(sessionID) == "" {
		sessionID = "host-node-" + strings.TrimSpace(nodeID)
	}
	model := a.modelIdentity
	if role == graph.BurstHarness {
		model = "aip-harness"
	}
	contextHash := a.contextHashes[role]
	if contextHash == "" {
		contextHash = graph.HashJSONOrEmpty(struct {
			BurstID string          `json:"burst_id"`
			Role    graph.BurstRole `json:"role"`
			NodeID  string          `json:"node_id"`
		}{a.burst.ID, role, nodeID})
	}
	entry := graph.BurstReceipt{
		BurstID: a.burst.ID, Role: role, ModelIdentity: model, SessionID: sessionID,
		ContextViewHash: contextHash, OutputHash: receipt.OutputHash, Cost: receipt.Cost,
		LatencyMS: receipt.LatencyMS, ExpiredAtNode: a.burst.ExpiresAfterNode,
	}
	if err := entry.Validate(); err != nil {
		return graph.BurstReceipt{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, previous := range a.receipts {
		if previous.Role == entry.Role && previous.SessionID == entry.SessionID && previous.OutputHash == entry.OutputHash {
			return graph.BurstReceipt{}, false
		}
	}
	a.receipts = append(a.receipts, entry)
	return entry, true
}

func (a *burstAudit) Receipts() []graph.BurstReceipt {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]graph.BurstReceipt(nil), a.receipts...)
}

func burstRoleForNode(nodeID string) (graph.BurstRole, bool) {
	switch nodeID {
	case "method-graph", "l2-replan":
		return graph.BurstL2, true
	case "reflection", "acceptance-critic", "outcome-critic":
		return graph.BurstCritic, true
	case "verifier":
		return graph.BurstVerifier, true
	case "builder":
		return graph.BurstL3, true
	case "harness", "precheck", "deliver":
		return graph.BurstHarness, true
	case "checker":
		return graph.BurstChecker, true
	case "outcome-research":
		return graph.BurstResearch, true
	case "l1-arbitrate", "l1-delivery-report", "ask-user-recovery":
		return graph.BurstL1, true
	default:
		return "", false
	}
}

func burstContainsRole(burst graph.CollaborationBurst, role graph.BurstRole) bool {
	for _, recipe := range burst.Recipes {
		if recipe.Role == role {
			return true
		}
	}
	return false
}

func burstReceiptFileName(index int, role graph.BurstRole) string {
	return fmt.Sprintf("burst-receipt-%02d-%s.json", index, role)
}
