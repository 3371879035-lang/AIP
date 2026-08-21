package graph

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

const loopActivationSignal = "__aip_loop_activated"

type NodeExecutor interface {
	Execute(context.Context, NodeTemplate, GraphInstance) (NodeReceipt, error)
}

type NodeExecutorFunc func(context.Context, NodeTemplate, GraphInstance) (NodeReceipt, error)

func (f NodeExecutorFunc) Execute(ctx context.Context, node NodeTemplate, instance GraphInstance) (NodeReceipt, error) {
	return f(ctx, node, instance)
}

type Runner struct {
	Executor NodeExecutor
	Journal  RunJournal
	Snapshot func(GraphInstance) (RunSnapshot, error)
	// BeforeExecute lets GraphRunner atomically reserve Host-owned resources,
	// such as a Builder attempt, before a node activity starts. Any resulting
	// authority state must be exposed through Snapshot and is committed with
	// the node's Running state before Executor is called.
	BeforeExecute  func(NodeTemplate, GraphInstance) error
	CompileOutcome func(GraphInstance, NodeTemplate, NodeReceipt) (GraphInstance, error)
	OnReceipt      func(NodeReceipt) error
	OnState        func(GraphInstance) error
}

// Resume restores the latest committed snapshot and folds any immutable node
// writes staged before an interrupted super-step into one new commit. Matching
// node invocations are not executed again.
func (r Runner) Resume(ctx context.Context, expected GraphInstance) (RunSnapshot, error) {
	if r.Journal == nil {
		return RunSnapshot{Graph: expected}, errors.New("run journal is required for resume")
	}
	commit, err := r.Journal.Load(ctx)
	if err != nil {
		return RunSnapshot{}, err
	}
	snapshot := commit.Snapshot
	if expected.ExecutionHash != "" && snapshot.Graph.ExecutionHash != expected.ExecutionHash {
		return RunSnapshot{}, errors.New("resume execution hash mismatch")
	}
	if expected.RevisionHash != "" && snapshot.Graph.RevisionHash != expected.RevisionHash {
		return RunSnapshot{}, errors.New("resume revision hash mismatch")
	}
	pending, err := r.Journal.Pending(ctx)
	if err != nil {
		return RunSnapshot{}, err
	}
	if len(pending) == 0 {
		return snapshot, nil
	}
	receipts := make([]NodeReceipt, 0, len(pending))
	for _, write := range pending {
		if err := applyRecoveredWrite(&snapshot.Graph, write); err != nil {
			return RunSnapshot{}, err
		}
		receipts = append(receipts, write.Outcome.Receipt)
	}
	if r.Snapshot != nil {
		authoritative, snapshotErr := r.Snapshot(snapshot.Graph)
		if snapshotErr != nil {
			return RunSnapshot{}, snapshotErr
		}
		authoritative.Graph = snapshot.Graph
		snapshot = authoritative
	}
	committed, err := r.Journal.Commit(ctx, snapshot, pending)
	if err != nil {
		return RunSnapshot{}, err
	}
	if err := r.publishReceipts(receipts...); err != nil {
		return RunSnapshot{}, err
	}
	if r.OnState != nil {
		if err := r.OnState(committed.Snapshot.Graph); err != nil {
			return RunSnapshot{}, err
		}
	}
	return committed.Snapshot, nil
}

// RunNode advances exactly one host-selected runnable node. It is used while
// request-time values are still being assembled; the same GraphInstance can
// later be handed to Run for continuous execution.
func (r Runner) RunNode(ctx context.Context, instance GraphInstance, nodeID string) (GraphInstance, error) {
	if r.Executor == nil {
		return instance, errors.New("graph executor is required")
	}
	if err := ValidateTemplate(instance.Template); err != nil {
		return instance, err
	}
	if skipInactive(instance) {
		if err := r.persist(ctx, &instance, nil); err != nil {
			return instance, err
		}
	}
	node, ok := templateNode(instance.Template, nodeID)
	if !ok {
		return instance, fmt.Errorf("graph node %q does not exist", nodeID)
	}
	if instance.State[nodeID].Status != Pending {
		return instance, fmt.Errorf("graph node %q is not pending", nodeID)
	}
	ready := false
	for _, candidate := range runnable(instance) {
		if candidate.ID == nodeID {
			ready = true
			break
		}
	}
	if !ready {
		return instance, fmt.Errorf("graph node %q has unmet dependencies", nodeID)
	}
	if err := r.runOne(ctx, &instance, node); err != nil {
		return instance, err
	}
	return instance, nil
}

// RunUntil lets a host wait for a graph checkpoint without selecting or
// manually advancing every dependency. GraphRunner continues to own runnable
// node selection, conditional skips, loop bounds, receipts, and state saves.
func (r Runner) RunUntil(ctx context.Context, instance GraphInstance, nodeID string) (GraphInstance, error) {
	if r.Executor == nil {
		return instance, errors.New("graph executor is required")
	}
	if err := ValidateTemplate(instance.Template); err != nil {
		return instance, err
	}
	if _, ok := templateNode(instance.Template, nodeID); !ok {
		return instance, fmt.Errorf("graph node %q does not exist", nodeID)
	}
	for {
		state := instance.State[nodeID]
		switch state.Status {
		case Passed, Skipped:
			return instance, nil
		case Failed, Blocked:
			return instance, fmt.Errorf("graph checkpoint %q stopped: %s", nodeID, state.Reason)
		}
		if skipInactive(instance) {
			if err := r.persist(ctx, &instance, nil); err != nil {
				return instance, err
			}
			continue
		}
		ready := runnable(instance)
		if len(ready) == 0 {
			return instance, errors.New("graph is blocked by unmet dependencies")
		}
		parallel := make([]NodeTemplate, 0, len(ready))
		for _, node := range ready {
			if node.ParallelKey != "" {
				parallel = append(parallel, node)
				continue
			}
			if err := r.runOne(ctx, &instance, node); err != nil {
				return instance, err
			}
			break
		}
		if len(parallel) > 0 {
			if err := r.runParallel(ctx, &instance, parallel); err != nil {
				return instance, err
			}
		}
	}
}

func (r Runner) Run(ctx context.Context, instance GraphInstance) (GraphInstance, error) {
	if r.Executor == nil {
		return instance, errors.New("graph executor is required")
	}
	if err := ValidateTemplate(instance.Template); err != nil {
		return instance, err
	}
	for {
		if skipInactive(instance) {
			if err := r.persist(ctx, &instance, nil); err != nil {
				return instance, err
			}
			continue
		}
		ready := runnable(instance)
		if len(ready) == 0 {
			if allTerminal(instance) {
				return instance, nil
			}
			return instance, errors.New("graph is blocked by unmet dependencies")
		}
		parallel := make([]NodeTemplate, 0, len(ready))
		for _, node := range ready {
			if node.ParallelKey != "" {
				parallel = append(parallel, node)
			} else {
				if err := r.runOne(ctx, &instance, node); err != nil {
					return instance, err
				}
				break
			}
		}
		if len(parallel) > 0 {
			if err := r.runParallel(ctx, &instance, parallel); err != nil {
				return instance, err
			}
		}
	}
}

func (r Runner) runOne(ctx context.Context, instance *GraphInstance, node NodeTemplate) error {
	state := instance.State[node.ID]
	if reason := freezeGate(*instance, node); reason != "" {
		state.Status = Blocked
		state.Reason = reason
		instance.State[node.ID] = state
		stopErr := fmt.Errorf("node %s stopped: %s", node.ID, reason)
		if err := r.persist(ctx, instance, nil); err != nil {
			return errors.Join(stopErr, err)
		}
		return stopErr
	}
	limit := 1
	remaining := 1
	if node.Loop != nil {
		limit = node.Loop.MaxIterations
		remaining = limit - state.Iterations
	}
	if remaining <= 0 {
		state.Status = Blocked
		state.Reason = "loop-limit-exceeded"
		instance.State[node.ID] = state
		stopErr := fmt.Errorf("node %s stopped: %s", node.ID, state.Reason)
		if err := r.persist(ctx, instance, nil); err != nil {
			return errors.Join(stopErr, err)
		}
		return stopErr
	}
	for attempt := 0; attempt < remaining; attempt++ {
		if r.BeforeExecute != nil {
			if err := r.BeforeExecute(node, *instance); err != nil {
				state.Status = Blocked
				state.Reason = err.Error()
				instance.State[node.ID] = state
				if persistErr := r.persist(ctx, instance, nil); persistErr != nil {
					return errors.Join(fmt.Errorf("prepare node %s: %w", node.ID, err), persistErr)
				}
				return fmt.Errorf("prepare node %s: %w", node.ID, err)
			}
		}
		state.Status = Running
		instance.State[node.ID] = state
		if err := r.persist(ctx, instance, nil); err != nil {
			return err
		}
		receipt, err := r.Executor.Execute(ctx, node, *instance)
		if err != nil {
			completeReceipt(&receipt, node, Failed)
			state.Status = Failed
			state.Reason = err.Error()
			instance.State[node.ID] = state
			write, writeErr := newNodeWrite(*instance, node, state.Iterations+1, receipt, err)
			if writeErr != nil {
				return errors.Join(fmt.Errorf("node %s: %w", node.ID, err), writeErr)
			}
			if persistErr := r.persist(ctx, instance, []NodeWrite{write}); persistErr != nil {
				return errors.Join(fmt.Errorf("node %s: %w", node.ID, err), persistErr)
			}
			if publishErr := r.publishReceipts(receipt); publishErr != nil {
				return errors.Join(fmt.Errorf("node %s: %w", node.ID, err), publishErr)
			}
			return fmt.Errorf("node %s: %w", node.ID, err)
		}
		completeReceipt(&receipt, node, Passed)
		state.Iterations++
		state.Signals = receipt.Signals
		if receipt.Status == Running {
			state.Status = Running
			state.Reason = receipt.StopReason
			instance.State[node.ID] = state
			write, err := newNodeWrite(*instance, node, state.Iterations, receipt, nil)
			if err != nil {
				return err
			}
			if err := r.persist(ctx, instance, []NodeWrite{write}); err != nil {
				return err
			}
			if err := r.publishReceipts(receipt); err != nil {
				return err
			}
			continue
		}
		state.Status = receipt.Status
		state.Reason = receipt.StopReason
		instance.State[node.ID] = state
		if err := r.compileOutcome(instance, node, receipt); err != nil {
			return err
		}
		looped, loopErr := applyLoopTransition(instance, node, receipt)
		if loopErr != nil {
			if err := r.persist(ctx, instance, nil); err != nil {
				return errors.Join(loopErr, err)
			}
			return loopErr
		}
		write, err := newNodeWrite(*instance, node, state.Iterations, receipt, nil)
		if err != nil {
			return err
		}
		if err := r.persist(ctx, instance, []NodeWrite{write}); err != nil {
			return err
		}
		if err := r.publishReceipts(receipt); err != nil {
			return err
		}
		if looped {
			return nil
		}
		if state.Status == Failed || state.Status == Blocked {
			return fmt.Errorf("node %s stopped: %s", node.ID, state.Reason)
		}
		return nil
	}
	state.Status = Blocked
	state.Reason = "loop-limit-exceeded"
	instance.State[node.ID] = state
	stopErr := fmt.Errorf("node %s stopped: %s", node.ID, state.Reason)
	if err := r.persist(ctx, instance, nil); err != nil {
		return errors.Join(stopErr, err)
	}
	return stopErr
}

func (r Runner) runParallel(ctx context.Context, instance *GraphInstance, nodes []NodeTemplate) error {
	var wg sync.WaitGroup
	var first error
	for _, node := range nodes {
		state := instance.State[node.ID]
		if reason := freezeGate(*instance, node); reason != "" {
			state.Status = Blocked
			state.Reason = reason
			instance.State[node.ID] = state
			if first == nil {
				first = fmt.Errorf("node %s stopped: %s", node.ID, reason)
			}
			continue
		}
		if r.BeforeExecute != nil {
			if err := r.BeforeExecute(node, *instance); err != nil {
				state.Status = Blocked
				state.Reason = err.Error()
				instance.State[node.ID] = state
				if first == nil {
					first = fmt.Errorf("prepare node %s: %w", node.ID, err)
				}
				continue
			}
		}
		state.Status = Running
		instance.State[node.ID] = state
	}
	if err := r.persist(ctx, instance, nil); err != nil {
		return err
	}
	if first != nil {
		return first
	}
	type parallelResult struct {
		node    NodeTemplate
		receipt NodeReceipt
		err     error
	}
	results := make(chan parallelResult, len(nodes))
	for _, node := range nodes {
		node := node
		wg.Add(1)
		go func() {
			defer wg.Done()
			receipt, err := r.Executor.Execute(ctx, node, *instance)
			results <- parallelResult{node: node, receipt: receipt, err: err}
		}()
	}
	wg.Wait()
	close(results)
	var writes []NodeWrite
	var receipts []NodeReceipt
	for result := range results {
		node := result.node
		receipt := result.receipt
		err := result.err
		state := instance.State[node.ID]
		if err != nil {
			completeReceipt(&receipt, node, Failed)
			state.Status = Failed
			state.Reason = err.Error()
			if first == nil {
				first = fmt.Errorf("node %s: %w", node.ID, err)
			}
		} else {
			completeReceipt(&receipt, node, Passed)
			state.Status = receipt.Status
			state.Iterations++
			state.Signals = receipt.Signals
			state.Reason = receipt.StopReason
		}
		instance.State[node.ID] = state
		if err == nil {
			if compileErr := r.compileOutcome(instance, node, receipt); compileErr != nil && first == nil {
				first = compileErr
			}
		}
		iteration := state.Iterations
		if err != nil {
			iteration++
		}
		write, writeErr := newNodeWrite(*instance, node, iteration, receipt, err)
		if writeErr != nil && first == nil {
			first = writeErr
		} else if writeErr == nil {
			writes = append(writes, write)
			receipts = append(receipts, receipt)
		}
	}
	if err := r.persist(ctx, instance, writes); err != nil {
		return err
	}
	if err := r.publishReceipts(receipts...); err != nil {
		return err
	}
	return first
}

func (r Runner) compileOutcome(instance *GraphInstance, node NodeTemplate, receipt NodeReceipt) error {
	if RecoveryRequired(node, receipt) && HasRecoveryAnchors(*instance) {
		compiled, err := ActivateRecoverySubgraph(*instance)
		if err != nil {
			return fmt.Errorf("compile recovery outcome for %s: %w", node.ID, err)
		}
		*instance = compiled
	}
	if r.CompileOutcome == nil {
		return nil
	}
	compiled, err := r.CompileOutcome(*instance, node, receipt)
	if err != nil {
		return fmt.Errorf("compile outcome for %s: %w", node.ID, err)
	}
	*instance = compiled
	return nil
}

func (r Runner) persist(ctx context.Context, instance *GraphInstance, writes []NodeWrite) error {
	if err := refreshInstanceHash(instance); err != nil {
		return err
	}
	if r.Journal != nil {
		for _, write := range writes {
			if err := r.Journal.Stage(ctx, write); err != nil {
				return fmt.Errorf("stage graph node write: %w", err)
			}
		}
		snapshot := RunSnapshot{Graph: *instance}
		if r.Snapshot != nil {
			var err error
			snapshot, err = r.Snapshot(*instance)
			if err != nil {
				return err
			}
			snapshot.Graph = *instance
		}
		if _, err := r.Journal.Commit(ctx, snapshot, writes); err != nil {
			return fmt.Errorf("persist graph commit: %w", err)
		}
	}
	if r.OnState == nil {
		return nil
	}
	return r.OnState(*instance)
}

func applyRecoveredWrite(instance *GraphInstance, write NodeWrite) error {
	node, ok := templateNode(instance.Template, write.Invocation.NodeID)
	if !ok {
		return fmt.Errorf("pending node %q is absent from graph template", write.Invocation.NodeID)
	}
	state := instance.State[node.ID]
	if state.Status != Pending && state.Iterations >= write.Invocation.Iteration {
		return nil
	}
	receipt := write.Outcome.Receipt
	completeReceipt(&receipt, node, Failed)
	state.Status = receipt.Status
	state.Iterations = write.Invocation.Iteration
	state.Reason = receipt.StopReason
	state.Signals = cloneSignals(receipt.Signals)
	instance.State[node.ID] = state
	return refreshInstanceHash(instance)
}

func cloneSignals(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func (r Runner) publishReceipts(receipts ...NodeReceipt) error {
	if r.OnReceipt == nil {
		return nil
	}
	for _, receipt := range receipts {
		if err := r.OnReceipt(receipt); err != nil {
			return fmt.Errorf("persist node receipt %s: %w", receipt.NodeID, err)
		}
	}
	return nil
}

func completeReceipt(receipt *NodeReceipt, node NodeTemplate, defaultStatus NodeStatus) {
	if receipt.NodeID == "" {
		receipt.NodeID = node.ID
	}
	if receipt.Role == "" {
		receipt.Role = node.Role
	}
	if receipt.Status == "" {
		receipt.Status = defaultStatus
	}
}

func newNodeWrite(instance GraphInstance, node NodeTemplate, iteration int, receipt NodeReceipt, executionErr error) (NodeWrite, error) {
	inputHash := receipt.InputHash
	if inputHash == "" {
		var err error
		inputHash, err = HashJSON(struct {
			ExecutionHash string `json:"execution_hash"`
			RevisionHash  string `json:"revision_hash"`
			NodeID        string `json:"node_id"`
			Iteration     int    `json:"iteration"`
		}{instance.ExecutionHash, instance.RevisionHash, node.ID, iteration})
		if err != nil {
			return NodeWrite{}, fmt.Errorf("hash node invocation: %w", err)
		}
	}
	outcome := NodeOutcome{Receipt: receipt}
	if executionErr != nil {
		outcome.Error = executionErr.Error()
	}
	return normalizeNodeWrite(NodeWrite{
		Invocation: NodeInvocation{NodeID: node.ID, Iteration: iteration, InputHash: inputHash},
		Outcome:    outcome,
	})
}

func skipInactive(instance GraphInstance) bool {
	changed := false
	for _, node := range instance.Template.Nodes {
		state := instance.State[node.ID]
		if state.Status != Pending {
			continue
		}
		if state.Signals[loopActivationSignal] == "true" {
			continue
		}
		incoming := false
		waiting := false
		active := false
		for _, edge := range instance.Template.Edges {
			if edge.To != node.ID || edge.Loop {
				continue
			}
			incoming = true
			source := instance.State[edge.From]
			if source.Status == Pending || source.Status == Running {
				waiting = true
				continue
			}
			if edge.Condition == "" || source.Signals[edge.Condition] == "true" {
				active = true
			}
		}
		if node.EventOnly && !incoming {
			state.Status = Skipped
			state.Reason = "event-not-requested"
			instance.State[node.ID] = state
			changed = true
			continue
		}
		if incoming && !waiting && !active {
			state.Status = Skipped
			state.Reason = "condition-not-met"
			instance.State[node.ID] = state
			changed = true
		}
	}
	return changed
}

func runnable(instance GraphInstance) []NodeTemplate {
	var ready []NodeTemplate
	for _, node := range instance.Template.Nodes {
		if instance.State[node.ID].Status != Pending {
			continue
		}
		if instance.State[node.ID].Signals[loopActivationSignal] == "true" {
			ready = append(ready, node)
			continue
		}
		if node.EventOnly {
			continue
		}
		ok := true
		activeEdges := 0
		for _, edge := range instance.Template.Edges {
			if edge.To != node.ID || edge.Loop {
				continue
			}
			status := instance.State[edge.From].Status
			if status == Pending || status == Running {
				ok = false
				break
			}
			if edge.Condition != "" && instance.State[edge.From].Signals[edge.Condition] != "true" {
				continue
			}
			activeEdges++
			if status != Passed && status != Skipped {
				ok = false
				break
			}
		}
		if ok && (activeEdges > 0 || !hasIncoming(instance.Template.Edges, node.ID)) {
			ready = append(ready, node)
		}
	}
	return ready
}

func hasIncoming(edges []Edge, id string) bool {
	for _, edge := range edges {
		if edge.To == id && !edge.Loop {
			return true
		}
	}
	return false
}

func allTerminal(instance GraphInstance) bool {
	for _, state := range instance.State {
		if state.Status == Pending || state.Status == Running {
			return false
		}
	}
	return true
}

func applyLoopTransition(instance *GraphInstance, node NodeTemplate, receipt NodeReceipt) (bool, error) {
	for _, edge := range instance.Template.Edges {
		if !edge.Loop || edge.From != node.ID {
			continue
		}
		if edge.Condition != "" && receipt.Signals[edge.Condition] != "true" {
			continue
		}
		target, ok := templateNode(instance.Template, edge.To)
		if !ok || target.Loop == nil {
			return false, fmt.Errorf("loop target %q has no loop policy", edge.To)
		}
		targetState := instance.State[target.ID]
		if targetState.Iterations >= target.Loop.MaxIterations {
			targetState.Status = Blocked
			targetState.Reason = "loop-limit-exceeded"
			instance.State[target.ID] = targetState
			return false, fmt.Errorf("node %s stopped: %s", target.ID, targetState.Reason)
		}
		reset, err := loopSegment(instance.Template, target.ID, node.ID)
		if err != nil {
			return false, err
		}
		// A prior conditional outcome may already have skipped downstream
		// alternatives (for example Checker after a failed Harness). A bounded
		// retry can change those conditions, so revive skipped descendants of
		// the loop target while preserving unrelated completed work.
		for id := range reachable(instance.Template.Edges, target.ID, false) {
			if instance.State[id].Status == Skipped {
				reset[id] = struct{}{}
			}
		}
		// Event-only nodes publish an edge-triggered observation rather than a
		// durable dependency. When a later loop restarts one of their consumers,
		// discard the old event receipt too; otherwise its stale signal could make
		// the consumer runnable in a new Builder attempt without a new event.
		addEventOnlyDependencies(instance.Template, reset)
		for id := range reset {
			state := instance.State[id]
			state.Status = Pending
			state.Reason = ""
			state.Signals = nil
			instance.State[id] = state
		}
		targetState = instance.State[target.ID]
		targetState.Signals = map[string]string{loopActivationSignal: "true"}
		instance.State[target.ID] = targetState
		return true, nil
	}
	return false, nil
}

func addEventOnlyDependencies(template GraphTemplate, reset map[string]struct{}) {
	for changed := true; changed; {
		changed = false
		for _, node := range template.Nodes {
			if !node.EventOnly {
				continue
			}
			for _, edge := range template.Edges {
				if edge.Loop || edge.From != node.ID {
					continue
				}
				if _, consumerReset := reset[edge.To]; !consumerReset {
					continue
				}
				if _, alreadyReset := reset[node.ID]; !alreadyReset {
					reset[node.ID] = struct{}{}
					changed = true
				}
				break
			}
		}
	}
}

func templateNode(template GraphTemplate, id string) (NodeTemplate, bool) {
	for _, node := range template.Nodes {
		if node.ID == id {
			return node, true
		}
	}
	return NodeTemplate{}, false
}

func loopSegment(template GraphTemplate, target, source string) (map[string]struct{}, error) {
	forward := reachable(template.Edges, target, false)
	backward := reachable(template.Edges, source, true)
	if _, ok := forward[source]; !ok && target != source {
		return nil, fmt.Errorf("loop edge %s -> %s has no bounded forward segment", source, target)
	}
	segment := map[string]struct{}{}
	for id := range forward {
		if _, leadsToSource := backward[id]; leadsToSource {
			segment[id] = struct{}{}
		}
	}
	segment[target] = struct{}{}
	segment[source] = struct{}{}
	return segment, nil
}

func reachable(edges []Edge, start string, reverse bool) map[string]struct{} {
	seen := map[string]struct{}{start: {}}
	queue := []string{start}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, edge := range edges {
			if edge.Loop {
				continue
			}
			from, to := edge.From, edge.To
			if reverse {
				from, to = to, from
			}
			if from != current {
				continue
			}
			if _, ok := seen[to]; ok {
				continue
			}
			seen[to] = struct{}{}
			queue = append(queue, to)
		}
	}
	return seen
}

func freezeGate(instance GraphInstance, node NodeTemplate) string {
	switch node.Kind {
	case NodeScope, NodeBaseline, NodeVerifier, NodeCritic, NodeFreezeAcceptance:
		if !instance.TaskFrozen {
			return "task is not frozen"
		}
	case NodePlan, NodePrecheck, NodeBuilder, NodeHarness, NodeChecker, NodeDeliver, NodeOutcomeCritic, NodeOutcomeInspect, NodeL1Arbitration, NodeL1Delivery:
		if !instance.AcceptanceFrozen || !instance.Sealed {
			return "acceptance is not frozen"
		}
	}
	return ""
}
