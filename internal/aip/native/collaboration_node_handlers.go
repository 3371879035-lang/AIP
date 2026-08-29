package native

import (
	"context"
	"fmt"
	"strings"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/graph"
	"reasonix/internal/event"
)

func (e *runNodeExecutor) collaborationHandlers() map[graph.NodeKind]graph.NodeExecutor {
	return map[graph.NodeKind]graph.NodeExecutor{
		graph.NodeOutcomeCritic:  graph.NodeExecutorFunc(e.executeOutcomeCritic),
		graph.NodeL1Arbitration:  graph.NodeExecutorFunc(e.executeL1Arbitration),
		graph.NodeDiagnose:       graph.NodeExecutorFunc(e.executeDiagnose),
		graph.NodeOutcomeInspect: graph.NodeExecutorFunc(e.executeOutcomeInspect),
		graph.NodeResearch:       graph.NodeExecutorFunc(e.executeOutcomeResearch),
		graph.NodeAskValue:       graph.NodeExecutorFunc(e.executeRecoveryAsk),
		graph.NodeL1Delivery:     graph.NodeExecutorFunc(e.executeL1Delivery),
	}
}

func (e *runNodeExecutor) executeOutcomeCritic(ctx context.Context, node graph.NodeTemplate, _ graph.GraphInstance) (graph.NodeReceipt, error) {
	if e.failedCodeAttempt() && e.publication.Attempt < 2 {
		return e.fallbackOutcomeCritic(node)
	}
	if e.roles.OutcomeCritic != nil {
		contextView := e.roles.L2Context
		if e.failedCodeAttempt() {
			contextView = ""
		}
		record, sessionID, err := e.roles.OutcomeCritic.Review(ctx, e.roles.WorkspaceRoot, e.publication, contextView)
		if err != nil {
			if !adapter.IsBudgetStopError(err) {
				return stoppedReceipt(node, "l2-outcome-critic-error"), err
			}
			// The model call budget is a Host fact, not malformed critic output.
			// Preserve the already-published Harness evidence and continue through
			// the deterministic fallback instead of mislabeling this as a JSON bug.
			return e.fallbackOutcomeCritic(node)
		}
		if err := graph.ValidateL2CriticRecord(record, e.publication); err != nil {
			return stoppedReceipt(node, "l2-outcome-critic-evidence-conflict"), err
		}
		record = graph.ApplyHostFailureOwnership(e.publication, record)
		if err := graph.ValidateL2CriticRecord(record, e.publication); err != nil {
			return stoppedReceipt(node, "l2-outcome-critic-host-ownership-invalid"), err
		}
		e.critic, e.criticSession = record, sessionID
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			OutputHash: graph.HashJSONOrEmpty(e.critic), EvidenceIDs: e.critic.EvidenceIDs,
			Signals: map[string]string{"critic_completed": "true"}, Artifacts: []string{"l2-outcome-critic.json"}}, nil
	}
	return e.fallbackOutcomeCritic(node)
}

func (e *runNodeExecutor) fallbackOutcomeCritic(node graph.NodeTemplate) (graph.NodeReceipt, error) {
	recommendation := "continue_checker"
	if e.publication.StopReason != "harness-verified" {
		recommendation = "retry_l3"
		if e.repeatedFailures > 0 {
			recommendation = "replan_l2"
		}
	}
	assessment := graph.FallbackFailureEvidenceAssessment(e.publication, recommendation)
	if e.failedCodeAttempt() && e.publication.Attempt < 2 && assessment.RepairScope == graph.RepairUnknown {
		// The normal Agent Loop owns one bounded self-correction before AIP asks
		// an isolated diagnosis to justify the final code attempt.
		assessment.RepairScope = graph.RepairLocal
		assessment.RecommendedAction = "retry_l3"
		assessment.CodeChangeRequired = true
		recommendation = "retry_l3"
	}
	// The Host-owned assessment can legitimately redirect a generic retry to a
	// non-code recovery action (for example a missing dependency). Keep the
	// record and its assessment atomic so contract validation never turns that
	// honest diagnosis into an internal graph failure.
	recommendation = assessment.RecommendedAction
	e.critic = graph.L2CriticRecord{
		PublicationHash: graph.HashJSONOrEmpty(e.publication), Targets: []string{"l3_execution", "l2_decomposition"},
		Findings: append([]string(nil), e.publication.Findings...), Recommendation: recommendation,
		EvidenceIDs: append([]string(nil), e.publication.EvidenceIDs...),
		Assessment:  assessment,
	}
	e.critic = graph.ApplyHostFailureOwnership(e.publication, e.critic)
	if err := graph.ValidateL2CriticRecord(e.critic, e.publication); err != nil {
		return stoppedReceipt(node, "l2-outcome-critic-fallback-invalid"), err
	}
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		OutputHash: graph.HashJSONOrEmpty(e.critic), EvidenceIDs: e.critic.EvidenceIDs,
		Signals: map[string]string{"critic_completed": "true"}, Artifacts: []string{"l2-outcome-critic.json"}}, nil
}

func (e *runNodeExecutor) executeL1Arbitration(ctx context.Context, node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	if e.failedCodeAttempt() && e.publication.Attempt >= 2 {
		return e.fallbackL1Arbitration(node, instance)
	}
	if e.roles.L1Arbiter != nil {
		record, sessionID, err := e.roles.L1Arbiter.Arbitrate(ctx, e.roles.WorkspaceRoot, e.publication, e.critic, e.roles.L1Context)
		if err != nil {
			if adapter.IsBudgetStopError(err) {
				e.arbitration = e.applyHostArbitrationGuards(graph.L1ArbitrationRecord{
					PublicationHash: graph.HashJSONOrEmpty(e.publication), CriticHash: graph.HashJSONOrEmpty(e.critic),
					Decision: "stop", Reason: "Host model-call budget ended before L1 could arbitrate recovery; preserve the published failure evidence and issue a deterministic terminal delivery.",
					EvidenceIDs: append([]string(nil), e.publication.EvidenceIDs...),
					Context:     "No additional model call is permitted because the Host budget is exhausted.",
				}, instance)
				return e.finishL1Arbitration(node)
			}
			return stoppedReceipt(node, "l1-arbitration-error"), err
		}
		if err := graph.ValidateArbitrationAgainstEvidence(record, e.publication, e.critic); err != nil {
			return stoppedReceipt(node, "l1-arbitration-evidence-conflict"), err
		}
		e.arbitration, e.arbitrationSession = e.applyHostArbitrationGuards(record, instance), sessionID
		return e.finishL1Arbitration(node)
	}
	return e.fallbackL1Arbitration(node, instance)
}

func (e *runNodeExecutor) fallbackL1Arbitration(node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	proposed := e.critic.Recommendation
	if !graph.ValidArbitrationDecision(proposed) {
		return stoppedReceipt(node, "invalid-l2-recommendation"), fmt.Errorf("invalid L2 recommendation %q", proposed)
	}
	context := fmt.Sprintf("L1-approved decision=%s; attempt=%d; evidence=%v; advisory only.", proposed, e.publication.Attempt, e.publication.EvidenceIDs)
	e.arbitration = graph.L1ArbitrationRecord{
		PublicationHash: graph.HashJSONOrEmpty(e.publication), CriticHash: graph.HashJSONOrEmpty(e.critic),
		Decision: proposed, Reason: "host-bound evidence arbitration", EvidenceIDs: append([]string(nil), e.publication.EvidenceIDs...), Context: context,
	}
	e.arbitration = e.applyHostArbitrationGuards(e.arbitration, instance)
	return e.finishL1Arbitration(node)
}

func (e *runNodeExecutor) failedCodeAttempt() bool {
	return e.publication.Attempt > 0 && (e.publication.StopReason != "harness-verified" || !e.publication.TechnicalPass || !e.publication.ScopeValid)
}

func (e *runNodeExecutor) finishL1Arbitration(node graph.NodeTemplate) (graph.NodeReceipt, error) {
	decision := e.arbitration.Decision
	if decision == "stop" {
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l1-stop",
			OutputHash: graph.HashJSONOrEmpty(e.arbitration), EvidenceIDs: e.arbitration.EvidenceIDs}, fmt.Errorf("L1 arbitration requires stop at attempt %d", e.publication.Attempt)
	}
	e.publishDecisionContext(e.arbitration.Context, e.publishedFeedback)
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		OutputHash: graph.HashJSONOrEmpty(e.arbitration), EvidenceIDs: e.arbitration.EvidenceIDs,
		Signals: map[string]string{decision: "true"}, Artifacts: []string{"l1-arbitration.json"}}, nil
}

func (e *runNodeExecutor) executeDiagnose(ctx context.Context, node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	if node.ID != "l2-replan" {
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed}, nil
	}
	if e.roles.L2Replanner != nil {
		record, sessionID, err := e.roles.L2Replanner.Replan(ctx, e.roles.WorkspaceRoot, e.publication, e.critic, e.arbitration, e.roles.L2Context)
		if err != nil {
			return stoppedReceipt(node, "l2-replan-error"), err
		}
		if err := graph.ValidateL2ReplanRecord(record, e.publication, e.critic, e.arbitration); err != nil {
			return stoppedReceipt(node, "l2-replan-evidence-conflict"), err
		}
		e.replan, e.replanSession = e.applyHostL2RecoveryGuards(record, instance), sessionID
		if e.replan.Action == "stop" {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l2-replan-stop", OutputHash: graph.HashJSONOrEmpty(e.replan), EvidenceIDs: e.replan.EvidenceIDs}, fmt.Errorf("L2 replan requires a new revision: %s", e.replan.Reason)
		}
		e.publishDecisionContext(e.replan.Instructions, e.publishedFeedback)
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, OutputHash: graph.HashJSONOrEmpty(e.replan), EvidenceIDs: e.replan.EvidenceIDs, Signals: map[string]string{e.replan.Action: "true"}, Artifacts: []string{"l2-replan.json"}}, nil
	}
	fallback := graph.L2ReplanRecord{
		PublicationHash: graph.HashJSONOrEmpty(e.publication), CriticHash: graph.HashJSONOrEmpty(e.critic), ArbitrationHash: graph.HashJSONOrEmpty(e.arbitration),
		Action: "retry_l3", Reason: "Host fallback keeps the current cumulative candidate available for one bounded repair.", EvidenceIDs: append([]string(nil), e.publication.EvidenceIDs...),
	}
	fallback = e.applyHostL2RecoveryGuards(fallback, instance)
	e.replan = fallback
	if fallback.Action == "stop" {
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l2-replan-stop", OutputHash: graph.HashJSONOrEmpty(fallback), EvidenceIDs: fallback.EvidenceIDs}, fmt.Errorf("L2 replan cannot enter Builder: %s", fallback.Reason)
	}
	context := strings.TrimSpace(fmt.Sprintf("L2 replan after attempt %d. L1 reason: %s. L2 findings: %s. Bounded alternatives: %s. Frozen task, scope, acceptance, permissions, and success criteria remain unchanged.", e.publication.Attempt, e.arbitration.Reason, strings.Join(e.critic.Findings, "; "), strings.Join(e.critic.Alternatives, "; ")))
	e.publishDecisionContext(context, e.publishedFeedback)
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		OutputHash: graph.HashJSONOrEmpty(struct {
			Context string `json:"context"`
		}{context}), EvidenceIDs: fallback.EvidenceIDs,
		Signals: map[string]string{fallback.Action: "true"}, Artifacts: []string{"l2-replan.json"}}, nil
}

func (e *runNodeExecutor) executeOutcomeInspect(_ context.Context, node graph.NodeTemplate, _ graph.GraphInstance) (graph.NodeReceipt, error) {
	inspection, err := e.inspectOutcome()
	if err != nil {
		return stoppedReceipt(node, "outcome-inspection-no-progress"), err
	}
	e.inspection = inspection
	e.publication.Inspection = &inspection
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		OutputHash: inspection.InputHash, EvidenceIDs: inspection.EvidenceIDs,
		Signals: map[string]string{"inspection_completed": "true"}, Artifacts: []string{"outcome-inspection.json"}}, nil
}

func (e *runNodeExecutor) executeOutcomeResearch(ctx context.Context, node graph.NodeTemplate, _ graph.GraphInstance) (graph.NodeReceipt, error) {
	if node.ID != "outcome-research" || e.roles.OutcomeResearch == nil {
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l1-research-unavailable", EvidenceIDs: e.publication.EvidenceIDs}, fmt.Errorf("L1 requested research but no bounded recovery researcher is available")
	}
	result, err := e.roles.OutcomeResearch.Research(ctx, e.roles.WorkspaceRoot, e.publication, e.critic, e.roles.L1Context)
	if err != nil {
		return stoppedReceipt(node, "l1-research-failed"), err
	}
	e.recoveryResearch, e.recoveryResearchCompleted = result, true
	researchContext := strings.TrimSpace(fmt.Sprintf("L2 recovery research (advisory, sourced, and unable to change frozen authority): %s", stringOrJSON(result.Report.Research)))
	e.roles.L2Context = strings.TrimSpace(e.roles.L2Context + "\n" + researchContext)
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		OutputHash: graph.HashJSONOrEmpty(result.Report), EvidenceIDs: e.publication.EvidenceIDs,
		Signals: map[string]string{"research_completed": "true"}, Artifacts: []string{"outcome-research.json"}}, nil
}

func (e *runNodeExecutor) executeRecoveryAsk(ctx context.Context, node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	if node.ID != "ask-user-recovery" || !e.roles.Interactive || e.roles.Ask == nil {
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l1-ask-user-unavailable", EvidenceIDs: e.publication.EvidenceIDs}, fmt.Errorf("L1 requested user input but no interactive Ask channel is available")
	}
	question, requiresRevision := e.recoveryAskQuestion()
	answers, err := e.roles.Ask(ctx, []event.AskQuestion{question})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 {
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l1-ask-user-unanswered", EvidenceIDs: e.publication.EvidenceIDs}, fmt.Errorf("L1 recovery question was not answered")
	}
	if requiresRevision {
		if answers[0].Selected[0] == "创建新修订后继续" {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l1-user-revision-required", EvidenceIDs: e.publication.EvidenceIDs}, fmt.Errorf("user approved a new revision for the frozen runtime or dependency environment")
		}
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l1-user-requested-stop", EvidenceIDs: e.publication.EvidenceIDs}, fmt.Errorf("user declined a new revision after L1 recovery question")
	}
	if answers[0].Selected[0] != "继续受限修正" {
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l1-user-requested-stop", EvidenceIDs: e.publication.EvidenceIDs}, fmt.Errorf("user requested stop after L1 recovery question")
	}
	if stopReason := e.builderRecoveryStopReason(instance); stopReason != "" {
		return stoppedReceipt(node, stopReason), fmt.Errorf("Host stopped user-approved recovery before Builder: %s", stopReason)
	}
	e.publishDecisionContext("User approved one additional bounded repair attempt. Frozen task, scope, acceptance, permissions, and success criteria remain unchanged.", e.publishedFeedback)
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		EvidenceIDs: e.publication.EvidenceIDs, Signals: map[string]string{"retry_l3": "true"}, Artifacts: []string{"l1-user-recovery.json"}}, nil
}

func (e *runNodeExecutor) executeL1Delivery(ctx context.Context, node graph.NodeTemplate, _ graph.GraphInstance) (graph.NodeReceipt, error) {
	if e.roles.L1Delivery != nil {
		candidate, sessionID, err := e.roles.L1Delivery.Report(ctx, e.roles.WorkspaceRoot, e.publication, e.roles.L1Context)
		if err != nil {
			return stoppedReceipt(node, "l1-delivery-error"), err
		}
		report, downgraded := graph.DowngradeUncorroboratedVerifiedClaims(candidate, e.deliveryClaimEvidence())
		if err := graph.ValidateDeliveryExplanation(report, e.roles.DeliveryContext, e.publication); err != nil {
			return stoppedReceipt(node, "l1-delivery-explanation-invalid"), err
		}
		if err := graph.ValidateClaimSet(report, e.deliveryClaimEvidence()); err != nil {
			return stoppedReceipt(node, "l1-delivery-claimset-invalid"), err
		}
		e.delivery, e.deliverySession = report, sessionID
		signals := map[string]string{"claims_valid": "true"}
		if len(downgraded) > 0 {
			signals["host_downgraded_claims"] = fmt.Sprint(len(downgraded))
			signals["candidate_output_hash"] = graph.HashJSONOrEmpty(candidate)
		}
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			OutputHash: graph.HashJSONOrEmpty(e.delivery), EvidenceIDs: e.delivery.EvidenceIDs,
			Signals: signals, Artifacts: []string{"l1-delivery-report.json"}}, nil
	}
	e.delivery = graph.L1DeliveryReport{
		Claims:      []graph.DeliveryClaim{{Statement: "Harness and Checker produced passing evidence.", Status: graph.ClaimVerified, EvidenceIDs: []string{"harness", "checker"}}},
		EvidenceIDs: []string{"harness", "checker"},
	}
	if err := graph.ValidateClaimSet(e.delivery, e.deliveryClaimEvidence()); err != nil {
		return stoppedReceipt(node, "l1-delivery-claimset-invalid"), err
	}
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		OutputHash: graph.HashJSONOrEmpty(e.delivery), EvidenceIDs: e.delivery.EvidenceIDs,
		Signals: map[string]string{"claims_valid": "true"}, Artifacts: []string{"l1-delivery-report.json"}}, nil
}
