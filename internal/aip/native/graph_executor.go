package native

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/event"
)

type executionPhases interface {
	RunPrecheck(context.Context) (aipruntime.PhaseOutcome, error)
	RunBuilderAttempt(context.Context) (aipruntime.PhaseOutcome, error)
	VerifyAttempt(context.Context) (aipruntime.PhaseOutcome, error)
	RunPostcheck(context.Context) (aipruntime.PhaseOutcome, error)
	PrepareDelivery(context.Context) (aipruntime.ExecutionResult, error)
	Result() aipruntime.ExecutionResult
	SetDecisionContext(string)
	Close()
}

type outcomeCriticPort interface {
	Review(context.Context, string, graph.L3OutcomePublication, string) (graph.L2CriticRecord, string, error)
}

type l1ArbiterPort interface {
	Arbitrate(context.Context, string, graph.L3OutcomePublication, graph.L2CriticRecord, string) (graph.L1ArbitrationRecord, string, error)
}

type l2ReplannerPort interface {
	Replan(context.Context, string, graph.L3OutcomePublication, graph.L2CriticRecord, graph.L1ArbitrationRecord, string) (graph.L2ReplanRecord, string, error)
}

type l1DeliveryPort interface {
	Report(context.Context, string, graph.L3OutcomePublication, string) (graph.L1DeliveryReport, string, error)
}

type outcomeResearchPort interface {
	Research(context.Context, string, graph.L3OutcomePublication, graph.L2CriticRecord, string) (adapter.OutcomeResearchResult, error)
}

type methodWorkPort interface {
	Run(context.Context, string, graph.FrozenTask, graph.WorkPackage, string) (adapter.MethodWorkResult, error)
}

type syntheticMethodWorkRunner struct{}

func (syntheticMethodWorkRunner) Run(_ context.Context, _ string, _ graph.FrozenTask, item graph.WorkPackage, _ string) (adapter.MethodWorkResult, error) {
	evidence := append([]string(nil), item.ContextRefs...)
	if len(evidence) == 0 {
		evidence = append(evidence, item.VerificationRefs...)
	}
	return adapter.MethodWorkResult{
		PackageID: item.ID, Summary: "synthetic fixture completed the bounded read-only work package",
		Artifacts: item.ExpectedArtifacts, EvidenceIDs: evidence, StopReason: "package-complete", SessionID: "synthetic-method-work-" + item.ID,
	}, nil
}

type coupledRolePorts struct {
	OutcomeCritic   outcomeCriticPort
	OutcomeResearch outcomeResearchPort
	L2Replanner     l2ReplannerPort
	L1Arbiter       l1ArbiterPort
	L1Delivery      l1DeliveryPort
	WorkspaceRoot   string
	L2Context       string
	L1Context       string
	DeliveryContext graph.L1DeliveryContext
	Interactive     bool
	Ask             func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error)
	MethodWork      methodWorkPort
	MethodTask      graph.FrozenTask
	MethodPlan      graph.MethodPlan
	MethodContext   string
}

// graphExecutionAdapter maps graph authority nodes onto independently gated
// runtime phases. The proven harness still implements each phase, but it can
// no longer advance to the next phase without GraphRunner scheduling that
// node.
type graphExecutionAdapter struct {
	request                   aipruntime.ExecutionRequest
	precheckRuns              int
	session                   executionPhases
	result                    aipruntime.ExecutionResult
	requireManualDelivery     bool
	outcomeReviewRequired     bool
	decisionContext           string
	publishedFeedback         *aipruntime.FailureEvidence
	repairSessionReady        bool
	publication               graph.L3OutcomePublication
	critic                    graph.L2CriticRecord
	arbitration               graph.L1ArbitrationRecord
	replan                    graph.L2ReplanRecord
	delivery                  graph.L1DeliveryReport
	recoveryResearch          adapter.OutcomeResearchResult
	recoveryResearchCompleted bool
	inspection                graph.OutcomeInspectionReceipt
	inspectionCounts          map[int]int
	inspectionInputs          map[string]struct{}
	roles                     coupledRolePorts
	previousFingerprint       string
	repeatedFailures          int
	lastBuilderSession        string
	criticSession             string
	arbitrationSession        string
	replanSession             string
	deliverySession           string
	reservedAttempt           *graph.BuilderAttemptReservation
	methodWorkResults         map[string]adapter.MethodWorkResult
}

func newGraphExecutionAdapter(request aipruntime.ExecutionRequest, roles ...coupledRolePorts) *graphExecutionAdapter {
	// Verifier and Critic have already produced frozen artifacts before the
	// execution session. They cannot be invoked again from the legacy harness.
	request.Verifier = nil
	request.Critic = nil
	request.OnNode = nil
	aipruntime.EnsureExecutionAttemptState(&request)
	adapter := &graphExecutionAdapter{requireManualDelivery: request.RequireManualDelivery, outcomeReviewRequired: request.OutcomeReviewRequired, decisionContext: request.DecisionContext}
	request.DecisionContextProvider = func() string { return adapter.decisionContext }
	request.FeedbackProvider = func(_ *aipruntime.FailureEvidence) *aipruntime.FailureEvidence { return adapter.publishedFeedback }
	request.AttemptReservationProvider = adapter.consumeBuilderAttempt
	adapter.request = request
	adapter.session = aipruntime.NewExecutionSession(request)
	if len(roles) > 0 {
		adapter.roles = roles[0]
	}
	return adapter
}

func (e *graphExecutionAdapter) publishDecisionContext(value string, feedback *aipruntime.FailureEvidence) {
	e.decisionContext = value
	e.publishedFeedback = feedback
	if e.session != nil {
		e.session.SetDecisionContext(value)
	}
}

func (e *graphExecutionAdapter) Close() {
	if e.session != nil {
		e.session.Close()
	}
}

func (e *graphExecutionAdapter) Execute(ctx context.Context, node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	if node.WorkPackageID != "" && !strings.HasPrefix(node.WorkPackageID, "method-plan:") {
		return e.executeMethodWorkPackage(ctx, node)
	}
	if state, ok := instance.State["outcome-research"]; ok && state.Iterations > 0 && state.Signals["research_completed"] == "true" {
		e.recoveryResearchCompleted = true
	}
	needsExecutionSession := node.Kind == graph.NodePrecheck || node.Kind == graph.NodeBuilder || node.Kind == graph.NodeHarness || node.Kind == graph.NodeChecker || node.Kind == graph.NodeDeliver
	if needsExecutionSession && e.session == nil {
		return stoppedReceipt(node, "execution-session-missing"), fmt.Errorf("execution session is missing")
	}
	switch node.Kind {
	case graph.NodePrecheck:
		if stopReason := e.builderRecoveryStopReason(instance); stopReason != "" {
			return stoppedReceipt(node, stopReason), fmt.Errorf("Host stopped recovery before precheck: %s", stopReason)
		}
		if e.precheckRuns > 0 {
			if e.repairSessionReady {
				e.repairSessionReady = false
				e.precheckRuns++
				return graph.NodeReceipt{
					NodeID: node.ID, Role: node.Role, Status: graph.Passed,
					Signals:    map[string]string{"precheck_passed": "true", "repair_session_preserved": "true"},
					StopReason: "existing-isolated-repair-session-revalidated",
					Artifacts:  []string{"precheck-commands.json", "assertion-bundle.json"},
				}, nil
			}
			if _, nativeSession := e.session.(*aipruntime.ExecutionSession); nativeSession {
				e.session.Close()
				e.session = aipruntime.NewExecutionSession(e.request)
			}
		}
		e.precheckRuns++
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
			return stoppedReceipt(node, "builder-attempts-exhausted"), fmt.Errorf("Builder attempt ledger is exhausted")
		}
		e.reservedAttempt = &reservation
		outcome, err := e.session.RunBuilderAttempt(ctx)
		_, nativeSession := e.session.(*aipruntime.ExecutionSession)
		if e.reservedAttempt != nil && nativeSession {
			e.reservedAttempt = nil
			if err == nil {
				err = errors.New("runtime did not consume the GraphRunner Builder reservation")
			}
		} else if !nativeSession {
			// Test and compatibility phase ports model an already completed
			// Activity; the GraphRunner reservation is still authoritative.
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
				Signals:    map[string]string{"needs_l2_critic": "true", "builder_failure": "true"},
				StopReason: reason,
				Artifacts:  []string{fmt.Sprintf("attempt-%d-worker.jsonl", outcome.Attempt)},
			}, nil
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals:   map[string]string{"attempt": fmt.Sprintf("%d", outcome.Attempt), "builder_succeeded": "true"},
			Artifacts: []string{fmt.Sprintf("attempt-%d-worker.jsonl", outcome.Attempt)},
		}, nil

	case graph.NodeHarness:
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
			return stoppedReceipt(node, "harness-evidence-insufficient"), fmt.Errorf("harness evidence is insufficient")
		}
		e.publishOutcome(outcome, "harness-verified", instance)
		if e.reviewVerifiedOutcome() {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
				Signals: map[string]string{"verified": "true", "needs_l2_critic": "true"}, Artifacts: []string{fmt.Sprintf("attempt-%d-commands.json", outcome.Attempt)}}, nil
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			Signals:   map[string]string{"verified": "true", "checker_ready": "true"},
			Artifacts: []string{fmt.Sprintf("attempt-%d-commands.json", outcome.Attempt)},
		}, nil

	case graph.NodeChecker:
		outcome, err := e.session.RunPostcheck(ctx)
		if err != nil {
			e.captureResult()
			return stoppedReceipt(node, phaseStop(outcome, err)), err
		}
		if outcome.NeedsRepair {
			e.repairSessionReady = true
			e.publishOutcome(outcome, "checker-requested-repair", instance)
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
		e.publication.CheckerVerdict = "pass"
		e.publication.EvidenceIDs = appendUniqueEvidence(e.publication.EvidenceIDs, "checker")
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

	case graph.NodeOutcomeCritic:
		if e.roles.OutcomeCritic != nil {
			record, sessionID, err := e.roles.OutcomeCritic.Review(ctx, e.roles.WorkspaceRoot, e.publication, e.roles.L2Context)
			if err != nil {
				return stoppedReceipt(node, "l2-outcome-critic-error"), err
			}
			if err := graph.ValidateL2CriticRecord(record, e.publication); err != nil {
				return stoppedReceipt(node, "l2-outcome-critic-evidence-conflict"), err
			}
			e.critic = record
			e.criticSession = sessionID
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
				OutputHash: graph.HashJSONOrEmpty(e.critic), EvidenceIDs: e.critic.EvidenceIDs,
				Signals: map[string]string{"critic_completed": "true"}, Artifacts: []string{"l2-outcome-critic.json"}}, nil
		}
		publicationHash := graph.HashJSONOrEmpty(e.publication)
		recommendation := "continue_checker"
		if e.publication.StopReason != "harness-verified" {
			recommendation = "retry_l3"
			if e.repeatedFailures > 0 {
				recommendation = "replan_l2"
			}
		}
		e.critic = graph.L2CriticRecord{PublicationHash: publicationHash,
			Targets:  []string{"l3_execution", "l2_decomposition"},
			Findings: append([]string(nil), e.publication.Findings...), Recommendation: recommendation,
			EvidenceIDs: append([]string(nil), e.publication.EvidenceIDs...),
			Assessment:  graph.FallbackFailureEvidenceAssessment(e.publication, recommendation)}
		if err := graph.ValidateL2CriticRecord(e.critic, e.publication); err != nil {
			return stoppedReceipt(node, "l2-outcome-critic-fallback-invalid"), err
		}
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			OutputHash: graph.HashJSONOrEmpty(e.critic), EvidenceIDs: e.critic.EvidenceIDs,
			Signals: map[string]string{"critic_completed": "true"}, Artifacts: []string{"l2-outcome-critic.json"}}, nil

	case graph.NodeL1Arbitration:
		if e.roles.L1Arbiter != nil {
			record, sessionID, err := e.roles.L1Arbiter.Arbitrate(ctx, e.roles.WorkspaceRoot, e.publication, e.critic, e.roles.L1Context)
			if err != nil {
				return stoppedReceipt(node, "l1-arbitration-error"), err
			}
			if err := graph.ValidateArbitrationAgainstEvidence(record, e.publication, e.critic); err != nil {
				return stoppedReceipt(node, "l1-arbitration-evidence-conflict"), err
			}
			e.arbitration = record
			e.arbitrationSession = sessionID
			e.arbitration = e.applyHostArbitrationGuards(e.arbitration, instance)
			decision := e.arbitration.Decision
			if decision == "stop" {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l1-" + decision,
					OutputHash: graph.HashJSONOrEmpty(e.arbitration), EvidenceIDs: e.arbitration.EvidenceIDs}, fmt.Errorf("L1 arbitration requires %s", decision)
			}
			e.publishDecisionContext(e.arbitration.Context, e.publishedFeedback)
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
				OutputHash: graph.HashJSONOrEmpty(e.arbitration), EvidenceIDs: e.arbitration.EvidenceIDs,
				Signals: map[string]string{decision: "true"}, Artifacts: []string{"l1-arbitration.json"}}, nil
		}
		proposed := e.critic.Recommendation
		if !graph.ValidArbitrationDecision(proposed) {
			return stoppedReceipt(node, "invalid-l2-recommendation"), fmt.Errorf("invalid L2 recommendation %q", proposed)
		}
		criticHash := graph.HashJSONOrEmpty(e.critic)
		context := fmt.Sprintf("L1-approved decision=%s; attempt=%d; evidence=%v; advisory only.", proposed, e.publication.Attempt, e.publication.EvidenceIDs)
		e.arbitration = graph.L1ArbitrationRecord{PublicationHash: graph.HashJSONOrEmpty(e.publication), CriticHash: criticHash,
			Decision: proposed, Reason: "host-bound evidence arbitration", EvidenceIDs: append([]string(nil), e.publication.EvidenceIDs...), Context: context}
		e.arbitration = e.applyHostArbitrationGuards(e.arbitration, instance)
		decision := e.arbitration.Decision
		if decision == "stop" {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l1-" + decision,
				OutputHash: graph.HashJSONOrEmpty(e.arbitration), EvidenceIDs: e.arbitration.EvidenceIDs}, fmt.Errorf("L1 arbitration requires %s at attempt %d", decision, e.publication.Attempt)
		}
		e.publishDecisionContext(e.arbitration.Context, e.publishedFeedback)
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			OutputHash: graph.HashJSONOrEmpty(e.arbitration), EvidenceIDs: e.arbitration.EvidenceIDs,
			Signals: map[string]string{decision: "true"}, Artifacts: []string{"l1-arbitration.json"}}, nil

	case graph.NodeDiagnose:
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
			e.replan = record
			e.replanSession = sessionID
			e.replan = e.applyHostL2RecoveryGuards(e.replan, instance)
			if e.replan.Action == "stop" {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l2-replan-stop", OutputHash: graph.HashJSONOrEmpty(e.replan), EvidenceIDs: e.replan.EvidenceIDs}, fmt.Errorf("L2 replan requires a new revision: %s", e.replan.Reason)
			}
			e.publishDecisionContext(e.replan.Instructions, e.publishedFeedback)
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, OutputHash: graph.HashJSONOrEmpty(e.replan), EvidenceIDs: e.replan.EvidenceIDs, Signals: map[string]string{e.replan.Action: "true"}, Artifacts: []string{"l2-replan.json"}}, nil
		}
		fallback := graph.L2ReplanRecord{PublicationHash: graph.HashJSONOrEmpty(e.publication), CriticHash: graph.HashJSONOrEmpty(e.critic), ArbitrationHash: graph.HashJSONOrEmpty(e.arbitration), Action: "retry_l3", Reason: "Host fallback keeps the current cumulative candidate available for one bounded repair.", EvidenceIDs: append([]string(nil), e.publication.EvidenceIDs...)}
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

	case graph.NodeOutcomeInspect:
		inspection, err := e.inspectOutcome()
		if err != nil {
			return stoppedReceipt(node, "outcome-inspection-no-progress"), err
		}
		e.inspection = inspection
		e.publication.Inspection = &inspection
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			OutputHash: inspection.InputHash, EvidenceIDs: inspection.EvidenceIDs,
			Signals: map[string]string{"inspection_completed": "true"}, Artifacts: []string{"outcome-inspection.json"}}, nil

	case graph.NodeResearch:
		if node.ID != "outcome-research" || e.roles.OutcomeResearch == nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "l1-research-unavailable", EvidenceIDs: e.publication.EvidenceIDs}, fmt.Errorf("L1 requested research but no bounded recovery researcher is available")
		}
		result, err := e.roles.OutcomeResearch.Research(ctx, e.roles.WorkspaceRoot, e.publication, e.critic, e.roles.L1Context)
		if err != nil {
			return stoppedReceipt(node, "l1-research-failed"), err
		}
		e.recoveryResearch = result
		e.recoveryResearchCompleted = true
		researchContext := strings.TrimSpace(fmt.Sprintf("L2 recovery research (advisory, sourced, and unable to change frozen authority): %s", stringOrJSON(result.Report.Research)))
		e.roles.L2Context = strings.TrimSpace(e.roles.L2Context + "\n" + researchContext)
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			OutputHash: graph.HashJSONOrEmpty(result.Report), EvidenceIDs: e.publication.EvidenceIDs,
			Signals: map[string]string{"research_completed": "true"}, Artifacts: []string{"outcome-research.json"}}, nil

	case graph.NodeAskValue:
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
		context := "User approved one additional bounded repair attempt. Frozen task, scope, acceptance, permissions, and success criteria remain unchanged."
		if stopReason := e.builderRecoveryStopReason(instance); stopReason != "" {
			return stoppedReceipt(node, stopReason), fmt.Errorf("Host stopped user-approved recovery before Builder: %s", stopReason)
		}
		e.publishDecisionContext(context, e.publishedFeedback)
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			EvidenceIDs: e.publication.EvidenceIDs, Signals: map[string]string{"retry_l3": "true"}, Artifacts: []string{"l1-user-recovery.json"}}, nil

	case graph.NodeL1Delivery:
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
			e.delivery = report
			e.deliverySession = sessionID
			signals := map[string]string{"claims_valid": "true"}
			if len(downgraded) > 0 {
				signals["host_downgraded_claims"] = fmt.Sprint(len(downgraded))
				signals["candidate_output_hash"] = graph.HashJSONOrEmpty(candidate)
			}
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
				OutputHash: graph.HashJSONOrEmpty(e.delivery), EvidenceIDs: e.delivery.EvidenceIDs,
				Signals: signals, Artifacts: []string{"l1-delivery-report.json"}}, nil
		}
		e.delivery = graph.L1DeliveryReport{Claims: []graph.DeliveryClaim{{Statement: "Harness and Checker produced passing evidence.", Status: graph.ClaimVerified, EvidenceIDs: []string{"harness", "checker"}}}, EvidenceIDs: []string{"harness", "checker"}}
		if err := graph.ValidateClaimSet(e.delivery, e.deliveryClaimEvidence()); err != nil {
			return stoppedReceipt(node, "l1-delivery-claimset-invalid"), err
		}
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			OutputHash: graph.HashJSONOrEmpty(e.delivery), EvidenceIDs: e.delivery.EvidenceIDs,
			Signals: map[string]string{"claims_valid": "true"}, Artifacts: []string{"l1-delivery-report.json"}}, nil

	default:
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed}, nil
	}
}

func (e *graphExecutionAdapter) executeMethodWorkPackage(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
	if e.roles.MethodWork == nil {
		return stoppedReceipt(node, "method-work-runner-unavailable"), errors.New("method work runner is unavailable")
	}
	var item graph.WorkPackage
	found := false
	for _, candidate := range e.roles.MethodPlan.WorkPackages {
		if candidate.ID == node.WorkPackageID {
			item, found = candidate, true
			break
		}
	}
	if !found || !item.ReadOnly() {
		return stoppedReceipt(node, "method-work-package-invalid"), fmt.Errorf("method work package %q is not an authorized read-only package", node.WorkPackageID)
	}
	result, err := e.roles.MethodWork.Run(ctx, e.roles.WorkspaceRoot, e.roles.MethodTask, item, e.roles.MethodContext)
	if err != nil {
		return stoppedReceipt(node, "method-work-failed"), err
	}
	if e.methodWorkResults == nil {
		e.methodWorkResults = map[string]adapter.MethodWorkResult{}
	}
	e.methodWorkResults[item.ID] = result
	status := graph.Passed
	if result.StopReason != "package-complete" {
		status = graph.Blocked
	}
	receipt := graph.NodeReceipt{
		NodeID: node.ID, Role: node.Role, Status: status, StopReason: result.StopReason,
		OutputHash: graph.HashJSONOrEmpty(result), EvidenceIDs: append([]string(nil), result.EvidenceIDs...),
		Signals:   map[string]string{"method_package": item.ID, "method_package_complete": fmt.Sprint(status == graph.Passed)},
		Artifacts: []string{"method-work-" + item.ID + ".json"},
	}
	if status != graph.Passed {
		return receipt, fmt.Errorf("method work package %s stopped: %s", item.ID, result.StopReason)
	}
	return receipt, nil
}

func (e *graphExecutionAdapter) consumeBuilderAttempt(_ string) (graph.BuilderAttemptReservation, bool) {
	if e.reservedAttempt == nil {
		return graph.BuilderAttemptReservation{}, false
	}
	reservation := *e.reservedAttempt
	e.reservedAttempt = nil
	return reservation, true
}

func (e *graphExecutionAdapter) deliveryClaimEvidence() []graph.ClaimEvidence {
	return []graph.ClaimEvidence{
		{ID: "harness", Kind: "harness", SupportsVerified: e.publication.TechnicalPass},
		{ID: "checker", Kind: "checker", SupportsVerified: e.publication.CheckerVerdict == "pass"},
	}
}

func appendUniqueEvidence(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func (e *graphExecutionAdapter) reviewVerifiedOutcome() bool {
	// Complex tasks require one post-Harness responsibility review. A4 is
	// always complex from the delivery perspective and also enters this path.
	return e.outcomeReviewRequired
}

func (e *graphExecutionAdapter) publishOutcome(outcome aipruntime.PhaseOutcome, reason string, instance graph.GraphInstance) {
	publication := graph.L3OutcomePublication{
		TaskHash: instance.FrozenTaskHash, RevisionHash: instance.RevisionHash,
		Attempt: outcome.Attempt, MethodSummary: boundedRoleEvidence(e.decisionContext, 16*1024), StopReason: reason, EvidenceIDs: []string{"harness"}, TechnicalPass: outcome.Passed,
		ProjectPaths: contract.NormalizeStrings(append(append(append([]string{}, e.request.AuthorityScope.ReadPaths...), e.request.AuthorityScope.WritePaths...), e.request.AuthorityScope.CreatePaths...)),
	}
	if evidence := outcome.Evidence; evidence != nil {
		publication.PatchHash = evidence.PatchSHA256
		publication.CanonicalDiff = evidence.CanonicalDiff
		publication.DiffTruncated = evidence.DiffTruncated
		publication.ChangedPaths = append([]string(nil), evidence.ChangedPaths...)
		publication.WorkerChangedPaths = append([]string(nil), evidence.WorkerChangedPaths...)
		publication.AcceptancePaths = append([]string(nil), evidence.AcceptancePaths...)
		publication.ScopeValid = evidence.ScopeValid
		publication.ScopeFindings = append([]string(nil), evidence.ScopeFindings...)
		publication.CheckerVerdict = evidence.CheckerVerdict
		publication.TechnicalPass = outcome.Passed || evidence.TechnicalPass
		publication.FailureFingerprint = evidence.FailureFingerprint
		publication.CandidateCheckpoint = evidence.CandidateCheckpoint
		publication.TargetLifecycle = append([]graph.TargetLifecycle(nil), evidence.TargetLifecycle...)
		publication.Findings = append(publication.Findings, evidence.ScopeFindings...)
		if evidence.StopReason != "" {
			publication.StopReason = evidence.StopReason
		}
		for _, command := range evidence.Commands {
			publication.Commands = append(publication.Commands, graph.PublicCommandEvidence{
				ID: command.ID, ExitCode: command.ExitCode, TimedOut: command.TimedOut, DurationMS: command.DurationMS,
				Stdout: command.Stdout, Stderr: command.Stderr, RuntimeEnvironment: command.RuntimeEnvironment,
			})
		}
		for _, observed := range evidence.Observations {
			publication.Observations = append(publication.Observations, graph.PublicObservationEvidence{
				PlanID: observed.PlanID, Target: string(observed.Target), Observer: observed.Observer, ObserverVersion: observed.ObserverVersion,
				Status: string(observed.Status), Passed: observed.Passed, ManualReview: observed.ManualReview,
				CaseCount: observed.CaseCount, PassedCaseCount: observed.PassedCaseCount, StopReason: observed.StopReason,
			})
		}
		if evidence.CheckerVerdict != "" {
			publication.Findings = append(publication.Findings, "checker:"+evidence.CheckerVerdict)
		}
	}
	if reason != "harness-verified" && publication.FailureFingerprint != "" {
		if publication.FailureFingerprint == e.previousFingerprint {
			e.repeatedFailures++
			publication.Findings = append(publication.Findings, "repeated-failure-fingerprint")
		} else {
			e.repeatedFailures = 0
		}
		e.previousFingerprint = publication.FailureFingerprint
	}
	publication.Findings = contract.NormalizeStrings(publication.Findings)
	e.publication = publication
	if reason != "harness-verified" {
		e.publishedFeedback = &aipruntime.FailureEvidence{StopReason: reason, Fingerprint: publication.FailureFingerprint, Findings: append([]string(nil), publication.Findings...)}
	}
}

func (e *graphExecutionAdapter) guardNoProgressDecision(decision string) string {
	if decision == "continue_checker" && e.publication.CheckerVerdict != "" && e.publication.CheckerVerdict != "pass" {
		decision = "retry_l3"
	}
	if e.repeatedFailures >= 2 && decision != "ask_user" && decision != "stop" {
		return "stop"
	}
	if e.repeatedFailures == 1 && decision == "retry_l3" {
		return "replan_l2"
	}
	return decision
}

func (e *graphExecutionAdapter) applyHostArbitrationGuards(record graph.L1ArbitrationRecord, instance graph.GraphInstance) graph.L1ArbitrationRecord {
	proposed := record.Decision
	decision := e.guardNoProgressDecision(proposed)
	overrideReason := ""
	if decision != proposed {
		switch {
		case e.repeatedFailures >= 2:
			overrideReason = "Host stopped the task after the same failure fingerprint repeated without progress."
		case e.repeatedFailures == 1 && proposed == "retry_l3":
			overrideReason = "Host requires L2 replanning because the same failure fingerprint repeated once."
		case proposed == "continue_checker":
			overrideReason = "Host rejected Checker continuation because the published Checker verdict is not pass."
		default:
			overrideReason = "Host replaced the proposed action to enforce the frozen recovery policy."
		}
	}
	if decision == "retry_l3" || decision == "replan_l2" {
		if replacement, reason := e.nonCodeRecoveryAction(); replacement != "" {
			decision = replacement
			overrideReason = reason
		}
	}
	if decision == "research" {
		if replacement, reason := e.runtimeAuthorityRecoveryAction(); replacement != "" {
			decision = replacement
			overrideReason = reason
		}
	}
	if decision == "inspect_runtime" {
		if stopReason := e.outcomeInspectionStopReason(); stopReason != "" {
			decision = "stop"
			overrideReason = "Host stopped recovery because the requested read-only outcome inspection has no new permitted evidence: " + stopReason
		}
	}
	if decision == "retry_l3" || decision == "replan_l2" {
		if stopReason := e.builderRecoveryStopReason(instance); stopReason != "" {
			decision = "stop"
			overrideReason = "Host stopped the task before another Builder entry: " + stopReason
		}
	}
	if !e.recoveryResearchCompleted && runtimeCapabilityGap(e.publication) && (decision == "retry_l3" || decision == "replan_l2") {
		decision = "ask_user"
		overrideReason = "Host requires a user-approved frozen task revision before changing or researching the selected runtime or dependency environment."
	}
	if overrideReason == "" {
		record.Decision = decision
		return record
	}
	record.ProposedDecision = proposed
	record.Decision = decision
	record.Reason = overrideReason
	record.HostOverrideReason = overrideReason
	record.Context = fmt.Sprintf("Host-enforced decision=%s; attempt=%d; evidence=%v.", decision, e.publication.Attempt, e.publication.EvidenceIDs)
	return record
}

// applyHostL2RecoveryGuards makes L2's bounded recovery action obey the same
// attempt and evidence policy as L1. Replanning never gets a separate route
// around the monotonic Builder ledger.
func (e *graphExecutionAdapter) applyHostL2RecoveryGuards(record graph.L2ReplanRecord, instance graph.GraphInstance) graph.L2ReplanRecord {
	proposed := record.Action
	action := proposed
	overrideReason := ""
	if action == "retry_l3" {
		if replacement, reason := e.nonCodeRecoveryAction(); replacement != "" {
			action = replacement
			overrideReason = reason
		}
	}
	if action == "research" {
		if replacement, reason := e.runtimeAuthorityRecoveryAction(); replacement != "" {
			action = replacement
			overrideReason = reason
		}
	}
	if action == "inspect_runtime" {
		if stopReason := e.outcomeInspectionStopReason(); stopReason != "" {
			action = "stop"
			overrideReason = "Host stopped recovery because the requested read-only outcome inspection has no new permitted evidence: " + stopReason
		}
	}
	if action == "retry_l3" {
		if stopReason := e.builderRecoveryStopReason(instance); stopReason != "" {
			action = "stop"
			overrideReason = "Host stopped the task before another Builder entry: " + stopReason
		}
	}
	if overrideReason == "" {
		record.Action = action
		return record
	}
	record.ProposedAction = proposed
	record.Action = action
	record.Reason = overrideReason
	record.HostOverrideReason = overrideReason
	if action != "retry_l3" {
		record.Instructions = ""
	}
	return record
}

// nonCodeRecoveryAction denies a Builder entry when the Critic has published a
// sufficient non-code diagnosis, or first asks the Host to reconstruct missing
// discriminating evidence. It deliberately does not turn model assessment into
// a Harness fact; the resulting action remains auditable in the L1/L2 record.
func (e *graphExecutionAdapter) nonCodeRecoveryAction() (string, string) {
	assessment := e.critic.Assessment
	if assessment == nil || assessment.CodeChangeRequired {
		return "", ""
	}
	if !assessment.EvidenceSufficient || assessment.RecommendedAction == "inspect_runtime" {
		return "inspect_runtime", "Host requires one read-only outcome inspection before a code change because the L2 Critic identified an unresolved non-code evidence gap."
	}
	switch assessment.FailureClass {
	case graph.FailureDependency, graph.FailurePlatform:
		return "ask_user", "Host rejected another code change because the published failure assessment identifies a runtime capability or dependency problem that requires a user-approved frozen task revision."
	case graph.FailureRuntimePath:
		return "inspect_runtime", "Host requires runtime-path evidence inspection before authorizing a code change."
	case graph.FailureUserValue:
		return "ask_user", "Host requires a user value decision before authorizing a code change."
	case graph.FailureAcceptance:
		return "stop", "Host stopped recovery because the published failure assessment identifies frozen acceptance rather than an L3 code defect."
	default:
		return "stop", "Host stopped recovery because the published failure assessment does not justify another code change."
	}
}

// runtimeAuthorityRecoveryAction prevents an L1 or L2 request for generic
// research from becoming a silent environment change. A frozen task that does
// not authorize dependency or platform changes has no legal automatic repair
// path for those failures; the user must create a new revision first.
func (e *graphExecutionAdapter) runtimeAuthorityRecoveryAction() (string, string) {
	if e.runtimeAuthorityAssessment() == nil {
		return "", ""
	}
	return "ask_user", "Host requires a user-approved frozen task revision before changing or researching the runtime or dependency environment."
}

func (e *graphExecutionAdapter) recoveryAskQuestion() (event.AskQuestion, bool) {
	if e.runtimeAuthorityAssessment() != nil {
		return event.AskQuestion{
			ID:     "aip-recovery-choice",
			Header: "AIP 运行环境需要决定",
			Prompt: "Harness 已确认当前冻结环境缺少运行所需的依赖或平台能力；当前任务不允许安装依赖、切换运行时或改变环境。是否创建新修订，明确授权 AIP 处理该环境问题？",
			Options: []event.AskOption{
				{Label: "创建新修订后继续", Description: "当前运行会停止；新修订需要重新冻结范围、验收和运行环境后才可执行。"},
				{Label: "停止并人工复核", Description: "不改动冻结环境；保留候选、日志和证据供之后决定。"},
			},
		}, true
	}
	return event.AskQuestion{
		ID:     "aip-recovery-choice",
		Header: "AIP 下一步",
		Prompt: "当前冻结目标、范围和验收不变。是否按 L1/L2 的受限修正建议再试一次？",
		Options: []event.AskOption{
			{Label: "继续受限修正", Description: "只在已批准范围内再尝试一次，并继续使用真实验证。"},
			{Label: "停止并人工复核", Description: "不再自动修改；保留证据，之后可提出新需求修订。"},
		},
	}, false
}

func (e *graphExecutionAdapter) runtimeAuthorityAssessment() *graph.FailureEvidenceAssessment {
	assessment := e.critic.Assessment
	if assessment == nil {
		assessment = graph.FallbackFailureEvidenceAssessment(e.publication, "retry_l3")
	}
	if assessment == nil || !assessment.EvidenceSufficient || assessment.CodeChangeRequired {
		return nil
	}
	switch assessment.FailureClass {
	case graph.FailureDependency, graph.FailurePlatform:
		return assessment
	default:
		return nil
	}
}

func (e *graphExecutionAdapter) builderRecoveryStopReason(instance graph.GraphInstance) string {
	if e.request.AttemptLedger != nil && e.request.AttemptLedger.Remaining() == 0 {
		return "builder-attempt-limit-exhausted"
	}
	if e.request.AttemptLedger == nil && e.publication.Attempt >= 3 {
		return "builder-attempt-limit-exhausted"
	}
	for _, node := range instance.Template.Nodes {
		if node.ID != "builder" || node.Loop == nil {
			continue
		}
		if state, ok := instance.State[node.ID]; ok && state.Iterations >= node.Loop.MaxIterations {
			return "builder-loop-capacity-exhausted"
		}
	}
	return ""
}

const maxOutcomeInspectionsPerAttempt = 2

func (e *graphExecutionAdapter) outcomeInspectionInputHash() string {
	return graph.HashJSONOrEmpty(struct {
		Attempt            int                                      `json:"attempt"`
		FailureFingerprint string                                   `json:"failure_fingerprint"`
		StopReason         string                                   `json:"stop_reason"`
		PatchHash          string                                   `json:"patch_hash"`
		Checkpoint         *graph.PublicCandidateCheckpointEvidence `json:"checkpoint,omitempty"`
		TargetLifecycle    []graph.TargetLifecycle                  `json:"target_lifecycle,omitempty"`
		Commands           []graph.PublicCommandEvidence            `json:"commands,omitempty"`
	}{
		Attempt: e.publication.Attempt, FailureFingerprint: e.publication.FailureFingerprint,
		StopReason: e.publication.StopReason, PatchHash: e.publication.PatchHash,
		Checkpoint:      e.publication.CandidateCheckpoint,
		TargetLifecycle: append([]graph.TargetLifecycle(nil), e.publication.TargetLifecycle...),
		Commands:        append([]graph.PublicCommandEvidence(nil), e.publication.Commands...),
	})
}

func (e *graphExecutionAdapter) outcomeInspectionStopReason() string {
	inputHash := e.outcomeInspectionInputHash()
	if inputHash == "" {
		return "outcome-inspection-input-unavailable"
	}
	if e.inspectionCounts != nil && e.inspectionCounts[e.publication.Attempt] >= maxOutcomeInspectionsPerAttempt {
		return "outcome-inspection-limit-exhausted"
	}
	if e.inspectionInputs != nil {
		if _, seen := e.inspectionInputs[inputHash]; seen {
			return "outcome-inspection-no-progress"
		}
	}
	return ""
}

func (e *graphExecutionAdapter) inspectOutcome() (graph.OutcomeInspectionReceipt, error) {
	if stopReason := e.outcomeInspectionStopReason(); stopReason != "" {
		return graph.OutcomeInspectionReceipt{}, fmt.Errorf("%s", stopReason)
	}
	inputHash := e.outcomeInspectionInputHash()
	receipt := graph.OutcomeInspectionReceipt{
		Attempt:         e.publication.Attempt,
		InputHash:       inputHash,
		Checkpoint:      e.publication.CandidateCheckpoint,
		TargetLifecycle: append([]graph.TargetLifecycle(nil), e.publication.TargetLifecycle...),
		Commands:        append([]graph.PublicCommandEvidence(nil), e.publication.Commands...),
		EvidenceIDs:     append([]string(nil), e.publication.EvidenceIDs...),
	}
	if e.request.CandidateStore != nil {
		if checkpoint, ok := e.request.CandidateStore.Current(); ok {
			hostCheckpoint := publicCandidateCheckpoint(checkpoint)
			if receipt.Checkpoint != nil && graph.HashJSONOrEmpty(*receipt.Checkpoint) != graph.HashJSONOrEmpty(hostCheckpoint) {
				receipt.Findings = append(receipt.Findings, "Published checkpoint metadata does not match the Host-retained cumulative candidate.")
			} else {
				receipt.Findings = append(receipt.Findings, "Published checkpoint metadata matches the Host-retained cumulative candidate.")
			}
			receipt.Checkpoint = &hostCheckpoint
			receipt.TargetLifecycle = append([]graph.TargetLifecycle(nil), hostCheckpoint.TargetLifecycle...)
		}
	}
	if receipt.Checkpoint == nil {
		receipt.Findings = append(receipt.Findings, "No retained cumulative candidate checkpoint was published for this failure.")
	} else {
		receipt.Findings = append(receipt.Findings, fmt.Sprintf("Candidate checkpoint from attempt %d retains cumulative patch hash %s.", receipt.Checkpoint.Attempt, receipt.Checkpoint.CumulativePatchSHA256))
	}
	for _, target := range receipt.TargetLifecycle {
		receipt.Findings = append(receipt.Findings, fmt.Sprintf("Target %s is %s at baseline and %s after the candidate.", target.Path, target.BaselineStatus, target.CurrentStatus))
	}
	for _, command := range receipt.Commands {
		if command.Stdout != "" || command.Stderr != "" {
			receipt.Findings = append(receipt.Findings, fmt.Sprintf("Command %s preserves public stdout=%t and stderr=%t.", command.ID, command.Stdout != "", command.Stderr != ""))
		}
		if environment := command.RuntimeEnvironment; environment != nil {
			if environment.InspectVerified {
				receipt.Findings = append(receipt.Findings, fmt.Sprintf("Command %s has an inspect-verified runtime environment receipt for %s.", command.ID, environment.WorkingDirectory))
			} else {
				receipt.Findings = append(receipt.Findings, fmt.Sprintf("Command %s has a runtime environment receipt without verified mount inspection.", command.ID))
			}
		}
	}
	if len(receipt.Findings) == 0 {
		receipt.Findings = append(receipt.Findings, "Host found no additional public checkpoint, lifecycle, command, or runtime environment evidence.")
	}
	if e.inspectionCounts == nil {
		e.inspectionCounts = make(map[int]int)
	}
	if e.inspectionInputs == nil {
		e.inspectionInputs = make(map[string]struct{})
	}
	e.inspectionCounts[e.publication.Attempt]++
	e.inspectionInputs[inputHash] = struct{}{}
	return receipt, nil
}

func publicCandidateCheckpoint(checkpoint graph.CandidateCheckpoint) graph.PublicCandidateCheckpointEvidence {
	return graph.PublicCandidateCheckpointEvidence{
		Attempt:               checkpoint.Attempt,
		BaselineSnapshotHash:  checkpoint.BaselineSnapshotHash,
		CumulativePatchSHA256: checkpoint.CumulativePatchSHA256,
		ChangedPaths:          append([]string(nil), checkpoint.ChangedPaths...),
		TargetLifecycle:       append([]graph.TargetLifecycle(nil), checkpoint.TargetLifecycle...),
		VerificationStatus:    checkpoint.VerificationStatus,
	}
}

func runtimeCapabilityGap(publication graph.L3OutcomePublication) bool {
	for _, command := range publication.Commands {
		diagnostic := strings.ToLower(strings.TrimSpace(command.Stdout + "\n" + command.Stderr))
		if diagnostic == "" {
			continue
		}
		explicitClass := strings.Contains(diagnostic, "dependency:") || strings.Contains(diagnostic, "capability:")
		missingRuntime := strings.Contains(diagnostic, "modulenotfounderror") ||
			strings.Contains(diagnostic, "no module named") ||
			strings.Contains(diagnostic, "cannot import") ||
			strings.Contains(diagnostic, "command not found") ||
			strings.Contains(diagnostic, "executable not found")
		if explicitClass && missingRuntime {
			return true
		}
	}
	return false
}

func boundedRoleEvidence(value string, limit int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if limit <= 0 || len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

func (e *graphExecutionAdapter) CoupledArtifact(nodeID string) any {
	if strings.HasPrefix(nodeID, "work-") {
		if result, ok := e.methodWorkResults[strings.TrimPrefix(nodeID, "work-")]; ok {
			return result
		}
	}
	switch nodeID {
	case "outcome-critic":
		return e.critic
	case "outcome-inspect":
		if e.inspection.InputHash == "" {
			return nil
		}
		return e.inspection
	case "l1-arbitrate":
		return e.arbitration
	case "l2-replan":
		return e.replan
	case "l1-delivery-report":
		return e.delivery
	case "harness":
		return e.publication
	case "checker":
		if strings.TrimSpace(e.publication.CheckerVerdict) == "" {
			return nil
		}
		return e.publication
	case "outcome-research":
		return e.recoveryResearch.Report
	default:
		return nil
	}
}

// BurstSessionID exposes only a role-session identifier for a graph receipt.
// It never returns a transcript or prompt. Host-owned phases use a stable
// mechanical identifier because they are not model conversations.
func (e *graphExecutionAdapter) BurstSessionID(nodeID string) string {
	if strings.HasPrefix(nodeID, "work-") {
		if result, ok := e.methodWorkResults[strings.TrimPrefix(nodeID, "work-")]; ok {
			return result.SessionID
		}
	}
	switch nodeID {
	case "builder":
		if e.lastBuilderSession != "" {
			return e.lastBuilderSession
		}
		return fmt.Sprintf("worker-attempt-%d", e.publication.Attempt)
	case "outcome-critic":
		return e.criticSession
	case "l1-arbitrate":
		return e.arbitrationSession
	case "l2-replan":
		return e.replanSession
	case "outcome-research":
		return e.recoveryResearch.SessionID
	case "l1-delivery-report":
		return e.deliverySession
	case "checker":
		return e.request.CheckerSessionID
	case "precheck", "harness", "outcome-inspect", "deliver":
		return fmt.Sprintf("aip-harness-attempt-%d", e.publication.Attempt)
	default:
		return ""
	}
}

func stringOrJSON(value any) string {
	data, err := contract.CanonicalJSON(value)
	if err != nil {
		return "unavailable"
	}
	return string(data)
}

func (e *graphExecutionAdapter) captureResult() {
	if e.session != nil {
		e.result = e.session.Result()
	}
}

func (e *graphExecutionAdapter) stopAndCapture(ctx context.Context) {
	if e.session == nil {
		return
	}
	if stoppable, ok := e.session.(interface {
		Stop(context.Context) aipruntime.ExecutionResult
	}); ok {
		e.result = stoppable.Stop(ctx)
		return
	}
	e.captureResult()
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

func builderFailureMustStop(reason string) bool {
	for _, prefix := range []string{"scope-", "frozen-", "budget-", "revision-", "project-snapshot-"} {
		if strings.HasPrefix(reason, prefix) {
			return true
		}
	}
	return false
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

func advancePreparedGraphNode(ctx context.Context, instance graph.GraphInstance, id string, status graph.NodeStatus, reason string, onReceipt func(graph.NodeReceipt) error, artifacts ...string) (graph.GraphInstance, error) {
	return executePreparationGraphNode(ctx, instance, id, func(_ context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: status,
			StopReason: reason, Artifacts: append([]string(nil), artifacts...),
		}, nil
	}, onReceipt)
}

func executePreparationGraphNode(ctx context.Context, instance graph.GraphInstance, id string, action func(context.Context, graph.NodeTemplate) (graph.NodeReceipt, error), onReceipt func(graph.NodeReceipt) error) (graph.GraphInstance, error) {
	return executePreparationGraphNodePersisted(ctx, instance, id, action, onReceipt, nil, nil)
}

func executePreparationGraphNodePersisted(ctx context.Context, instance graph.GraphInstance, id string, action func(context.Context, graph.NodeTemplate) (graph.NodeReceipt, error), onReceipt func(graph.NodeReceipt) error, onState func(graph.GraphInstance) error, journal graph.RunJournal) (graph.GraphInstance, error) {
	runner := graph.Runner{Executor: graph.NodeExecutorFunc(func(ctx context.Context, node graph.NodeTemplate, _ graph.GraphInstance) (graph.NodeReceipt, error) {
		return action(ctx, node)
	}), Journal: journal, OnReceipt: onReceipt, OnState: onState}
	return runner.RunUntil(ctx, instance, id)
}

func advancePreparedGraphNodePersisted(ctx context.Context, instance graph.GraphInstance, id string, status graph.NodeStatus, reason string, onReceipt func(graph.NodeReceipt) error, onState func(graph.GraphInstance) error, journal graph.RunJournal, artifacts ...string) (graph.GraphInstance, error) {
	return executePreparationGraphNodePersisted(ctx, instance, id, func(_ context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: status,
			StopReason: reason, Artifacts: append([]string(nil), artifacts...),
		}, nil
	}, onReceipt, onState, journal)
}
