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

type methodBuilderExecutionPhases interface {
	RunBuilderWorkPackage(context.Context, graph.WorkPackage) (aipruntime.PhaseOutcome, error)
	FinalizeBuilderAttempt(context.Context) (aipruntime.PhaseOutcome, error)
	MethodBuilderActive() bool
}

type readOnlyRuntimeExecutionPhases interface {
	RunReadOnlyRuntime(context.Context) (aipruntime.PhaseOutcome, error)
}

type repairAttemptPhases interface {
	PrepareRepairAttempt()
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
	Run(context.Context, string, graph.FrozenTask, []string, graph.WorkPackage, string) (adapter.MethodWorkResult, error)
}

type syntheticMethodWorkRunner struct{}

func (syntheticMethodWorkRunner) Run(_ context.Context, _ string, _ graph.FrozenTask, _ []string, item graph.WorkPackage, _ string) (adapter.MethodWorkResult, error) {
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

// runNodeExecutor dispatches one GraphRunner-selected node into an isolated
// runtime activity or role handler. It owns activity handoff state, but never
// selects graph edges, loops, attempts, or terminal status.
type runNodeExecutor struct {
	request                   aipruntime.ExecutionRequest
	precheckRuns              int
	session                   executionPhases
	result                    aipruntime.ExecutionResult
	requireManualDelivery     bool
	outcomeReviewRequired     bool
	decisionContext           string
	methodBaseContext         string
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
	handlers                  map[graph.NodeKind]graph.NodeExecutor
	failureRecords            []graph.FailureRecord
}

func newRunNodeExecutor(request aipruntime.ExecutionRequest, roles ...coupledRolePorts) *runNodeExecutor {
	// Verifier and Critic have already produced frozen artifacts before the
	// execution session. They cannot be invoked again from the legacy harness.
	request.Verifier = nil
	request.Critic = nil
	request.OnNode = nil
	aipruntime.EnsureExecutionAttemptState(&request)
	executor := &runNodeExecutor{requireManualDelivery: request.RequireManualDelivery, outcomeReviewRequired: request.OutcomeReviewRequired, decisionContext: request.DecisionContext, methodBaseContext: request.DecisionContext}
	request.DecisionContextProvider = func() string { return executor.decisionContext }
	request.FeedbackProvider = func(_ *aipruntime.FailureEvidence) *aipruntime.FailureEvidence { return executor.publishedFeedback }
	request.AttemptReservationProvider = executor.consumeBuilderAttempt
	executor.request = request
	executor.session = aipruntime.NewActivityRunner(request)
	executor.handlers = executor.runtimeHandlers()
	if len(roles) > 0 {
		executor.roles = roles[0]
	}
	return executor
}

func (e *runNodeExecutor) publishDecisionContext(value string, feedback *aipruntime.FailureEvidence) {
	e.decisionContext = value
	e.methodBaseContext = value
	e.publishedFeedback = feedback
	if e.session != nil {
		e.session.SetDecisionContext(value)
	}
}

func (e *runNodeExecutor) Close() {
	if e.session != nil {
		e.session.Close()
	}
}

func (e *runNodeExecutor) Execute(ctx context.Context, node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	if node.WorkPackageID != "" && !strings.HasPrefix(node.WorkPackageID, "method-plan:") {
		return e.executeMethodWorkPackage(ctx, node, instance)
	}
	if state, ok := instance.State["outcome-research"]; ok && state.Iterations > 0 && state.Signals["research_completed"] == "true" {
		e.recoveryResearchCompleted = true
	}
	if e.handlers == nil {
		e.handlers = e.runtimeHandlers()
	}
	if handler := e.handlers[node.Kind]; handler != nil {
		return handler.Execute(ctx, node, instance)
	}
	needsRuntimeActivities := node.Kind == graph.NodePrecheck || node.Kind == graph.NodeBuilder || node.Kind == graph.NodeHarness || node.Kind == graph.NodeChecker || node.Kind == graph.NodeDeliver
	if needsRuntimeActivities && e.session == nil {
		return stoppedReceipt(node, "runtime-activities-missing"), fmt.Errorf("runtime activities are missing")
	}
	return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed}, nil
}

// PrepareNode is called by GraphRunner before it commits a node as Running.
// Builder attempt ownership therefore becomes durable before any model call or
// workspace write can begin.
func (e *runNodeExecutor) PrepareNode(node graph.NodeTemplate, instance graph.GraphInstance) error {
	if node.Kind != graph.NodeBuilder {
		return nil
	}
	if strings.HasPrefix(node.WorkPackageID, "method-plan:") && e.methodPlanHasWrites() {
		return nil
	}
	if strings.HasPrefix(node.WorkPackageID, "method-plan:") && e.roles.MethodPlan.ReadOnlyRuntime {
		return nil
	}
	if item, ok := e.methodPackage(node.WorkPackageID); ok && item.Responsibility == graph.WorkL3 {
		if phases, supported := e.session.(methodBuilderExecutionPhases); supported && phases.MethodBuilderActive() {
			return nil
		}
	}
	if stopReason := e.builderRecoveryStopReason(instance); stopReason != "" {
		return fmt.Errorf("Host stopped Builder entry: %s", stopReason)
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
		return errors.New("builder-attempts-exhausted")
	}
	e.reservedAttempt = &reservation
	return nil
}

func (e *runNodeExecutor) executeMethodWorkPackage(ctx context.Context, node graph.NodeTemplate, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	item, found := e.methodPackage(node.WorkPackageID)
	if !found {
		return stoppedReceipt(node, "method-work-package-invalid"), fmt.Errorf("method work package %q is not authorized", node.WorkPackageID)
	}
	if item.Responsibility == graph.WorkL3 {
		return e.executeMethodBuilderWorkPackage(ctx, node, item, instance)
	}
	if e.roles.MethodWork == nil {
		return stoppedReceipt(node, "method-work-runner-unavailable"), errors.New("method work runner is unavailable")
	}
	contextView, contextErr := e.methodWorkContextView(item)
	if contextErr != nil {
		return stoppedReceipt(node, "method-work-context-invalid"), contextErr
	}
	result, err := e.roles.MethodWork.Run(ctx, e.roles.WorkspaceRoot, e.roles.MethodTask, e.request.AuthorityScope.ReadPaths, item, contextView)
	if err != nil {
		return stoppedReceipt(node, "method-work-failed"), err
	}
	if e.methodWorkResults == nil {
		e.methodWorkResults = map[string]adapter.MethodWorkResult{}
	}
	e.methodWorkResults[item.ID] = result
	status := graph.Passed
	stopReason := result.StopReason
	advisory := !e.methodPackageRequiredForWrite(item.ID)
	if result.StopReason != "package-complete" {
		if advisory {
			// A detached L2/Critic observation can improve a plan but cannot
			// veto implementation when no write package depends on it. Preserve
			// the gap as an auditable skip rather than treating it as a hard
			// prerequisite invented by a model-generated method graph.
			status = graph.Skipped
			stopReason = "advisory-" + result.StopReason
		} else {
			status = graph.Blocked
		}
	}
	receipt := graph.NodeReceipt{
		NodeID: node.ID, Role: node.Role, Status: status, StopReason: stopReason,
		OutputHash: graph.HashJSONOrEmpty(result), EvidenceIDs: append([]string(nil), result.EvidenceIDs...),
		Signals: map[string]string{
			"method_package":          item.ID,
			"method_package_complete": fmt.Sprint(status == graph.Passed),
			"method_package_advisory": fmt.Sprint(advisory),
		},
		Artifacts: []string{"method-work-" + item.ID + ".json"},
	}
	if status != graph.Passed {
		if status == graph.Skipped {
			return receipt, nil
		}
		return receipt, fmt.Errorf("method work package %s stopped: %s", item.ID, result.StopReason)
	}
	return receipt, nil
}

// methodPackageRequiredForWrite derives hard preconditions from the immutable
// MethodPlan dependency graph. A model may propose advisory L2/Critic work,
// but only a package that a later L3 write transitively depends on can block
// entry to the authorized Agent execution loop.
func (e *runNodeExecutor) methodPackageRequiredForWrite(id string) bool {
	items := make(map[string]graph.WorkPackage, len(e.roles.MethodPlan.WorkPackages))
	for _, item := range e.roles.MethodPlan.WorkPackages {
		items[item.ID] = item
	}
	for _, item := range e.roles.MethodPlan.WorkPackages {
		if item.Responsibility != graph.WorkL3 {
			continue
		}
		if methodPackageDependsOn(items, item.ID, id, map[string]bool{}) {
			return true
		}
	}
	return false
}

func methodPackageDependsOn(items map[string]graph.WorkPackage, current, target string, seen map[string]bool) bool {
	if seen[current] {
		return false
	}
	seen[current] = true
	item, found := items[current]
	if !found {
		return false
	}
	for _, dependency := range item.Dependencies {
		if dependency == target || methodPackageDependsOn(items, dependency, target, seen) {
			return true
		}
	}
	return false
}

// methodWorkContextView shares only typed public results from completed
// dependencies and any explicitly referenced work packages. It is the task's
// shared memory boundary, not a transcript handoff between role sessions.
func (e *runNodeExecutor) methodWorkContextView(item graph.WorkPackage) (string, error) {
	published, err := e.referencedMethodWorkResults(item)
	if err != nil {
		return "", err
	}
	data, err := contract.CanonicalJSON(struct {
		MethodContext     string                     `json:"method_context,omitempty"`
		PublishedEvidence []adapter.MethodWorkResult `json:"published_method_evidence,omitempty"`
	}{
		MethodContext:     strings.TrimSpace(e.roles.MethodContext),
		PublishedEvidence: published,
	})
	if err != nil {
		return "", fmt.Errorf("assemble method work context: %w", err)
	}
	return string(data), nil
}

func (e *runNodeExecutor) referencedMethodWorkResults(item graph.WorkPackage) ([]adapter.MethodWorkResult, error) {
	if len(e.methodWorkResults) == 0 {
		return nil, nil
	}
	knownPackages := make(map[string]bool, len(e.roles.MethodPlan.WorkPackages))
	for _, candidate := range e.roles.MethodPlan.WorkPackages {
		knownPackages[candidate.ID] = true
	}
	references := append([]string{}, item.Dependencies...)
	for _, reference := range item.ContextRefs {
		if knownPackages[reference] {
			references = append(references, reference)
		}
	}
	references = contract.NormalizeStrings(references)
	results := make([]adapter.MethodWorkResult, 0, len(references))
	for _, reference := range references {
		if !knownPackages[reference] {
			continue
		}
		result, ok := e.methodWorkResults[reference]
		if !ok || result.StopReason != "package-complete" {
			return nil, fmt.Errorf("referenced method package %q is not a completed public result", reference)
		}
		result.Transcript = ""
		results = append(results, result)
	}
	return results, nil
}

func (e *runNodeExecutor) executeMethodBuilderWorkPackage(ctx context.Context, node graph.NodeTemplate, item graph.WorkPackage, instance graph.GraphInstance) (graph.NodeReceipt, error) {
	phases, ok := e.session.(methodBuilderExecutionPhases)
	if !ok {
		return stoppedReceipt(node, "method-builder-runner-unavailable"), errors.New("method Builder runner is unavailable")
	}
	contextView, contextErr := e.methodBuilderContextView()
	if contextErr != nil {
		return stoppedReceipt(node, "method-builder-context-invalid"), contextErr
	}
	e.decisionContext = contextView
	e.session.SetDecisionContext(contextView)
	outcome, err := phases.RunBuilderWorkPackage(ctx, item)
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
		e.repairSessionReady = true
		e.publishOutcome(outcome, "builder-package-"+reason, instance)
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: reason,
			Signals:   map[string]string{"needs_l2_critic": "true", "builder_failure": "true", "method_package": item.ID},
			Artifacts: []string{fmt.Sprintf("attempt-%d-work-%s-worker.jsonl", outcome.Attempt, item.ID)},
		}, nil
	}
	return graph.NodeReceipt{
		NodeID: node.ID, Role: node.Role, Status: graph.Passed,
		Signals:   map[string]string{"builder_succeeded": "true", "attempt": fmt.Sprintf("%d", outcome.Attempt), "method_package": item.ID},
		Artifacts: []string{fmt.Sprintf("attempt-%d-work-%s-worker.jsonl", outcome.Attempt, item.ID)},
	}, nil
}

func (e *runNodeExecutor) methodBuilderContextView() (string, error) {
	results := make([]adapter.MethodWorkResult, 0, len(e.methodWorkResults))
	for _, item := range e.roles.MethodPlan.WorkPackages {
		if result, ok := e.methodWorkResults[item.ID]; ok {
			if result.StopReason != "package-complete" {
				continue
			}
			result.Transcript = ""
			results = append(results, result)
		}
	}
	data, err := contract.CanonicalJSON(struct {
		L3Context         string                     `json:"l3_context,omitempty"`
		L2MethodContext   string                     `json:"l2_method_context,omitempty"`
		PublishedEvidence []adapter.MethodWorkResult `json:"published_method_evidence,omitempty"`
	}{L3Context: strings.TrimSpace(e.methodBaseContext), L2MethodContext: strings.TrimSpace(e.roles.MethodContext), PublishedEvidence: results})
	if err != nil {
		return "", fmt.Errorf("assemble method Builder context: %w", err)
	}
	return string(data), nil
}

func (e *runNodeExecutor) methodPackage(id string) (graph.WorkPackage, bool) {
	for _, item := range e.roles.MethodPlan.WorkPackages {
		if item.ID == id {
			return item, true
		}
	}
	return graph.WorkPackage{}, false
}

func (e *runNodeExecutor) methodPlanHasWrites() bool {
	for _, item := range e.roles.MethodPlan.WorkPackages {
		if item.Responsibility == graph.WorkL3 {
			return true
		}
	}
	return false
}

func (e *runNodeExecutor) lastMethodWritePackageID() string {
	last := ""
	for _, item := range e.roles.MethodPlan.WorkPackages {
		if item.Responsibility == graph.WorkL3 {
			last = item.ID
		}
	}
	return last
}

func (e *runNodeExecutor) consumeBuilderAttempt(_ string) (graph.BuilderAttemptReservation, bool) {
	if e.reservedAttempt == nil {
		return graph.BuilderAttemptReservation{}, false
	}
	reservation := *e.reservedAttempt
	e.reservedAttempt = nil
	return reservation, true
}

func (e *runNodeExecutor) deliveryClaimEvidence() []graph.ClaimEvidence {
	return []graph.ClaimEvidence{
		{ID: "harness", Kind: "harness", SupportsVerified: e.publication.TechnicalPass},
		{ID: "checker", Kind: "checker", SupportsVerified: checkerVerdictPassesGate(e.publication.CheckerVerdict)},
	}
}

func checkerVerdictPassesGate(verdict string) bool {
	return verdict == "pass" || verdict == string(aipruntime.CheckerModeMechanicalSkip)
}

func appendUniqueEvidence(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func (e *runNodeExecutor) reviewVerifiedOutcome() bool {
	// Complex tasks require one post-Harness responsibility review. A4 is
	// always complex from the delivery perspective and also enters this path.
	return e.outcomeReviewRequired
}

func (e *runNodeExecutor) publishOutcome(outcome aipruntime.PhaseOutcome, reason string, instance graph.GraphInstance) {
	task := e.roles.MethodTask.Normalize()
	publication := graph.L3OutcomePublication{
		TaskHash: instance.FrozenTaskHash, RevisionHash: instance.RevisionHash,
		Attempt: outcome.Attempt, StopReason: reason, EvidenceIDs: []string{"harness"}, TechnicalPass: outcome.Passed,
		Goal: task.Goal, ObservableOutcomes: append([]string(nil), task.ObservableOutcomes...),
		Requirements: append([]string(nil), task.Requirements...), NonGoals: append([]string(nil), task.NonGoals...),
		ProjectPaths: contract.NormalizeStrings(append(append(append([]string{}, e.request.AuthorityScope.ReadPaths...), e.request.AuthorityScope.WritePaths...), e.request.AuthorityScope.CreatePaths...)),
	}
	for i := len(e.failureRecords) - 1; i >= 0 && len(publication.PriorCanonicalDiffs) < 2; i-- {
		if diff := strings.TrimSpace(e.failureRecords[i].CanonicalDiff); diff != "" {
			publication.PriorCanonicalDiffs = append([]string{diff}, publication.PriorCanonicalDiffs...)
		}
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
	publication.PatchMetrics = patchMetrics(publication, e.repeatedFailures)
	publication.Findings = contract.NormalizeStrings(publication.Findings)
	e.publication = publication
	if reason != "harness-verified" {
		e.failureRecords = append(e.failureRecords, graph.FailureRecord{
			Attempt: publication.Attempt, StopReason: publication.StopReason,
			FailureFingerprint: publication.FailureFingerprint,
			MethodFingerprint:  e.methodFingerprint(e.methodBaseContext),
			CandidateHash:      publication.PatchHash,
			EvidenceHash:       currentPublicationEvidenceHash(publication),
			EvidenceIDs:        append([]string(nil), publication.EvidenceIDs...),
			CanonicalDiff:      publication.CanonicalDiff,
			DiffTruncated:      publication.DiffTruncated,
		}.Normalize())
		e.publishedFeedback = &aipruntime.FailureEvidence{StopReason: reason, Fingerprint: publication.FailureFingerprint, Findings: append([]string(nil), publication.Findings...)}
	}
}

func patchMetrics(publication graph.L3OutcomePublication, repeatedFailures int) graph.PatchMetrics {
	metrics := graph.PatchMetrics{ChangedFiles: len(contract.NormalizeStrings(publication.ChangedPaths))}
	diffFiles := 0
	for _, line := range strings.Split(publication.CanonicalDiff, "\n") {
		switch {
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			metrics.AddedLines++
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			metrics.DeletedLines++
		case strings.HasPrefix(line, "diff --git "):
			diffFiles++
		}
	}
	if metrics.ChangedFiles == 0 {
		metrics.ChangedFiles = diffFiles
	}
	for _, target := range publication.TargetLifecycle {
		if target.Kind == graph.TargetExpectedCreate && target.CurrentStatus == graph.TargetCandidatePresent {
			metrics.NewFiles++
		}
	}
	if publication.FailureFingerprint != "" {
		metrics.SameFailureCount = repeatedFailures + 1
	}
	return metrics
}

func (e *runNodeExecutor) runSnapshot(instance graph.GraphInstance) (graph.RunSnapshot, error) {
	snapshot := graph.RunSnapshot{
		Graph:       instance,
		Failures:    append([]graph.FailureRecord(nil), e.failureRecords...),
		Authority:   contract.NormalizeAuthorityEnvelope(e.request.AuthorityEnvelope),
		EvidenceIDs: contract.NormalizeStrings(e.publication.EvidenceIDs),
	}
	if e.request.AttemptLedger != nil {
		snapshot.AttemptLedger = e.request.AttemptLedger.Snapshot()
	}
	if e.request.CandidateStore != nil {
		if candidate, ok := e.request.CandidateStore.Current(); ok {
			candidate.CumulativePatch = nil
			snapshot.CandidateCheckpoint = &candidate
		}
	}
	activityState, err := e.marshalActivityState()
	if err != nil {
		return graph.RunSnapshot{}, err
	}
	snapshot.ActivityState = activityState
	return snapshot, nil
}

func (e *runNodeExecutor) guardNoProgressDecision(decision string) string {
	if decision == "continue_checker" && e.publication.CheckerVerdict != "" && !checkerVerdictPassesGate(e.publication.CheckerVerdict) {
		decision = "retry_l3"
	}
	if e.repeatedFailures >= 2 && decision != "ask_user" && decision != "stop" {
		return "stop"
	}
	return decision
}

func (e *runNodeExecutor) applyHostArbitrationGuards(record graph.L1ArbitrationRecord, instance graph.GraphInstance) graph.L1ArbitrationRecord {
	proposed := record.Decision
	decision := e.guardNoProgressDecision(proposed)
	overrideReason := ""
	if decision != proposed {
		switch {
		case e.repeatedFailures >= 2:
			overrideReason = "Host stopped the task after the same failure fingerprint repeated without progress."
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
func (e *runNodeExecutor) applyHostL2RecoveryGuards(record graph.L2ReplanRecord, instance graph.GraphInstance) graph.L2ReplanRecord {
	proposed := record.Action
	action := proposed
	overrideReason := ""
	if len(e.failureRecords) > 0 {
		previous := e.failureRecords[len(e.failureRecords)-1]
		instructions := strings.TrimSpace(record.Instructions)
		currentFingerprint := ""
		if instructions != "" {
			currentFingerprint = e.methodFingerprint(instructions)
		}
		delta := graph.MethodDelta{
			PreviousFingerprint: previous.MethodFingerprint,
			CurrentFingerprint:  currentFingerprint,
			ChangedActions:      contract.NormalizeStrings([]string{instructions}),
			EvidenceIDs:         append([]string(nil), record.EvidenceIDs...),
		}
		if currentFingerprint == previous.MethodFingerprint {
			delta.ChangedActions = nil
		}
		record.Recovery = &graph.RecoveryProposal{
			Action: action, PreviousFailure: previous.FailureFingerprint,
			Delta: delta, EvidenceIDs: append([]string(nil), record.EvidenceIDs...),
		}
		if action == "retry_l3" && previous.CandidateHash == e.publication.PatchHash && previous.EvidenceHash == currentPublicationEvidenceHash(e.publication) && !delta.Substantial() {
			action = "stop"
			overrideReason = "Host rejected another Builder entry because the method, candidate, and evidence are unchanged from the failed attempt."
		}
	}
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
		if record.Recovery != nil {
			record.Recovery.Action = action
		}
		return record
	}
	record.ProposedAction = proposed
	record.Action = action
	if record.Recovery != nil {
		record.Recovery.Action = action
	}
	record.Reason = overrideReason
	record.HostOverrideReason = overrideReason
	if action != "retry_l3" {
		record.Instructions = ""
	}
	return record
}

func (e *runNodeExecutor) methodFingerprint(contextView string) string {
	contextView = strings.TrimSpace(contextView)
	if contextView == "" {
		contextView = strings.TrimSpace(e.decisionContext)
	}
	planHash, err := e.roles.MethodPlan.Hash()
	if err != nil {
		planHash = graph.HashJSONOrEmpty(e.roles.MethodPlan)
	}
	return graph.HashJSONOrEmpty(struct {
		PlanHash string `json:"method_plan_hash,omitempty"`
		Context  string `json:"l3_method_context,omitempty"`
	}{PlanHash: planHash, Context: contextView})
}

func currentPublicationEvidenceHash(publication graph.L3OutcomePublication) string {
	return graph.HashJSONOrEmpty(struct {
		Commands []graph.PublicCommandEvidence `json:"commands"`
		Findings []string                      `json:"findings"`
	}{publication.Commands, publication.Findings})
}

// nonCodeRecoveryAction denies a Builder entry when the Critic has published a
// sufficient non-code diagnosis, or first asks the Host to reconstruct missing
// discriminating evidence. It deliberately does not turn model assessment into
// a Harness fact; the resulting action remains auditable in the L1/L2 record.
func (e *runNodeExecutor) nonCodeRecoveryAction() (string, string) {
	assessment := e.critic.Assessment
	if assessment == nil || assessment.CodeChangeRequired {
		return "", ""
	}
	switch assessment.RepairScope {
	case graph.RepairLocal, graph.RepairStructural:
		return "", ""
	case graph.RepairUnknown:
		return "inspect_runtime", "Host requires one read-only outcome inspection before a code change because the L2 Critic identified an unresolved non-code evidence gap."
	case graph.RepairNonCode:
		return "ask_user", "Host rejected another code change because the published diagnosis identifies an environment or human prerequisite that requires a user-approved frozen task revision."
	case graph.RepairSemantic:
		return "stop", "Host stopped recovery because the diagnosis identifies a mismatch in the frozen task semantics that requires user revision."
	case graph.RepairNoChange:
		return "stop", "Host stopped code changes because the diagnosis found no justified code repair."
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
func (e *runNodeExecutor) runtimeAuthorityRecoveryAction() (string, string) {
	if e.runtimeAuthorityAssessment() == nil {
		return "", ""
	}
	return "ask_user", "Host requires a user-approved frozen task revision before changing or researching the runtime or dependency environment."
}

func (e *runNodeExecutor) recoveryAskQuestion() (event.AskQuestion, bool) {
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

func (e *runNodeExecutor) runtimeAuthorityAssessment() *graph.FailureEvidenceAssessment {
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

func (e *runNodeExecutor) builderRecoveryStopReason(instance graph.GraphInstance) string {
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

func (e *runNodeExecutor) outcomeInspectionInputHash() string {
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

func (e *runNodeExecutor) outcomeInspectionStopReason() string {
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

func (e *runNodeExecutor) inspectOutcome() (graph.OutcomeInspectionReceipt, error) {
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

func (e *runNodeExecutor) CoupledArtifact(nodeID string) any {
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
func (e *runNodeExecutor) BurstSessionID(nodeID string) string {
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

func (e *runNodeExecutor) captureResult() {
	if e.session != nil {
		e.result = e.session.Result()
	}
}

func (e *runNodeExecutor) stopAndCapture(ctx context.Context) {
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
	return checkerVerdictPassesGate(last.Checker.Verdict) || checkerVerdictPassesGate(last.CheckerReview.Result.Verdict)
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
