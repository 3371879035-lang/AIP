package native

import (
	"context"
	"errors"
	"fmt"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

func (e *graphExecutionAdapter) runtimeHandlers() map[graph.NodeKind]graph.NodeExecutor {
	handlers := map[graph.NodeKind]graph.NodeExecutor{
		graph.NodePrecheck: graph.NodeExecutorFunc(e.executePrecheck),
		graph.NodeBuilder:  graph.NodeExecutorFunc(e.executeBuilder),
		graph.NodeHarness:  graph.NodeExecutorFunc(e.executeHarness),
		graph.NodeChecker:  graph.NodeExecutorFunc(e.executeChecker),
		graph.NodeDeliver:  graph.NodeExecutorFunc(e.executeDeliver),
	}
	for kind, handler := range e.collaborationHandlers() {
		handlers[kind] = handler
	}
	return handlers
}

func (e *graphExecutionAdapter) executePrecheck(ctx context.Context, node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	if stopReason := e.builderRecoveryStopReason(instance); stopReason != "" {
		return stoppedReceipt(node, stopReason), fmt.Errorf("Host stopped recovery before precheck: %s", stopReason)
	}
	if e.precheckRuns > 0 && e.repairSessionReady {
		e.repairSessionReady = false
		e.precheckRuns++
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals:    map[string]string{"precheck_passed": "true", "repair_candidate_preserved": "true"},
			StopReason: "existing-candidate-and-precheck-evidence-reused",
			Artifacts:  []string{"precheck-commands.json", "assertion-bundle.json"},
		}, nil
	}
	e.precheckRuns++
	outcome, err := e.session.RunPrecheck(ctx)
	if err != nil {
		e.captureResult()
		return stoppedReceipt(node, phaseStop(outcome, err)), err
	}
	return graph.NodeReceipt{
		NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		Signals: map[string]string{"precheck_passed": "true"}, Artifacts: []string{"precheck-commands.json", "assertion-bundle.json"},
	}, nil
}

func (e *graphExecutionAdapter) executeBuilder(ctx context.Context, node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	if stopReason := e.builderRecoveryStopReason(instance); stopReason != "" {
		return stoppedReceipt(node, stopReason), fmt.Errorf("Host stopped Builder entry: %s", stopReason)
	}
	if e.request.AttemptLedger == nil {
		limit := 3
		if node.Loop != nil && node.Loop.MaxIterations > 0 {
			limit = node.Loop.MaxIterations
		}
		e.request.AttemptLedger = graph.NewBuilderAttemptLedger(limit)
	}
	aipruntime.EnsureExecutionAttemptState(&e.request)
	reservation, allowed := e.request.AttemptLedger.Reserve("graph-node:" + node.ID)
	if !allowed {
		return stoppedReceipt(node, "builder-attempts-exhausted"), errors.New("Builder attempt ledger is exhausted")
	}
	e.reservedAttempt = &reservation
	outcome, err := e.session.RunBuilderAttempt(ctx)
	_, nativeRunner := e.session.(*aipruntime.ActivityRunner)
	if e.reservedAttempt != nil && nativeRunner {
		e.reservedAttempt = nil
		if err == nil {
			err = errors.New("runtime did not consume the GraphRunner Builder reservation")
		}
	} else if !nativeRunner {
		e.reservedAttempt = nil
	}
	if outcome.Evidence != nil {
		e.lastBuilderSession = outcome.Evidence.WorkerSessionID
	}
	if err != nil {
		e.captureResult()
		reason := phaseStop(outcome, err)
		if builderFailureMustStop(reason) {
			return stoppedReceipt(node, reason), err
		}
		e.publishOutcome(outcome, "builder-"+reason, instance)
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals: map[string]string{"needs_l2_critic": "true", "builder_failure": "true"}, StopReason: reason,
			Artifacts: []string{fmt.Sprintf("attempt-%d-worker.jsonl", outcome.Attempt)},
		}, nil
	}
	return graph.NodeReceipt{
		NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		Signals:   map[string]string{"attempt": fmt.Sprintf("%d", outcome.Attempt), "builder_succeeded": "true"},
		Artifacts: []string{fmt.Sprintf("attempt-%d-worker.jsonl", outcome.Attempt)},
	}, nil
}

func (e *graphExecutionAdapter) executeHarness(ctx context.Context, node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	outcome, err := e.session.VerifyAttempt(ctx)
	if err != nil {
		e.captureResult()
		return stoppedReceipt(node, phaseStop(outcome, err)), err
	}
	if outcome.NeedsRepair {
		e.repairSessionReady = true
		e.publishOutcome(outcome, "mechanical-verification-failed", instance)
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals:    map[string]string{"repair": "true", "verified": "false", "needs_l2_critic": "true"},
			StopReason: "mechanical-verification-failed",
			Artifacts:  []string{fmt.Sprintf("attempt-%d-commands.json", outcome.Attempt), fmt.Sprintf("attempt-%d-feedback.json", outcome.Attempt)},
		}, nil
	}
	if !outcome.Passed {
		return stoppedReceipt(node, "harness-evidence-insufficient"), errors.New("harness evidence is insufficient")
	}
	e.publishOutcome(outcome, "harness-verified", instance)
	if e.reviewVerifiedOutcome() {
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals: map[string]string{"verified": "true", "needs_l2_critic": "true"}, Artifacts: []string{fmt.Sprintf("attempt-%d-commands.json", outcome.Attempt)}}, nil
	}
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		Signals: map[string]string{"verified": "true", "checker_ready": "true"}, Artifacts: []string{fmt.Sprintf("attempt-%d-commands.json", outcome.Attempt)}}, nil
}

func (e *graphExecutionAdapter) executeChecker(ctx context.Context, node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	outcome, err := e.session.RunPostcheck(ctx)
	if err != nil {
		e.captureResult()
		return stoppedReceipt(node, phaseStop(outcome, err)), err
	}
	if outcome.NeedsRepair {
		e.repairSessionReady = true
		e.publishOutcome(outcome, "checker-requested-repair", instance)
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals: map[string]string{"repair": "true", "checker_passed": "false"}, StopReason: "checker-requested-repair",
			Artifacts: []string{fmt.Sprintf("attempt-%d-checker.json", outcome.Attempt), fmt.Sprintf("attempt-%d-feedback.json", outcome.Attempt)}}, nil
	}
	if !outcome.Passed {
		return stoppedReceipt(node, "checker-evidence-insufficient"), errors.New("checker evidence is insufficient")
	}
	e.publication.CheckerVerdict = "pass"
	e.publication.EvidenceIDs = appendUniqueEvidence(e.publication.EvidenceIDs, "checker")
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		Signals: map[string]string{"checker_passed": "true"}, Artifacts: []string{fmt.Sprintf("attempt-%d-checker.json", outcome.Attempt)}}, nil
}

func (e *graphExecutionAdapter) executeDeliver(ctx context.Context, node graph.NodeTemplate, _ graph.GraphInstance) (graph.NodeReceipt, error) {
	result, err := e.session.PrepareDelivery(ctx)
	e.result = result
	if err != nil {
		return stoppedReceipt(node, firstReason(result.StopReason, err.Error())), err
	}
	if result.State != contract.StateReady || !result.Receipt.HarnessVerified || !checkerPassed(result) {
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "delivery-requires-harness-and-checker"}, errors.New("delivery requires harness and checker evidence")
	}
	if e.requireManualDelivery {
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "assurance-a4-manual-acceptance-required"}, errors.New("delivery requires manual acceptance for assurance A4")
	}
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		Signals: map[string]string{"ready": "true"}, Artifacts: []string{"verification-receipt.json", "delivery.diff"}}, nil
}
