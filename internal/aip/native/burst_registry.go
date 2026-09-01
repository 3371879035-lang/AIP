package native

import (
	"fmt"
	"sync"

	"reasonix/internal/aip/graph"
)

// burstAuditRegistry keeps the initial task burst separate from later
// evidence-triggered bursts. It persists metadata-friendly packets and
// receipts only; the role-specific context bodies remain in their individual
// ContextView artifacts.
type burstAuditRegistry struct {
	mu            sync.Mutex
	instance      graph.GraphInstance
	task          graph.FrozenTask
	execution     graph.ExecutionContract
	assurance     graph.AssuranceLevel
	modelIdentity string
	hashes        burstContextHashes
	initial       *burstAudit
	recovery      map[string]*burstAudit
	delivery      map[string]*burstAudit
	receipts      []graph.BurstReceipt
}

func newBurstAuditRegistry(instance graph.GraphInstance, task graph.FrozenTask, execution graph.ExecutionContract, assurance graph.AssuranceLevel, initial graph.CollaborationBurst, modelIdentity string, hashes burstContextHashes, contexts map[graph.BurstRole]string) *burstAuditRegistry {
	return &burstAuditRegistry{
		instance: instance, task: task, execution: execution, assurance: assurance, modelIdentity: modelIdentity, hashes: hashes,
		initial: newBurstAudit(initial, modelIdentity, contexts), recovery: make(map[string]*burstAudit), delivery: make(map[string]*burstAudit),
	}
}

// Record chooses the correct temporal burst for a node. A non-nil created
// burst must be persisted by the caller before its first receipt is exposed.
func (r *burstAuditRegistry) Record(nodeID string, receipt graph.NodeReceipt, sessionID string, attempt int, checkerFailure bool) (entry graph.BurstReceipt, recorded bool, created *graph.CollaborationBurst, packets map[graph.BurstRole]graph.BurstPacket, err error) {
	if r == nil {
		return graph.BurstReceipt{}, false, nil, nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	audit, createdBurst, createdPackets, err := r.auditFor(nodeID, receipt, attempt, checkerFailure)
	if err != nil || audit == nil {
		return graph.BurstReceipt{}, false, createdBurst, createdPackets, err
	}
	entry, recorded = audit.Record(nodeID, receipt, sessionID)
	if recorded {
		r.receipts = append(r.receipts, entry)
	}
	return entry, recorded, createdBurst, createdPackets, nil
}

func (r *burstAuditRegistry) Receipts() []graph.BurstReceipt {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]graph.BurstReceipt(nil), r.receipts...)
}

func (r *burstAuditRegistry) auditFor(nodeID string, receipt graph.NodeReceipt, attempt int, checkerFailure bool) (*burstAudit, *graph.CollaborationBurst, map[graph.BurstRole]graph.BurstPacket, error) {
	if reason, isRecovery := recoveryBurstReason(nodeID, checkerFailure); isRecovery {
		key := fmt.Sprintf("%s-%d", reason, attempt)
		if audit := r.recovery[key]; audit != nil {
			return audit, nil, nil, nil
		}
		burst, err := buildRecoveryCollaborationBurst(r.instance, r.task, r.assurance, reason, attempt, receipt.EvidenceIDs)
		if err != nil {
			return nil, nil, nil, err
		}
		packets, hashes, err := burstPackets(burst, r.task, r.execution, r.hashes)
		if err != nil {
			return nil, nil, nil, err
		}
		audit := newBurstAudit(burst, r.modelIdentity, hashes)
		r.recovery[key] = audit
		return audit, &burst, packets, nil
	}
	if nodeID == "l1-delivery-report" {
		key := fmt.Sprintf("delivery-%d", attempt)
		if audit := r.delivery[key]; audit != nil {
			return audit, nil, nil, nil
		}
		burst, err := buildDeliveryCollaborationBurst(r.instance, r.task, r.assurance, attempt, receipt.EvidenceIDs)
		if err != nil {
			return nil, nil, nil, err
		}
		packets, hashes, err := burstPackets(burst, r.task, r.execution, r.hashes)
		if err != nil {
			return nil, nil, nil, err
		}
		audit := newBurstAudit(burst, r.modelIdentity, hashes)
		r.delivery[key] = audit
		return audit, &burst, packets, nil
	}
	return r.initial, nil, nil, nil
}

func recoveryBurstReason(nodeID string, checkerFailure bool) (graph.ActivationReason, bool) {
	switch nodeID {
	case "outcome-research":
		return graph.ActivationCapabilityGap, true
	case "outcome-critic", "l1-arbitrate", "l2-replan", "ask-user-recovery":
		if checkerFailure {
			return graph.ActivationCheckerFailure, true
		}
		return graph.ActivationHarnessFailure, true
	default:
		return "", false
	}
}
