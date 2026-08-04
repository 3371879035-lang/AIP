package native

import (
	"context"
	"fmt"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

type executionPhases interface {
	RunPrecheck(context.Context) (aipruntime.PhaseOutcome, error)
	RunBuilderAttempt(context.Context) (aipruntime.PhaseOutcome, error)
	VerifyAttempt(context.Context) (aipruntime.PhaseOutcome, error)
	RunPostcheck(context.Context) (aipruntime.PhaseOutcome, error)
	PrepareDelivery(context.Context) (aipruntime.ExecutionResult, error)
	Result() aipruntime.ExecutionResult
	Close()
}

// graphExecutionAdapter maps graph authority nodes onto independently gated
// runtime phases. The proven harness still implements each phase, but it can
// no longer advance to the next phase without GraphRunner scheduling that
// node.
type graphExecutionAdapter struct {
	session               executionPhases
	result                aipruntime.ExecutionResult
	requireManualDelivery bool
}

func newGraphExecutionAdapter(request aipruntime.ExecutionRequest) *graphExecutionAdapter {
	// Verifier and Critic have already produced frozen artifacts before the
	// execution session. They cannot be invoked again from the legacy harness.
	request.Verifier = nil
	request.Critic = nil
	request.OnNode = nil
	return &graphExecutionAdapter{session: aipruntime.NewExecutionSession(request), requireManualDelivery: request.RequireManualDelivery}
}

func (e *graphExecutionAdapter) Close() {
	if e.session != nil {
		e.session.Close()
	}
}

func (e *graphExecutionAdapter) Execute(ctx context.Context, node graph.NodeTemplate, _ graph.GraphInstance) (graph.NodeReceipt, error) {
	if e.session == nil {
		return stoppedReceipt(node, "execution-session-missing"), fmt.Errorf("execution session is missing")
	}
	switch node.Kind {
	case graph.NodePrecheck:
		outcome, err := e.session.RunPrecheck(ctx)
		if err != nil {
			e.captureResult()
			return stoppedReceipt(node, phaseStop(outcome, err)), err
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals:   map[string]string{"precheck_passed": "true"},
			Artifacts: []string{"precheck-commands.json", "assertion-bundle.json"},
		}, nil

	case graph.NodeBuilder:
		outcome, err := e.session.RunBuilderAttempt(ctx)
		if err != nil {
			e.captureResult()
			return stoppedReceipt(node, phaseStop(outcome, err)), err
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals:   map[string]string{"attempt": fmt.Sprintf("%d", outcome.Attempt)},
			Artifacts: []string{fmt.Sprintf("attempt-%d-worker.jsonl", outcome.Attempt)},
		}, nil

	case graph.NodeHarness:
		outcome, err := e.session.VerifyAttempt(ctx)
		if err != nil {
			e.captureResult()
			return stoppedReceipt(node, phaseStop(outcome, err)), err
		}
		if outcome.NeedsRepair {
			return graph.NodeReceipt{
				NodeID: node.ID, Role: node.Role, Status: graph.Passed,
				Signals:    map[string]string{"repair": "true", "verified": "false"},
				StopReason: "mechanical-verification-failed",
				Artifacts:  []string{fmt.Sprintf("attempt-%d-commands.json", outcome.Attempt), fmt.Sprintf("attempt-%d-feedback.json", outcome.Attempt)},
			}, nil
		}
		if !outcome.Passed {
			return stoppedReceipt(node, "harness-evidence-insufficient"), fmt.Errorf("harness evidence is insufficient")
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals:   map[string]string{"verified": "true"},
			Artifacts: []string{fmt.Sprintf("attempt-%d-commands.json", outcome.Attempt)},
		}, nil

	case graph.NodeChecker:
		outcome, err := e.session.RunPostcheck(ctx)
		if err != nil {
			e.captureResult()
			return stoppedReceipt(node, phaseStop(outcome, err)), err
		}
		if outcome.NeedsRepair {
			return graph.NodeReceipt{
				NodeID: node.ID, Role: node.Role, Status: graph.Passed,
				Signals:    map[string]string{"repair": "true", "checker_passed": "false"},
				StopReason: "checker-requested-repair",
				Artifacts:  []string{fmt.Sprintf("attempt-%d-checker.json", outcome.Attempt), fmt.Sprintf("attempt-%d-feedback.json", outcome.Attempt)},
			}, nil
		}
		if !outcome.Passed {
			return stoppedReceipt(node, "checker-evidence-insufficient"), fmt.Errorf("checker evidence is insufficient")
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals:   map[string]string{"checker_passed": "true"},
			Artifacts: []string{fmt.Sprintf("attempt-%d-checker.json", outcome.Attempt)},
		}, nil

	case graph.NodeDeliver:
		result, err := e.session.PrepareDelivery(ctx)
		e.result = result
		if err != nil {
			return stoppedReceipt(node, firstReason(result.StopReason, err.Error())), err
		}
		if result.State != contract.StateReady || !result.Receipt.HarnessVerified || !checkerPassed(result) {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "delivery-requires-harness-and-checker"}, fmt.Errorf("delivery requires harness and checker evidence")
		}
		if e.requireManualDelivery {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "assurance-a4-manual-acceptance-required"}, fmt.Errorf("delivery requires manual acceptance for assurance A4")
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals:   map[string]string{"ready": "true"},
			Artifacts: []string{"verification-receipt.json", "delivery.diff"},
		}, nil

	default:
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed}, nil
	}
}

func (e *graphExecutionAdapter) captureResult() {
	if e.session != nil {
		e.result = e.session.Result()
	}
}

func stoppedReceipt(node graph.NodeTemplate, reason string) graph.NodeReceipt {
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: reason}
}

func phaseStop(outcome aipruntime.PhaseOutcome, err error) string {
	if outcome.StopReason != "" {
		return outcome.StopReason
	}
	if err != nil {
		return err.Error()
	}
	return "execution-phase-failed"
}

func checkerPassed(result aipruntime.ExecutionResult) bool {
	if len(result.Attempts) == 0 {
		return false
	}
	last := result.Attempts[len(result.Attempts)-1]
	return last.Checker.Verdict == "pass" || last.CheckerReview.Result.Verdict == "pass"
}

func firstReason(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func advancePreparedGraphNode(ctx context.Context, instance graph.GraphInstance, id string, status graph.NodeStatus, reason string, onReceipt func(graph.NodeReceipt), artifacts ...string) (graph.GraphInstance, error) {
	return executePreparationGraphNode(ctx, instance, id, func(_ context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: status,
			StopReason: reason, Artifacts: append([]string(nil), artifacts...),
		}, nil
	}, onReceipt)
}

func executePreparationGraphNode(ctx context.Context, instance graph.GraphInstance, id string, action func(context.Context, graph.NodeTemplate) (graph.NodeReceipt, error), onReceipt func(graph.NodeReceipt)) (graph.GraphInstance, error) {
	return executePreparationGraphNodePersisted(ctx, instance, id, action, onReceipt, nil)
}

func executePreparationGraphNodePersisted(ctx context.Context, instance graph.GraphInstance, id string, action func(context.Context, graph.NodeTemplate) (graph.NodeReceipt, error), onReceipt func(graph.NodeReceipt), onState func(graph.GraphInstance) error) (graph.GraphInstance, error) {
	runner := graph.Runner{Executor: graph.NodeExecutorFunc(func(ctx context.Context, node graph.NodeTemplate, _ graph.GraphInstance) (graph.NodeReceipt, error) {
		return action(ctx, node)
	}), OnReceipt: onReceipt, OnState: onState}
	return runner.RunUntil(ctx, instance, id)
}

func advancePreparedGraphNodePersisted(ctx context.Context, instance graph.GraphInstance, id string, status graph.NodeStatus, reason string, onReceipt func(graph.NodeReceipt), onState func(graph.GraphInstance) error, artifacts ...string) (graph.GraphInstance, error) {
	return executePreparationGraphNodePersisted(ctx, instance, id, func(_ context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: status,
			StopReason: reason, Artifacts: append([]string(nil), artifacts...),
		}, nil
	}, onReceipt, onState)
}
