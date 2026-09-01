package native

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/event"
)

type fakeExecutionPhases struct {
	precheck  aipruntime.PhaseOutcome
	builder   aipruntime.PhaseOutcome
	verify    aipruntime.PhaseOutcome
	postcheck aipruntime.PhaseOutcome
	result    aipruntime.ExecutionResult
	err       error
}

type fakeMethodBuilderPhases struct {
	fakeExecutionPhases
	active   bool
	attempt  int
	packages []string
	contexts []string
}

type recordingMethodWorkRunner struct {
	results  map[string]adapter.MethodWorkResult
	contexts map[string]string
}

func (r *recordingMethodWorkRunner) Run(_ context.Context, _ string, _ graph.FrozenTask, _ []string, item graph.WorkPackage, contextView string) (adapter.MethodWorkResult, error) {
	if r.contexts == nil {
		r.contexts = map[string]string{}
	}
	r.contexts[item.ID] = contextView
	result, ok := r.results[item.ID]
	if !ok {
		return adapter.MethodWorkResult{}, fmt.Errorf("missing method work result for %s", item.ID)
	}
	return result, nil
}

func (f *fakeMethodBuilderPhases) RunBuilderWorkPackage(_ context.Context, item graph.WorkPackage) (aipruntime.PhaseOutcome, error) {
	if !f.active {
		f.active = true
		f.attempt++
	}
	f.packages = append(f.packages, item.ID)
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhaseBuilder, Attempt: f.attempt, Passed: true}, nil
}

func (f *fakeMethodBuilderPhases) FinalizeBuilderAttempt(context.Context) (aipruntime.PhaseOutcome, error) {
	if !f.active {
		return aipruntime.PhaseOutcome{Phase: aipruntime.PhaseBuilder}, errors.New("no active method Builder")
	}
	f.active = false
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhaseBuilder, Attempt: f.attempt, Passed: true}, nil
}

func (f *fakeMethodBuilderPhases) MethodBuilderActive() bool { return f.active }
func (f *fakeMethodBuilderPhases) PrepareRepairAttempt()     { f.active = false }
func (f *fakeMethodBuilderPhases) SetDecisionContext(value string) {
	f.contexts = append(f.contexts, value)
}

func (f *fakeExecutionPhases) RunPrecheck(context.Context) (aipruntime.PhaseOutcome, error) {
	return f.precheck, f.err
}

func (f *fakeExecutionPhases) RunBuilderAttempt(context.Context) (aipruntime.PhaseOutcome, error) {
	return f.builder, f.err
}

func (f *fakeExecutionPhases) VerifyAttempt(context.Context) (aipruntime.PhaseOutcome, error) {
	return f.verify, f.err
}

func (f *fakeExecutionPhases) RunPostcheck(context.Context) (aipruntime.PhaseOutcome, error) {
	return f.postcheck, f.err
}

func (f *fakeExecutionPhases) PrepareDelivery(context.Context) (aipruntime.ExecutionResult, error) {
	return f.result, f.err
}

func (f *fakeExecutionPhases) Result() aipruntime.ExecutionResult { return f.result }
func (f *fakeExecutionPhases) SetDecisionContext(string)          {}
func (f *fakeExecutionPhases) Close()                             {}

type repairingExecutionPhases struct {
	calls    []string
	attempt  int
	failures int
	result   aipruntime.ExecutionResult
}

type checkerRepairingExecutionPhases struct {
	calls      []string
	attempt    int
	postchecks int
	result     aipruntime.ExecutionResult
}

type recordingOutcomeResearcher struct {
	called      bool
	publication graph.L3OutcomePublication
	critic      graph.L2CriticRecord
	context     string
}

type fixedL1DeliveryReporter struct{ report graph.L1DeliveryReport }

type fixedReplanOutcomeCritic struct{}

type recordingL2Replanner struct {
	called bool
	record graph.L2ReplanRecord
}

type fixedL1Arbiter struct{ record graph.L1ArbitrationRecord }

type inspectionRecoveryPhases struct {
	calls         []string
	builds        int
	verifications int
}

type sequencedOutcomeCritic struct {
	calls        int
	contexts     []string
	publications []graph.L3OutcomePublication
}

type sequencedL1Arbiter struct {
	calls int
}

func (a fixedL1Arbiter) Arbitrate(_ context.Context, _ string, publication graph.L3OutcomePublication, critic graph.L2CriticRecord, _ string) (graph.L1ArbitrationRecord, string, error) {
	a.record.PublicationHash = graph.HashJSONOrEmpty(publication)
	a.record.CriticHash = graph.HashJSONOrEmpty(critic)
	a.record.EvidenceIDs = append([]string(nil), publication.EvidenceIDs...)
	return a.record, "l1-arbiter-session", nil
}

func (f *inspectionRecoveryPhases) RunPrecheck(context.Context) (aipruntime.PhaseOutcome, error) {
	f.calls = append(f.calls, "precheck")
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhasePrecheck, Passed: true}, nil
}

func (f *inspectionRecoveryPhases) RunBuilderAttempt(context.Context) (aipruntime.PhaseOutcome, error) {
	f.builds++
	f.calls = append(f.calls, "builder")
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhaseBuilder, Attempt: f.builds, Passed: true}, nil
}

func (f *inspectionRecoveryPhases) VerifyAttempt(context.Context) (aipruntime.PhaseOutcome, error) {
	f.verifications++
	f.calls = append(f.calls, "harness")
	if f.verifications > 2 {
		return aipruntime.PhaseOutcome{Phase: aipruntime.PhaseVerify, Attempt: f.builds, Passed: true}, nil
	}
	return aipruntime.PhaseOutcome{
		Phase: aipruntime.PhaseVerify, Attempt: f.builds, NeedsRepair: true,
		Evidence: &aipruntime.AttemptEvidencePublication{
			Attempt: f.builds, PatchSHA256: "candidate-1", ScopeValid: true,
			CanonicalDiff: fmt.Sprintf("diff --git a/app.go b/app.go\n-old-%d\n+new-%d", f.builds, f.builds), ChangedPaths: []string{"app.go"},
			FailureFingerprint: "runtime-evidence-missing", StopReason: "public-test-failed",
		},
	}, nil
}

func (f *inspectionRecoveryPhases) RunPostcheck(context.Context) (aipruntime.PhaseOutcome, error) {
	f.calls = append(f.calls, "checker")
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhasePostcheck, Passed: true}, nil
}

func (f *inspectionRecoveryPhases) PrepareDelivery(context.Context) (aipruntime.ExecutionResult, error) {
	f.calls = append(f.calls, "deliver")
	return aipruntime.ExecutionResult{}, nil
}

func (f *inspectionRecoveryPhases) Result() aipruntime.ExecutionResult {
	return aipruntime.ExecutionResult{}
}
func (f *inspectionRecoveryPhases) SetDecisionContext(string) {}
func (f *inspectionRecoveryPhases) Close()                    {}

func (c *sequencedOutcomeCritic) Review(_ context.Context, _ string, publication graph.L3OutcomePublication, contextView string) (graph.L2CriticRecord, string, error) {
	c.calls++
	c.contexts = append(c.contexts, contextView)
	c.publications = append(c.publications, publication)
	assessment := &graph.FailureEvidenceAssessment{
		FailureClass: graph.FailureUnknown, RepairScope: graph.RepairUnknown, EvidenceSufficient: false,
		CompetingExplanations:         []string{"implementation defect", "runtime-path defect"},
		MissingDiscriminatingEvidence: []string{"Host checkpoint and runtime inspection"},
		RecommendedAction:             "inspect_runtime", CodeChangeRequired: false,
		EvidenceIDs: append([]string(nil), publication.EvidenceIDs...),
	}
	if publication.Inspection != nil {
		assessment = &graph.FailureEvidenceAssessment{
			FailureClass: graph.FailureImplementation, RepairScope: graph.RepairLocal, EvidenceSufficient: true,
			RecommendedAction: "retry_l3", CodeChangeRequired: true,
			EvidenceIDs: append([]string(nil), publication.EvidenceIDs...),
		}
	}
	return graph.L2CriticRecord{
		PublicationHash: graph.HashJSONOrEmpty(publication), Targets: []string{"l3_execution", "l2_decomposition"},
		Findings: []string{"classified public Harness failure"}, Recommendation: assessment.RecommendedAction,
		EvidenceIDs: append([]string(nil), publication.EvidenceIDs...), Assessment: assessment,
	}, fmt.Sprintf("critic-%d", c.calls), nil
}

func (a *sequencedL1Arbiter) Arbitrate(_ context.Context, _ string, publication graph.L3OutcomePublication, critic graph.L2CriticRecord, _ string) (graph.L1ArbitrationRecord, string, error) {
	a.calls++
	return graph.L1ArbitrationRecord{
		PublicationHash: graph.HashJSONOrEmpty(publication), CriticHash: graph.HashJSONOrEmpty(critic),
		Decision: critic.Recommendation, Reason: "follow evidence-gated recovery", EvidenceIDs: append([]string(nil), publication.EvidenceIDs...),
		Context: "bounded recovery context",
	}, fmt.Sprintf("l1-%d", a.calls), nil
}

func (r *recordingL2Replanner) Replan(_ context.Context, _ string, publication graph.L3OutcomePublication, critic graph.L2CriticRecord, arbitration graph.L1ArbitrationRecord, _ string) (graph.L2ReplanRecord, string, error) {
	r.called = true
	r.record.PublicationHash = graph.HashJSONOrEmpty(publication)
	r.record.CriticHash = graph.HashJSONOrEmpty(critic)
	r.record.ArbitrationHash = graph.HashJSONOrEmpty(arbitration)
	r.record.EvidenceIDs = append([]string(nil), publication.EvidenceIDs...)
	return r.record, "l2-replan-session", nil
}

func (fixedReplanOutcomeCritic) Review(_ context.Context, _ string, publication graph.L3OutcomePublication, _ string) (graph.L2CriticRecord, string, error) {
	return graph.L2CriticRecord{
		PublicationHash: graph.HashJSONOrEmpty(publication),
		Targets:         []string{"l3_execution", "l2_decomposition"},
		Findings:        []string{"the first decomposition needs revision"},
		Recommendation:  "replan_l2",
		EvidenceIDs:     append([]string(nil), publication.EvidenceIDs...),
		Assessment: &graph.FailureEvidenceAssessment{
			FailureClass: graph.FailureImplementation, RepairScope: graph.RepairStructural, EvidenceSufficient: true,
			RecommendedAction: "replan_l2", CodeChangeRequired: true,
			EvidenceIDs: append([]string(nil), publication.EvidenceIDs...),
		},
	}, "", nil
}

type budgetStoppedOutcomeCritic struct{ err error }

func (c budgetStoppedOutcomeCritic) Review(context.Context, string, graph.L3OutcomePublication, string) (graph.L2CriticRecord, string, error) {
	return graph.L2CriticRecord{}, "", c.err
}

type budgetStoppedL1Arbiter struct{ err error }

func (a budgetStoppedL1Arbiter) Arbitrate(context.Context, string, graph.L3OutcomePublication, graph.L2CriticRecord, string) (graph.L1ArbitrationRecord, string, error) {
	return graph.L1ArbitrationRecord{}, "", a.err
}

func (r fixedL1DeliveryReporter) Report(context.Context, string, graph.L3OutcomePublication, string) (graph.L1DeliveryReport, string, error) {
	return r.report, "fixed-l1-delivery", nil
}

func (r *recordingOutcomeResearcher) Research(_ context.Context, _ string, publication graph.L3OutcomePublication, critic graph.L2CriticRecord, contextView string) (adapter.OutcomeResearchResult, error) {
	r.called, r.publication, r.critic, r.context = true, publication, critic, contextView
	return adapter.OutcomeResearchResult{Report: reflection.Report{Research: []reflection.ResearchRecord{{
		Query: "retry failure", Sources: []reflection.ResearchSource{{URL: "https://example.test/reference", Title: "reference", Kind: "official"}}, Findings: []string{"bounded retry condition"},
	}}}}, nil
}

func (f *repairingExecutionPhases) RunPrecheck(context.Context) (aipruntime.PhaseOutcome, error) {
	f.calls = append(f.calls, "precheck")
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhasePrecheck, Passed: true}, nil
}

func (f *repairingExecutionPhases) RunBuilderAttempt(context.Context) (aipruntime.PhaseOutcome, error) {
	f.attempt++
	f.calls = append(f.calls, "builder")
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhaseBuilder, Attempt: f.attempt, Passed: true}, nil
}

func (f *repairingExecutionPhases) VerifyAttempt(context.Context) (aipruntime.PhaseOutcome, error) {
	f.calls = append(f.calls, "harness")
	failureLimit := f.failures
	if failureLimit == 0 {
		failureLimit = 1
	}
	passed := f.attempt > failureLimit
	evidence := &aipruntime.AttemptEvidencePublication{
		Attempt: f.attempt, PatchSHA256: fmt.Sprintf("patch-%d", f.attempt), ScopeValid: true, TechnicalPass: passed,
		CanonicalDiff: fmt.Sprintf("diff --git a/app.go b/app.go\n-old-%d\n+new-%d", f.attempt, f.attempt), ChangedPaths: []string{"app.go"},
		Commands: []aipruntime.PublicCommandResult{{ID: "public-test", ExitCode: 1, Stdout: "assertion failed"}},
	}
	return aipruntime.PhaseOutcome{
		Phase: aipruntime.PhaseVerify, Attempt: f.attempt,
		Passed: passed, NeedsRepair: !passed, Evidence: evidence,
	}, nil
}

func (f *repairingExecutionPhases) RunPostcheck(context.Context) (aipruntime.PhaseOutcome, error) {
	f.calls = append(f.calls, "checker")
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhasePostcheck, Attempt: f.attempt, Passed: true}, nil
}

func (f *repairingExecutionPhases) PrepareDelivery(context.Context) (aipruntime.ExecutionResult, error) {
	f.calls = append(f.calls, "deliver")
	return f.result, nil
}

func (f *repairingExecutionPhases) Result() aipruntime.ExecutionResult { return f.result }
func (f *repairingExecutionPhases) SetDecisionContext(string)          {}
func (f *repairingExecutionPhases) Close()                             {}

func (f *checkerRepairingExecutionPhases) RunPrecheck(context.Context) (aipruntime.PhaseOutcome, error) {
	f.calls = append(f.calls, "precheck")
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhasePrecheck, Passed: true}, nil
}

func (f *checkerRepairingExecutionPhases) RunBuilderAttempt(context.Context) (aipruntime.PhaseOutcome, error) {
	f.attempt++
	f.calls = append(f.calls, "builder")
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhaseBuilder, Attempt: f.attempt, Passed: true}, nil
}

func (f *checkerRepairingExecutionPhases) VerifyAttempt(context.Context) (aipruntime.PhaseOutcome, error) {
	f.calls = append(f.calls, "harness")
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhaseVerify, Attempt: f.attempt, Passed: true}, nil
}

func (f *checkerRepairingExecutionPhases) RunPostcheck(context.Context) (aipruntime.PhaseOutcome, error) {
	f.postchecks++
	f.calls = append(f.calls, "checker")
	if f.postchecks == 1 {
		return aipruntime.PhaseOutcome{
			Phase: aipruntime.PhasePostcheck, Attempt: f.attempt, NeedsRepair: true,
			Evidence: &aipruntime.AttemptEvidencePublication{
				Attempt: f.attempt, PatchSHA256: "patch-1", ScopeValid: true,
				CheckerVerdict: "needs_human_review", StopReason: "checker-needs_human_review",
				ScopeFindings: []string{"training smoke was not executed"}, FailureFingerprint: "checker-fingerprint",
				Commands: []aipruntime.PublicCommandResult{{ID: "public-test", ExitCode: 1, Stdout: "checker assertion failed"}},
			},
		}, nil
	}
	return aipruntime.PhaseOutcome{Phase: aipruntime.PhasePostcheck, Attempt: f.attempt, Passed: true}, nil
}

func (f *checkerRepairingExecutionPhases) PrepareDelivery(context.Context) (aipruntime.ExecutionResult, error) {
	f.calls = append(f.calls, "deliver")
	return f.result, nil
}

func (f *checkerRepairingExecutionPhases) Result() aipruntime.ExecutionResult { return f.result }
func (f *checkerRepairingExecutionPhases) SetDecisionContext(string)          {}
func (f *checkerRepairingExecutionPhases) Close()                             {}

func TestRunNodeExecutorHarnessOwnsVerifiedSignal(t *testing.T) {
	phases := &fakeExecutionPhases{verify: aipruntime.PhaseOutcome{Phase: aipruntime.PhaseVerify, Attempt: 1}}
	adapter := &runNodeExecutor{session: phases}
	_, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "harness", Kind: graph.NodeHarness, Role: graph.RoleHarness}, graph.GraphInstance{})
	if err == nil {
		t.Fatal("unverified result received a harness pass")
	}
	phases.verify.Passed = true
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "harness", Kind: graph.NodeHarness, Role: graph.RoleHarness}, graph.GraphInstance{})
	if err != nil || receipt.Signals["verified"] != "true" {
		t.Fatalf("harness did not issue mechanical verified signal: %#v, %v", receipt, err)
	}
}

func TestRunNodeExecutorRoutesRecoverableBuilderFailureToOutcomeCritic(t *testing.T) {
	phases := &fakeExecutionPhases{builder: aipruntime.PhaseOutcome{Phase: aipruntime.PhaseBuilder, Attempt: 1, StopReason: "worker-error"}, err: errors.New("worker-error")}
	adapter := &runNodeExecutor{session: phases}
	node := graph.NodeTemplate{ID: "builder", Kind: graph.NodeBuilder, Role: graph.RoleBuilder}
	instance := graph.GraphInstance{FrozenTaskHash: "task", RevisionHash: "rev"}
	if err := adapter.PrepareNode(node, instance); err != nil {
		t.Fatal(err)
	}
	receipt, err := adapter.Execute(context.Background(), node, instance)
	if err != nil || receipt.Signals["needs_l2_critic"] != "true" || receipt.Status != graph.Passed {
		t.Fatalf("builder failure did not publish to L2: receipt=%#v err=%v", receipt, err)
	}
	if adapter.publication.StopReason != "builder-worker-error" {
		t.Fatalf("builder failure publication=%#v", adapter.publication)
	}
}

func TestBuilderFailureKeepsHardHostStops(t *testing.T) {
	if !builderFailureMustStop("scope-violation") || !builderFailureMustStop("frozen-test-modified") || builderFailureMustStop("worker-error") {
		t.Fatal("builder failure stop classification is unsafe")
	}
}

func TestNativeGraphSeparatesBuilderSuccessAndFailurePaths(t *testing.T) {
	base := buildGraphTemplate(true)
	for _, node := range base.Nodes {
		if node.ID == "outcome-critic" || node.ID == "l1-arbitrate" {
			t.Fatalf("recovery node %q was preloaded into the stable graph", node.ID)
		}
	}
	task := graph.FrozenTask{
		TaskID: "task", Goal: "repair a failure", Requirements: []string{"repair"},
		RevisionHash: "revision",
	}
	execution := graph.ExecutionContract{WritePaths: []string{"main.go"}, Acceptance: []graph.AcceptanceItem{{ID: "accept", Requirement: "repair", Expected: "pass"}}}
	instance, err := graph.Compile(base, task, execution)
	if err != nil {
		t.Fatal(err)
	}
	instance, err = graph.ActivateRecoverySubgraph(instance)
	if err != nil {
		t.Fatal(err)
	}
	template := instance.Template
	seen := map[string]bool{}
	for _, edge := range template.Edges {
		if edge.From == "builder" && edge.To == "harness" && edge.Condition == "builder_succeeded" {
			seen["success"] = true
		}
		if edge.From == "builder" && edge.To == "outcome-critic" && edge.Condition == "needs_l2_critic" {
			seen["failure"] = true
		}
		if edge.From == "l1-arbitrate" && edge.To == "precheck" && edge.Condition == "retry_l3" && edge.Loop {
			seen["retry"] = true
		}
		if edge.From == "l1-arbitrate" && edge.To == "l2-replan" && edge.Condition == "replan_l2" && !edge.Loop {
			seen["replan-branch"] = true
		}
		if edge.From == "l2-replan" && edge.To == "precheck" && edge.Condition == "retry_l3" && edge.Loop {
			seen["replan-loop"] = true
		}
		if edge.From == "l1-arbitrate" && edge.To == "outcome-inspect" && edge.Condition == "inspect_runtime" && edge.Loop {
			seen["inspect-branch"] = true
		}
		if edge.From == "l2-replan" && edge.To == "outcome-inspect" && edge.Condition == "inspect_runtime" && edge.Loop {
			seen["l2-inspect-branch"] = true
		}
		if edge.From == "outcome-inspect" && edge.To == "outcome-critic" && edge.Condition == "inspection_completed" && !edge.Loop {
			seen["inspect-loop"] = true
		}
		if edge.From == "l1-arbitrate" && edge.To == "outcome-research" && edge.Condition == "research" && !edge.Loop {
			seen["research-branch"] = true
		}
		if edge.From == "outcome-research" && edge.To == "outcome-critic" && edge.Condition == "research_completed" && edge.Loop {
			seen["research-loop"] = true
		}
		if edge.From == "l1-arbitrate" && edge.To == "ask-user-recovery" && edge.Condition == "ask_user" && !edge.Loop {
			seen["ask-branch"] = true
		}
		if edge.From == "ask-user-recovery" && edge.To == "precheck" && edge.Condition == "retry_l3" && edge.Loop {
			seen["ask-loop"] = true
		}
		if edge.From == "checker" && edge.To == "outcome-critic" && edge.Condition == "repair" && edge.Loop {
			seen["checker-feedback-loop"] = true
		}
	}
	if !seen["success"] || !seen["failure"] || !seen["retry"] || !seen["replan-branch"] || !seen["replan-loop"] || !seen["inspect-branch"] || !seen["l2-inspect-branch"] || !seen["inspect-loop"] || !seen["research-branch"] || !seen["research-loop"] || !seen["ask-branch"] || !seen["ask-loop"] || !seen["checker-feedback-loop"] {
		t.Fatalf("native graph does not separate builder paths: %#v", template.Edges)
	}
}

func TestRunNodeExecutorRoutesCheckerHumanReviewToL2(t *testing.T) {
	phases := &fakeExecutionPhases{postcheck: aipruntime.PhaseOutcome{
		Phase: aipruntime.PhasePostcheck, Attempt: 1, NeedsRepair: true,
		Evidence: &aipruntime.AttemptEvidencePublication{
			Attempt: 1, PatchSHA256: "patch", ScopeValid: true, TechnicalPass: false,
			CheckerVerdict: "needs_human_review", StopReason: "checker-needs_human_review",
			ScopeFindings: []string{"training smoke was not executed"}, FailureFingerprint: "checker-fingerprint",
		},
	}}
	adapter := &runNodeExecutor{session: phases}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "checker", Kind: graph.NodeChecker, Role: graph.RoleChecker}, graph.GraphInstance{FrozenTaskHash: "task", RevisionHash: "revision"})
	if err != nil || receipt.Signals["repair"] != "true" || receipt.Status != graph.Passed {
		t.Fatalf("checker human review did not enter the L2 recovery lane: receipt=%#v err=%v", receipt, err)
	}
	if adapter.publication.CheckerVerdict != "needs_human_review" || adapter.publication.StopReason != "checker-needs_human_review" || adapter.publication.FailureFingerprint != "checker-fingerprint" {
		t.Fatalf("checker publication lost bounded feedback: %#v", adapter.publication)
	}
}

func TestRunNodeExecutorMechanicalFailureSkipsChecker(t *testing.T) {
	phases := &fakeExecutionPhases{verify: aipruntime.PhaseOutcome{
		Phase: aipruntime.PhaseVerify, Attempt: 1, NeedsRepair: true,
	}}
	adapter := &runNodeExecutor{session: phases}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "harness", Kind: graph.NodeHarness, Role: graph.RoleHarness}, graph.GraphInstance{})
	if err != nil || receipt.Signals["repair"] != "true" || receipt.Signals["needs_l2_critic"] != "true" {
		t.Fatalf("mechanical repair did not enter the L2 Critic lane: %#v, %v", receipt, err)
	}
}

func TestRunNodeExecutorStopsBeforeBuilderForBrokenAcceptanceAsset(t *testing.T) {
	publication := graph.L3OutcomePublication{
		StopReason:      "public-test-failed",
		AcceptancePaths: []string{"experiments/test_probe.py"},
		EvidenceIDs:     []string{"harness"},
		Commands: []graph.PublicCommandEvidence{{
			ID:     "unittest",
			Stdout: "Traceback (most recent call last):\n  File \"/workspace/experiments/test_probe.py\", line 42, in test_contract\n    cls.text\nNameError: name 'cls' is not defined",
		}},
	}
	adapter := &runNodeExecutor{
		publication: publication,
		roles:       coupledRolePorts{OutcomeCritic: fixedReplanOutcomeCritic{}},
	}

	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "outcome-critic", Kind: graph.NodeOutcomeCritic, Role: graph.RoleCritic}, graph.GraphInstance{})
	if err != nil || receipt.Status != graph.Passed {
		t.Fatalf("Host ownership correction rejected the Critic record: receipt=%#v err=%v", receipt, err)
	}
	if adapter.critic.Recommendation != "stop" || adapter.critic.Assessment == nil || adapter.critic.Assessment.FailureClass != graph.FailureAcceptance {
		t.Fatalf("broken frozen acceptance was not stopped before Builder: %#v", adapter.critic)
	}
	if action, _ := adapter.nonCodeRecoveryAction(); action != "stop" {
		t.Fatalf("broken frozen acceptance could still route to Builder: %q", action)
	}
}

func TestRunNodeExecutorFallbackOutcomeCriticUsesDependencyRecoveryAction(t *testing.T) {
	publication := graph.L3OutcomePublication{
		Attempt:       1,
		StopReason:    "public-test-failed",
		EvidenceIDs:   []string{"harness"},
		TechnicalPass: false,
		ScopeValid:    true,
		Commands: []graph.PublicCommandEvidence{{
			ID:     "training-smoke",
			Stdout: "FutureWarning: old API",
			Stderr: "ModuleNotFoundError: No module named 'hok.common'",
		}},
	}
	adapter := &runNodeExecutor{publication: publication}

	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "outcome-critic", Kind: graph.NodeOutcomeCritic, Role: graph.RoleCritic}, graph.GraphInstance{})
	if err != nil || receipt.Status != graph.Passed {
		t.Fatalf("fallback Critic did not publish the dependency diagnosis: receipt=%#v err=%v", receipt, err)
	}
	if adapter.critic.Recommendation != "ask_user" || adapter.critic.Assessment == nil || adapter.critic.Assessment.FailureClass != graph.FailureDependency || adapter.critic.Assessment.CodeChangeRequired {
		t.Fatalf("fallback Critic could still spend a Builder attempt on a dependency fault: %#v", adapter.critic)
	}
}

func TestRunNodeExecutorFallbackOutcomeCriticKeepsMissingCandidateTargetInBuilderLane(t *testing.T) {
	publication := graph.L3OutcomePublication{
		Attempt: 1, StopReason: "public-test-failed", EvidenceIDs: []string{"harness"}, ScopeValid: true,
		TargetLifecycle: []graph.TargetLifecycle{{
			Path: "experiment/checkpoint.py", Kind: graph.TargetExpectedCreate,
			BaselineStatus: graph.TargetExpectedAbsentAtBaseline, CurrentStatus: graph.TargetCandidateDisappeared,
		}},
		Commands: []graph.PublicCommandEvidence{{
			ID: "verify", Stderr: "ModuleNotFoundError: No module named 'checkpoint'",
		}},
	}
	executor := &runNodeExecutor{publication: publication}

	receipt, err := executor.Execute(context.Background(), graph.NodeTemplate{ID: "outcome-critic", Kind: graph.NodeOutcomeCritic, Role: graph.RoleCritic}, graph.GraphInstance{})

	if err != nil || receipt.Status != graph.Passed {
		t.Fatalf("fallback Critic rejected the candidate lifecycle diagnosis: receipt=%#v err=%v", receipt, err)
	}
	if executor.critic.Recommendation != "retry_l3" || executor.critic.Assessment == nil || executor.critic.Assessment.FailureClass != graph.FailureImplementation || executor.critic.Assessment.RepairScope != graph.RepairLocal || !executor.critic.Assessment.CodeChangeRequired {
		t.Fatalf("missing candidate target escaped the Builder repair lane: %#v", executor.critic)
	}
}

func TestRunNodeExecutorUsesHostFallbackWhenOutcomeCriticBudgetStops(t *testing.T) {
	meter := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.01, Currency: "CNY"}, 2)
	if err := meter.BeginRoleCall("critic", "critic-session"); err != nil {
		t.Fatal(err)
	}
	if err := meter.AddCallMoney("critic-session", contract.Money{Amount: 0.01, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}
	budgetErr := meter.StartError()
	if budgetErr == nil || !adapter.IsBudgetStopError(budgetErr) {
		t.Fatalf("budget setup failed: %v", budgetErr)
	}
	publication := graph.L3OutcomePublication{
		Attempt: 1, StopReason: "public-test-failed", EvidenceIDs: []string{"harness"}, TechnicalPass: false, ScopeValid: true,
		Commands: []graph.PublicCommandEvidence{{ID: "test", Stderr: "AssertionError: expected output"}},
	}
	executor := &runNodeExecutor{
		publication: publication,
		roles:       coupledRolePorts{OutcomeCritic: budgetStoppedOutcomeCritic{err: fmt.Errorf("role wrapper: %w", budgetErr)}},
	}
	receipt, err := executor.Execute(context.Background(), graph.NodeTemplate{ID: "outcome-critic", Kind: graph.NodeOutcomeCritic, Role: graph.RoleCritic}, graph.GraphInstance{})
	if err != nil || receipt.Status != graph.Passed || receipt.Signals["critic_completed"] != "true" {
		t.Fatalf("budget stop did not use Host fallback: receipt=%#v err=%v", receipt, err)
	}
	if executor.critic.Assessment == nil || executor.critic.Assessment.FailureClass != graph.FailureImplementation {
		t.Fatalf("fallback lost the Harness implementation diagnosis: %#v", executor.critic)
	}
}

func TestRunNodeExecutorStopsHonestlyWhenL1ArbitrationBudgetStops(t *testing.T) {
	meter := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.01, Currency: "CNY"}, 2)
	if err := meter.BeginRoleCall("l1", "l1-session"); err != nil {
		t.Fatal(err)
	}
	if err := meter.AddCallMoney("l1-session", contract.Money{Amount: 0.01, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}
	budgetErr := meter.StartError()
	if budgetErr == nil || !adapter.IsBudgetStopError(budgetErr) {
		t.Fatalf("budget setup failed: %v", budgetErr)
	}
	publication := graph.L3OutcomePublication{Attempt: 1, StopReason: "public-test-failed", EvidenceIDs: []string{"harness"}, TechnicalPass: false, ScopeValid: true}
	executor := &runNodeExecutor{
		publication: publication,
		critic: graph.L2CriticRecord{
			PublicationHash: graph.HashJSONOrEmpty(publication), Recommendation: "retry_l3", EvidenceIDs: []string{"harness"},
			Assessment: graph.FallbackFailureEvidenceAssessment(publication, "retry_l3"),
		},
		roles: coupledRolePorts{L1Arbiter: budgetStoppedL1Arbiter{err: fmt.Errorf("role wrapper: %w", budgetErr)}},
	}
	receipt, err := executor.Execute(context.Background(), graph.NodeTemplate{ID: "l1-arbitrate", Kind: graph.NodeL1Arbitration, Role: graph.RoleAligner}, graph.GraphInstance{})
	if err == nil || receipt.Status != graph.Blocked || receipt.StopReason != "l1-stop" {
		t.Fatalf("budget stop did not create an honest L1 terminal state: receipt=%#v err=%v", receipt, err)
	}
	if executor.arbitration.Decision != "stop" || !strings.Contains(executor.arbitration.Reason, "budget") {
		t.Fatalf("L1 budget fallback was not recorded: %#v", executor.arbitration)
	}
}

func TestRunNodeExecutorPublishesOnlySafeHarnessEvidence(t *testing.T) {
	phases := &fakeExecutionPhases{verify: aipruntime.PhaseOutcome{
		Phase: aipruntime.PhaseVerify, Attempt: 2, NeedsRepair: true,
		Evidence: &aipruntime.AttemptEvidencePublication{
			Attempt: 2, PatchSHA256: "patch", CanonicalDiff: "diff --git a/app.go b/app.go", ChangedPaths: []string{"app.go", "app_test.go"},
			WorkerChangedPaths: []string{"app.go"}, AcceptancePaths: []string{"app_test.go"}, ScopeValid: true,
			Commands: []aipruntime.PublicCommandResult{{ID: "test", ExitCode: 1}}, CheckerVerdict: "repair",
			FailureFingerprint: "fingerprint", StopReason: "verification-failed",
		},
	}}
	adapter := &runNodeExecutor{session: phases}
	instance := graph.GraphInstance{FrozenTaskHash: "task", RevisionHash: "revision"}
	_, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "harness", Kind: graph.NodeHarness, Role: graph.RoleHarness}, instance)
	if err != nil {
		t.Fatal(err)
	}
	publication := adapter.publication
	if publication.TaskHash != "task" || publication.RevisionHash != "revision" || publication.FailureFingerprint != "fingerprint" {
		t.Fatalf("graph publication lost identity or failure facts: %#v", publication)
	}
	if len(publication.Commands) != 1 || publication.Commands[0].ID != "test" || publication.CheckerVerdict != "repair" {
		t.Fatalf("graph publication lost safe command/checker facts: %#v", publication)
	}
	if publication.CanonicalDiff != "diff --git a/app.go b/app.go" || publication.DiffTruncated {
		t.Fatalf("graph publication lost bounded implementation evidence: %#v", publication)
	}
	if !slices.Equal(publication.ChangedPaths, []string{"app.go", "app_test.go"}) || !slices.Equal(publication.WorkerChangedPaths, []string{"app.go"}) || !slices.Equal(publication.AcceptancePaths, []string{"app_test.go"}) {
		t.Fatalf("graph publication lost delivery path provenance: %#v", publication)
	}
	serialized := fmt.Sprintf("%#v", publication)
	if strings.Contains(serialized, "worker") || strings.Contains(serialized, "hidden") {
		t.Fatalf("graph publication leaked private execution context: %s", serialized)
	}
}

func TestRunNodeExecutorUsesDiagnosedLocalRepairThenStopsThirdRepeatedFailure(t *testing.T) {
	adapter := &runNodeExecutor{decisionContext: "L2 method package", critic: graph.L2CriticRecord{Recommendation: "retry_l3", EvidenceIDs: []string{"harness"}}}
	instance := graph.GraphInstance{FrozenTaskHash: "task", RevisionHash: "revision"}
	outcome := aipruntime.PhaseOutcome{Phase: aipruntime.PhaseVerify, Attempt: 1, NeedsRepair: true, Evidence: &aipruntime.AttemptEvidencePublication{CanonicalDiff: "diff --git a/app.go b/app.go\n-old\n+first", ChangedPaths: []string{"app.go"}, FailureFingerprint: "same", StopReason: "verification-failed"}}
	adapter.publishOutcome(outcome, "mechanical-verification-failed", instance)
	outcome.Attempt = 2
	outcome.Evidence.CanonicalDiff = "diff --git a/app.go b/app.go\n-first\n+second"
	adapter.publishOutcome(outcome, "mechanical-verification-failed", instance)
	if adapter.publication.MethodSummary != "" || !slices.Contains(adapter.publication.Findings, "repeated-failure-fingerprint") {
		t.Fatalf("repeated failure leaked method context or lacked evidence: %#v", adapter.publication)
	}
	if len(adapter.publication.PriorCanonicalDiffs) != 1 || adapter.publication.PatchMetrics.SameFailureCount != 2 {
		t.Fatalf("second failure lacked the prior public diff and patch metrics: %#v", adapter.publication)
	}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "l1-arbitrate", Kind: graph.NodeL1Arbitration, Role: graph.RoleAligner}, instance)
	if err != nil || receipt.Signals["retry_l3"] != "true" {
		t.Fatalf("diagnosed local repair did not preserve the one final attempt: receipt=%#v err=%v", receipt, err)
	}
	outcome.Attempt = 3
	adapter.publishOutcome(outcome, "mechanical-verification-failed", instance)
	if _, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "l1-arbitrate", Kind: graph.NodeL1Arbitration, Role: graph.RoleAligner}, instance); err == nil || adapter.arbitration.Decision != "stop" {
		t.Fatalf("second repeated failure did not stop: arbitration=%#v err=%v", adapter.arbitration, err)
	}
}

func TestL2ReplanCannotRepeatTheFailedMethodWithoutNewEvidence(t *testing.T) {
	method := "repeat the same implementation method"
	executor := &runNodeExecutor{
		decisionContext: `{"l3_context":"` + method + `","published_method_evidence":[{"summary":"repository fact"}]}`, methodBaseContext: method,
		request: aipruntime.ExecutionRequest{AttemptLedger: graph.NewBuilderAttemptLedger(3)},
		roles:   coupledRolePorts{MethodPlan: graph.MethodPlan{Revision: 1, TaskHash: "task", Reason: "implement", WorkPackages: []graph.WorkPackage{{ID: "implement", Goal: "implement", Responsibility: graph.WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"patch"}, VerificationRefs: []string{"acceptance"}}}}},
	}
	instance := graph.GraphInstance{FrozenTaskHash: "task", RevisionHash: "revision"}
	executor.publishOutcome(aipruntime.PhaseOutcome{Phase: aipruntime.PhaseVerify, Attempt: 1, NeedsRepair: true, Evidence: &aipruntime.AttemptEvidencePublication{PatchSHA256: "candidate", FailureFingerprint: "failure", StopReason: "verification-failed"}}, "mechanical-verification-failed", instance)
	record := executor.applyHostL2RecoveryGuards(graph.L2ReplanRecord{Action: "retry_l3", Instructions: method}, instance)
	if record.Action != "stop" || record.Recovery == nil || record.Recovery.Delta.Substantial() {
		t.Fatalf("unchanged failed method was allowed to consume another Builder attempt: %+v", record)
	}
}

func TestRunNodeExecutorCheckerAndDeliveryNeedEvidence(t *testing.T) {
	result := aipruntime.ExecutionResult{
		State:   contract.StateReady,
		Receipt: aipruntime.VerificationReceipt{HarnessVerified: true},
		Attempts: []aipruntime.AttemptResult{{
			Checker:       contract.CheckResult{Verdict: "pass"},
			TechnicalPass: true,
			ScopeValid:    true,
		}},
	}
	phases := &fakeExecutionPhases{
		postcheck: aipruntime.PhaseOutcome{Phase: aipruntime.PhasePostcheck, Attempt: 1, Passed: true},
		result:    result,
	}
	adapter := &runNodeExecutor{session: phases}
	checkerReceipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "checker", Kind: graph.NodeChecker, Role: graph.RoleChecker}, graph.GraphInstance{})
	if err != nil || checkerReceipt.Signals["checker_passed"] != "true" {
		t.Fatalf("checker evidence was rejected: %#v, %v", checkerReceipt, err)
	}
	deliveryReceipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "deliver", Kind: graph.NodeDeliver, Role: graph.RoleHarness}, graph.GraphInstance{})
	if err != nil || deliveryReceipt.Signals["candidate_verified"] != "true" {
		t.Fatalf("delivery did not require and preserve evidence: %#v, %v", deliveryReceipt, err)
	}

	phases.err = errors.New("fixture stop")
	if _, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "deliver", Kind: graph.NodeDeliver, Role: graph.RoleHarness}, graph.GraphInstance{}); err == nil {
		t.Fatal("delivery ignored a stopped execution session")
	}
}

func TestRunNodeExecutorMechanicalCheckerSkipCanReachDeliveryGate(t *testing.T) {
	result := aipruntime.ExecutionResult{
		State:   contract.StateReady,
		Receipt: aipruntime.VerificationReceipt{HarnessVerified: true},
		Attempts: []aipruntime.AttemptResult{{
			Checker:       contract.CheckResult{Verdict: string(aipruntime.CheckerModeMechanicalSkip)},
			TechnicalPass: true,
			ScopeValid:    true,
		}},
	}
	phases := &fakeExecutionPhases{
		postcheck: aipruntime.PhaseOutcome{
			Phase:   aipruntime.PhasePostcheck,
			Attempt: 1,
			Passed:  true,
			Evidence: &aipruntime.AttemptEvidencePublication{
				CheckerVerdict: string(aipruntime.CheckerModeMechanicalSkip),
			},
		},
		result: result,
	}
	adapter := &runNodeExecutor{session: phases}
	checkerReceipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "checker", Kind: graph.NodeChecker, Role: graph.RoleChecker}, graph.GraphInstance{})
	if err != nil || checkerReceipt.Signals["checker_mode"] != string(aipruntime.CheckerModeMechanicalSkip) {
		t.Fatalf("mechanical checker receipt = %#v, %v", checkerReceipt, err)
	}
	deliveryReceipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "deliver", Kind: graph.NodeDeliver, Role: graph.RoleHarness}, graph.GraphInstance{})
	if err != nil || deliveryReceipt.Signals["candidate_verified"] != "true" {
		t.Fatalf("mechanical checker skip did not preserve the delivery gate: %#v, %v", deliveryReceipt, err)
	}
}

func TestFailedCheckerDoesNotPublishHarnessEvidenceAsCheckerArtifact(t *testing.T) {
	adapter := &runNodeExecutor{publication: graph.L3OutcomePublication{
		TechnicalPass: true,
		EvidenceIDs:   []string{"harness"},
	}}
	if artifact := adapter.CoupledArtifact("checker"); artifact != nil {
		t.Fatalf("failed checker published a misleading checker artifact: %#v", artifact)
	}
	adapter.publication.CheckerVerdict = "pass"
	adapter.publication.EvidenceIDs = append(adapter.publication.EvidenceIDs, "checker")
	if artifact := adapter.CoupledArtifact("checker"); artifact == nil {
		t.Fatal("passing checker did not publish its coupled evidence")
	}
}

func TestPublishOutcomeCarriesOnlyPublicRuntimeObservationSummary(t *testing.T) {
	adapter := &runNodeExecutor{}
	adapter.publishOutcome(aipruntime.PhaseOutcome{
		Attempt: 1,
		Passed:  true,
		Evidence: &aipruntime.AttemptEvidencePublication{
			TechnicalPass: true,
			Observations: []aipruntime.PublicObservationResult{{
				PlanID: "windows-counter", Observer: "uia", Passed: true, CaseCount: 2, PassedCaseCount: 2,
			}},
		},
	}, "harness-verified", graph.GraphInstance{FrozenTaskHash: "task", RevisionHash: "revision"})

	if len(adapter.publication.Observations) != 1 || adapter.publication.Observations[0].PlanID != "windows-counter" || adapter.publication.Observations[0].PassedCaseCount != 2 {
		t.Fatalf("L1 publication lost public runtime observation evidence: %#v", adapter.publication.Observations)
	}
}

func TestRunNodeExecutorReportsButDoesNotDecideManualAcceptanceForA4(t *testing.T) {
	phases := &fakeExecutionPhases{result: aipruntime.ExecutionResult{
		State:    contract.StateReady,
		Receipt:  aipruntime.VerificationReceipt{HarnessVerified: true},
		Attempts: []aipruntime.AttemptResult{{Checker: contract.CheckResult{Verdict: "pass"}, TechnicalPass: true, ScopeValid: true}},
	}}
	adapter := &runNodeExecutor{session: phases, requireManualDelivery: true}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "deliver", Kind: graph.NodeDeliver, Role: graph.RoleHarness}, graph.GraphInstance{})
	if err != nil || receipt.Status != graph.Passed || receipt.Signals["candidate_verified"] != "true" || receipt.Signals["manual_acceptance_required"] != "true" {
		t.Fatalf("A4 worker did not report its verified candidate and acceptance requirement: receipt=%+v err=%v", receipt, err)
	}
}

func TestRunNodeExecutorDowngradesUncorroboratedL1DeliveryClaims(t *testing.T) {
	adapter := &runNodeExecutor{
		publication: graph.L3OutcomePublication{TechnicalPass: true, CheckerVerdict: "pass", EvidenceIDs: []string{"harness", "checker"}},
		roles: coupledRolePorts{L1Delivery: fixedL1DeliveryReporter{report: graph.L1DeliveryReport{
			Claims: []graph.DeliveryClaim{
				{Statement: "command exited zero", Status: graph.ClaimVerified, EvidenceIDs: []string{"harness"}},
				{Statement: "overall evidence passed", Status: graph.ClaimVerified, EvidenceIDs: []string{"harness", "checker"}},
			},
			EvidenceIDs: []string{"harness", "checker"},
		}}},
	}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "l1-delivery-report", Kind: graph.NodeL1Delivery, Role: graph.RoleAligner}, graph.GraphInstance{})
	if err != nil || receipt.Status != graph.Passed || receipt.Signals["host_downgraded_claims"] != "1" {
		t.Fatalf("delivery receipt=%#v err=%v", receipt, err)
	}
	if adapter.delivery.Claims[0].Status != graph.ClaimPartial || adapter.delivery.Claims[1].Status != graph.ClaimVerified {
		t.Fatalf("delivery report was not safely normalized: %#v", adapter.delivery)
	}
}

func TestRunNodeExecutorStopsReplanWhenSharedBuilderLedgerIsExhausted(t *testing.T) {
	ledger := graph.NewBuilderAttemptLedger(1)
	if _, ok := ledger.Reserve("initial-builder"); !ok {
		t.Fatal("failed to reserve the only Builder attempt")
	}
	adapter := &runNodeExecutor{
		request: aipruntime.ExecutionRequest{AttemptLedger: ledger},
		publication: graph.L3OutcomePublication{
			Attempt:     1,
			EvidenceIDs: []string{"harness"},
		},
	}

	got := adapter.applyHostArbitrationGuards(graph.L1ArbitrationRecord{
		Decision:    "replan_l2",
		Reason:      "try a different decomposition",
		EvidenceIDs: []string{"harness"},
	}, graph.GraphInstance{})
	if got.Decision != "stop" {
		t.Fatalf("replan bypassed exhausted Builder ledger: %#v", got)
	}
	if !strings.Contains(got.HostOverrideReason, "builder-attempt-limit-exhausted") {
		t.Fatalf("missing audit reason for host stop: %#v", got)
	}
}

func TestRunNodeExecutorOutcomeInspectionIsReadOnlyAndStopsRepeatedInput(t *testing.T) {
	ledger := graph.NewBuilderAttemptLedger(3)
	checkpoints := graph.NewCandidateCheckpointStore()
	lifecycle := []graph.TargetLifecycle{{Path: "train.py", Kind: graph.TargetExpectedCreate, BaselineStatus: graph.TargetExpectedAbsentAtBaseline, CurrentStatus: graph.TargetCandidatePresent}}
	checkpoints.Save(graph.CandidateCheckpoint{
		Attempt: 1, BaselineSnapshotHash: "baseline-hash", CumulativePatchSHA256: "candidate-hash",
		ChangedPaths: []string{"train.py"}, TargetLifecycle: lifecycle, VerificationStatus: "failed",
	})
	adapter := &runNodeExecutor{
		request: aipruntime.ExecutionRequest{AttemptLedger: ledger, CandidateStore: checkpoints},
		publication: graph.L3OutcomePublication{
			Attempt: 1, PatchHash: "candidate-hash", EvidenceIDs: []string{"harness"},
			CandidateCheckpoint: &graph.PublicCandidateCheckpointEvidence{
				Attempt: 1, BaselineSnapshotHash: "baseline-hash", CumulativePatchSHA256: "candidate-hash", ChangedPaths: []string{"train.py"}, TargetLifecycle: lifecycle, VerificationStatus: "failed",
			},
			TargetLifecycle: lifecycle,
			Commands: []graph.PublicCommandEvidence{{
				ID: "real-training-smoke", ExitCode: 1, Stdout: "No module named 'hok.common'", Stderr: "FutureWarning",
				RuntimeEnvironment: &graph.PublicRuntimeEnvironmentEvidence{ContractHash: "runtime", ImageReference: "python:3.11", WorkingDirectory: "/workspace", Mounts: []graph.PublicRuntimeMount{{ContainerPath: "/workspace"}}, ExpectedContainerPaths: []string{"/workspace/train.py"}, InspectVerified: true, HostGenerated: true},
			}},
		},
	}
	before := ledger.Snapshot()
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "outcome-inspect", Kind: graph.NodeOutcomeInspect, Role: graph.RoleHarness}, graph.GraphInstance{})
	if err != nil || receipt.Status != graph.Passed || receipt.Signals["inspection_completed"] != "true" {
		t.Fatalf("inspection receipt=%#v err=%v", receipt, err)
	}
	if after := ledger.Snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("read-only outcome inspection consumed a Builder attempt: before=%#v after=%#v", before, after)
	}
	if adapter.publication.Inspection == nil || !strings.Contains(strings.Join(adapter.publication.Inspection.Findings, "\n"), "stdout=true and stderr=true") {
		t.Fatalf("inspection did not preserve independent command streams: %#v", adapter.publication.Inspection)
	}
	if adapter.publication.Inspection.Checkpoint == nil || adapter.publication.Inspection.Checkpoint.CumulativePatchSHA256 != "candidate-hash" || !strings.Contains(strings.Join(adapter.publication.Inspection.Findings, "\n"), "matches the Host-retained") {
		t.Fatalf("inspection did not verify the Host-retained checkpoint: %#v", adapter.publication.Inspection)
	}
	second, secondErr := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "outcome-inspect", Kind: graph.NodeOutcomeInspect, Role: graph.RoleHarness}, graph.GraphInstance{})
	if secondErr == nil || second.Status != graph.Failed || second.StopReason != "outcome-inspection-no-progress" {
		t.Fatalf("repeated identical inspection did not stop honestly: receipt=%#v err=%v", second, secondErr)
	}
}

func TestRunNodeExecutorRequiresInspectionBeforeUnjustifiedBuilderRetry(t *testing.T) {
	adapter := &runNodeExecutor{
		request:     aipruntime.ExecutionRequest{AttemptLedger: graph.NewBuilderAttemptLedger(3)},
		publication: graph.L3OutcomePublication{Attempt: 1, EvidenceIDs: []string{"harness"}},
		critic: graph.L2CriticRecord{Assessment: &graph.FailureEvidenceAssessment{
			FailureClass: graph.FailureUnknown, EvidenceSufficient: false, RecommendedAction: "inspect_runtime", CodeChangeRequired: false, EvidenceIDs: []string{"harness"},
		}},
	}
	got := adapter.applyHostArbitrationGuards(graph.L1ArbitrationRecord{
		Decision: "retry_l3", Reason: "try another edit", EvidenceIDs: []string{"harness"},
	}, graph.GraphInstance{})
	if got.Decision != "inspect_runtime" || got.ProposedDecision != "retry_l3" || !strings.Contains(got.HostOverrideReason, "read-only outcome inspection") {
		t.Fatalf("Host did not protect the Builder ledger from an unresolved non-code failure: %#v", got)
	}
}

func TestRunNodeExecutorRoutesSufficientDependencyFailureToUserDecision(t *testing.T) {
	adapter := &runNodeExecutor{
		request:     aipruntime.ExecutionRequest{AttemptLedger: graph.NewBuilderAttemptLedger(3)},
		publication: graph.L3OutcomePublication{Attempt: 1, EvidenceIDs: []string{"harness"}},
		critic: graph.L2CriticRecord{Assessment: &graph.FailureEvidenceAssessment{
			FailureClass: graph.FailureDependency, EvidenceSufficient: true,
			RecommendedAction: "ask_user", CodeChangeRequired: false, EvidenceIDs: []string{"harness"},
		}},
	}
	got := adapter.applyHostArbitrationGuards(graph.L1ArbitrationRecord{
		Decision: "research", Reason: "look up a dependency", EvidenceIDs: []string{"harness"},
	}, graph.GraphInstance{})
	if got.Decision != "ask_user" || got.ProposedDecision != "research" || !strings.Contains(got.HostOverrideReason, "frozen task") {
		t.Fatalf("Host allowed an unapproved dependency failure into recovery research: %#v", got)
	}
}

func TestRunNodeExecutorRequiresNewRevisionForFrozenDependencyEnvironment(t *testing.T) {
	adapter := &runNodeExecutor{critic: graph.L2CriticRecord{Assessment: &graph.FailureEvidenceAssessment{
		FailureClass: graph.FailureDependency, EvidenceSufficient: true, RecommendedAction: "ask_user", CodeChangeRequired: false,
	}}}
	question, requiresRevision := adapter.recoveryAskQuestion()
	if !requiresRevision || question.ID != "aip-recovery-choice" || len(question.Options) != 2 {
		t.Fatalf("dependency recovery did not require a bounded user revision: %#v requires_revision=%t", question, requiresRevision)
	}
	if question.Options[0].Label != "创建新修订后继续" || strings.Contains(question.Prompt, "继续受限修正") {
		t.Fatalf("dependency recovery offered an unauthorized code retry: %#v", question)
	}
}

func TestRunNodeExecutorStopsL2RetryWhenSharedBuilderLedgerIsExhausted(t *testing.T) {
	ledger := graph.NewBuilderAttemptLedger(1)
	if _, ok := ledger.Reserve("initial-builder"); !ok {
		t.Fatal("failed to reserve the only Builder attempt")
	}
	adapter := &runNodeExecutor{
		request:     aipruntime.ExecutionRequest{AttemptLedger: ledger},
		publication: graph.L3OutcomePublication{Attempt: 1, EvidenceIDs: []string{"harness"}},
		critic:      graph.L2CriticRecord{Assessment: &graph.FailureEvidenceAssessment{FailureClass: graph.FailureImplementation, EvidenceSufficient: true, RecommendedAction: "retry_l3", CodeChangeRequired: true, EvidenceIDs: []string{"harness"}}},
	}
	got := adapter.applyHostL2RecoveryGuards(graph.L2ReplanRecord{Action: "retry_l3", Reason: "repair the implementation", EvidenceIDs: []string{"harness"}}, graph.GraphInstance{})
	if got.Action != "stop" || got.ProposedAction != "retry_l3" || !strings.Contains(got.HostOverrideReason, "builder-attempt-limit-exhausted") {
		t.Fatalf("L2 retry bypassed exhausted Builder ledger: %#v", got)
	}
}

func TestNativeGraphRunsMechanicalRepairBeforeChecker(t *testing.T) {
	intent := graphFixtureIntent()
	acceptance := graphFixtureAcceptance()
	task, execution, template, err := buildGraphArtifacts(intent, acceptance, contract.ScopeProposal{}, false)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := graph.Start(template, graph.GraphSeed{Request: "change one thing"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"inspect", "understand", "guidance"} {
		instance, err = advancePreparedGraphNode(context.Background(), instance, id, graph.Passed, "fixture", nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	instance, err = graph.FreezeTask(instance, frozenTaskSemantics(intent))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"freeze-task", "scope", "baseline", "verifier"} {
		instance, err = advancePreparedGraphNode(context.Background(), instance, id, graph.Passed, "fixture", nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	instance, err = advancePreparedGraphNode(context.Background(), instance, "acceptance-critic", graph.Skipped, "simple", nil)
	if err != nil {
		t.Fatal(err)
	}
	instance, err = graph.FreezeAcceptance(instance, task, execution)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"freeze-acceptance"} {
		instance, err = advancePreparedGraphNode(context.Background(), instance, id, graph.Passed, "fixture", nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	instance, err = advancePreparedGraphNode(context.Background(), instance, "plan", graph.Passed, "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	phases := &repairingExecutionPhases{result: aipruntime.ExecutionResult{
		State:   contract.StateReady,
		Receipt: aipruntime.VerificationReceipt{HarnessVerified: true},
		Attempts: []aipruntime.AttemptResult{{
			Checker: contract.CheckResult{Verdict: "pass"}, TechnicalPass: true, ScopeValid: true,
		}},
	}}
	adapter := &runNodeExecutor{session: phases}
	result, err := (graph.Runner{Executor: adapter, BeforeExecute: adapter.PrepareNode}).Run(context.Background(), instance)
	if err != nil {
		t.Fatalf("%v calls=%v", err, phases.calls)
	}
	want := []string{"precheck", "builder", "harness", "builder", "harness", "checker", "deliver"}
	if len(phases.calls) != len(want) {
		t.Fatalf("phase calls=%v want=%v", phases.calls, want)
	}
	for index := range want {
		if phases.calls[index] != want[index] {
			t.Fatalf("phase calls=%v want=%v", phases.calls, want)
		}
	}
	if result.State["deliver"].Signals["candidate_verified"] != "true" || result.State["builder"].Iterations != 2 {
		t.Fatalf("graph did not preserve repair evidence: %#v", result.State)
	}
	if result.State["outcome-critic"].Iterations != 1 || result.State["l1-arbitrate"].Iterations != 1 {
		t.Fatalf("repair bypassed coupled L2/L1 control: outcome=%#v l1=%#v", result.State["outcome-critic"], result.State["l1-arbitrate"])
	}
	if result.State["harness"].Signals["repair"] != "" {
		t.Fatalf("last harness state unexpectedly retained the repair signal: %#v", result.State["harness"])
	}
}

func TestNativeGraphRoutesCheckerFeedbackThroughL2AndL1BeforeRetry(t *testing.T) {
	intent := graphFixtureIntent()
	acceptance := graphFixtureAcceptance()
	task, execution, template, err := buildGraphArtifacts(intent, acceptance, contract.ScopeProposal{}, false)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := graph.Start(template, graph.GraphSeed{Request: "change one thing"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"inspect", "understand", "guidance"} {
		instance, err = advancePreparedGraphNode(context.Background(), instance, id, graph.Passed, "fixture", nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	instance, err = graph.FreezeTask(instance, frozenTaskSemantics(intent))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"freeze-task", "scope", "method-graph", "reflection", "baseline", "verifier"} {
		instance, err = advancePreparedGraphNode(context.Background(), instance, id, graph.Passed, "fixture", nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	instance, err = advancePreparedGraphNode(context.Background(), instance, "acceptance-critic", graph.Skipped, "simple", nil)
	if err != nil {
		t.Fatal(err)
	}
	instance, err = graph.FreezeAcceptance(instance, task, execution)
	if err != nil {
		t.Fatal(err)
	}
	instance, err = advancePreparedGraphNode(context.Background(), instance, "freeze-acceptance", graph.Passed, "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	instance, err = advancePreparedGraphNode(context.Background(), instance, "plan", graph.Passed, "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}

	phases := &checkerRepairingExecutionPhases{result: aipruntime.ExecutionResult{
		State: contract.StateReady, Receipt: aipruntime.VerificationReceipt{HarnessVerified: true},
		Attempts: []aipruntime.AttemptResult{{Checker: contract.CheckResult{Verdict: "pass"}, TechnicalPass: true, ScopeValid: true}},
	}}
	adapter := &runNodeExecutor{session: phases}
	var receipts []graph.NodeReceipt
	result, err := (graph.Runner{Executor: adapter, BeforeExecute: adapter.PrepareNode, OnReceipt: func(receipt graph.NodeReceipt) error {
		receipts = append(receipts, receipt)
		return nil
	}}).Run(context.Background(), instance)
	if err != nil {
		t.Fatalf("checker feedback recovery failed: %v calls=%v publication=%#v receipts=%#v", err, phases.calls, adapter.publication, receipts)
	}
	want := []string{"precheck", "builder", "harness", "checker", "builder", "harness", "checker", "deliver"}
	if !reflect.DeepEqual(phases.calls, want) {
		t.Fatalf("phase calls=%v want=%v", phases.calls, want)
	}
	if result.State["outcome-critic"].Iterations != 1 || result.State["l1-arbitrate"].Iterations != 1 {
		t.Fatalf("checker feedback bypassed L2/L1: outcome=%#v l1=%#v", result.State["outcome-critic"], result.State["l1-arbitrate"])
	}
	if result.State["builder"].Iterations != 2 || result.State["checker"].Iterations != 2 || result.State["deliver"].Signals["candidate_verified"] != "true" {
		t.Fatalf("checker feedback recovery did not reach bounded delivery: %#v", result.State)
	}
}

func TestNativeGraphRunsL2ReplanAsBoundedForwardBranchBeforeRetry(t *testing.T) {
	intent := graphFixtureIntent()
	acceptance := graphFixtureAcceptance()
	task, execution, template, err := buildGraphArtifacts(intent, acceptance, contract.ScopeProposal{}, false)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := graph.Start(template, graph.GraphSeed{Request: "change one thing"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"inspect", "understand", "guidance"} {
		instance, err = advancePreparedGraphNode(context.Background(), instance, id, graph.Passed, "fixture", nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	instance, err = graph.FreezeTask(instance, frozenTaskSemantics(intent))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"freeze-task", "scope", "baseline", "verifier"} {
		instance, err = advancePreparedGraphNode(context.Background(), instance, id, graph.Passed, "fixture", nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	instance, err = advancePreparedGraphNode(context.Background(), instance, "acceptance-critic", graph.Skipped, "simple", nil)
	if err != nil {
		t.Fatal(err)
	}
	instance, err = graph.FreezeAcceptance(instance, task, execution)
	if err != nil {
		t.Fatal(err)
	}
	instance, err = advancePreparedGraphNode(context.Background(), instance, "freeze-acceptance", graph.Passed, "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	instance, err = advancePreparedGraphNode(context.Background(), instance, "plan", graph.Passed, "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}

	phases := &repairingExecutionPhases{failures: 2, result: aipruntime.ExecutionResult{
		State: contract.StateReady, Receipt: aipruntime.VerificationReceipt{HarnessVerified: true},
		Attempts: []aipruntime.AttemptResult{{Checker: contract.CheckResult{Verdict: "pass"}, TechnicalPass: true, ScopeValid: true}},
	}}
	adapter := &runNodeExecutor{session: phases, roles: coupledRolePorts{
		OutcomeCritic: fixedReplanOutcomeCritic{},
		L2Replanner: &recordingL2Replanner{record: graph.L2ReplanRecord{
			Action: "retry_l3", Reason: "change the decomposition before retry",
			Instructions: "inspect the failed boundary and repair the smallest implicated branch",
		}},
	}}
	result, err := (graph.Runner{Executor: adapter, BeforeExecute: adapter.PrepareNode}).Run(context.Background(), instance)
	if err != nil {
		t.Fatalf("replan branch failed: %v calls=%v", err, phases.calls)
	}
	// The graph re-enters precheck, while the execution adapter mechanically
	// revalidates and preserves the existing isolated repair workspace without
	// invoking the lower-level precheck phase a second time.
	want := []string{"precheck", "builder", "harness", "builder", "harness", "builder", "harness", "checker", "deliver"}
	if !reflect.DeepEqual(phases.calls, want) {
		t.Fatalf("phase calls=%v want=%v", phases.calls, want)
	}
	if result.State["outcome-critic"].Iterations != 2 || result.State["l2-replan"].Iterations != 1 || result.State["precheck"].Iterations != 3 || result.State["builder"].Iterations != 3 || result.State["deliver"].Signals["candidate_verified"] != "true" {
		t.Fatalf("replan branch did not retry and deliver: %#v", result.State)
	}
}

func TestFailureEvidenceGateInspectsBeforeSpendingAnotherBuilderAttempt(t *testing.T) {
	tpl := graph.GraphTemplate{Version: "failure-evidence-gate/v1", Nodes: []graph.NodeTemplate{
		{ID: "builder", Kind: graph.NodeBuilder, Role: graph.RoleBuilder, Loop: &graph.LoopPolicy{MaxIterations: 3}, Contract: graph.PromptContract{Role: graph.RoleBuilder, OutputSchema: "patch"}},
		{ID: "harness", Kind: graph.NodeHarness, Role: graph.RoleHarness, Contract: graph.PromptContract{Role: graph.RoleHarness, OutputSchema: "receipt"}},
		{ID: "outcome-critic", Kind: graph.NodeOutcomeCritic, Role: graph.RoleCritic, Contract: graph.PromptContract{Role: graph.RoleCritic, OutputSchema: "assessment"}},
		{ID: "l1-arbitrate", Kind: graph.NodeL1Arbitration, Role: graph.RoleAligner, Contract: graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "decision"}},
		{ID: "outcome-inspect", Kind: graph.NodeOutcomeInspect, Role: graph.RoleHarness, EventOnly: true, Loop: &graph.LoopPolicy{MaxIterations: 2}, Contract: graph.PromptContract{Role: graph.RoleHarness, OutputSchema: "inspection"}},
	}, Edges: []graph.Edge{
		{From: "builder", To: "harness", Condition: "builder_succeeded"},
		{From: "harness", To: "outcome-critic", Condition: "needs_l2_critic"},
		{From: "outcome-critic", To: "l1-arbitrate", Condition: "critic_completed"},
		{From: "l1-arbitrate", To: "outcome-inspect", Condition: "inspect_runtime", Loop: true},
		{From: "outcome-inspect", To: "outcome-critic", Condition: "inspection_completed"},
		{From: "l1-arbitrate", To: "builder", Condition: "retry_l3", Loop: true},
	}}
	task := graph.FrozenTask{
		Goal: "repair a training launch", ObservableOutcomes: []string{"the training command starts"},
		Requirements: []string{"the training command starts"},
		RevisionHash: "revision",
	}
	execution := graph.ExecutionContract{Acceptance: []graph.AcceptanceItem{{ID: "training-start", Requirement: "the training command starts", Kind: "command", Expected: "the command starts"}}}
	instance, err := graph.Compile(tpl, task, execution)
	if err != nil {
		t.Fatal(err)
	}
	instance.TaskFrozen, instance.AcceptanceFrozen, instance.Sealed = true, true, true

	ledger := graph.NewBuilderAttemptLedger(3)
	phases := &inspectionRecoveryPhases{}
	critic := &sequencedOutcomeCritic{}
	l1 := &sequencedL1Arbiter{}
	adapter := &runNodeExecutor{
		request: aipruntime.ExecutionRequest{AttemptLedger: ledger}, session: phases,
		roles: coupledRolePorts{OutcomeCritic: critic, L1Arbiter: l1},
	}
	var nodes []string
	result, err := (graph.Runner{Executor: adapter, BeforeExecute: adapter.PrepareNode, OnReceipt: func(receipt graph.NodeReceipt) error {
		nodes = append(nodes, receipt.NodeID)
		return nil
	}}).Run(context.Background(), instance)
	if err != nil {
		t.Fatalf("failure evidence gate stopped: %v nodes=%v calls=%v", err, nodes, phases.calls)
	}
	wantNodes := []string{"builder", "harness", "outcome-critic", "l1-arbitrate", "builder", "harness", "outcome-critic", "l1-arbitrate", "outcome-inspect", "outcome-critic", "l1-arbitrate", "builder", "harness"}
	if !reflect.DeepEqual(nodes, wantNodes) {
		t.Fatalf("node order=%v want=%v", nodes, wantNodes)
	}
	if phases.builds != 3 || phases.verifications != 3 || critic.calls != 2 || l1.calls != 1 {
		t.Fatalf("unexpected recovery calls: builders=%d verifies=%d critics=%d l1=%d", phases.builds, phases.verifications, critic.calls, l1.calls)
	}
	for i, contextView := range critic.contexts {
		if contextView != "" {
			t.Fatalf("diagnosis call %d received old method/shared context: %q", i+1, contextView)
		}
	}
	if len(critic.publications) != 2 || len(critic.publications[0].PriorCanonicalDiffs) != 1 || critic.publications[0].PatchMetrics.ChangedFiles == 0 {
		t.Fatalf("second-attempt diagnosis did not receive two public diffs and patch facts: %#v", critic.publications)
	}
	if result.State["outcome-inspect"].Iterations != 1 || adapter.inspection.InputHash == "" {
		t.Fatalf("read-only inspection did not run exactly once: %#v inspection=%#v", result.State["outcome-inspect"], adapter.inspection)
	}
	reservations := ledger.Snapshot().Reservations
	if len(reservations) != 3 || reservations[0].Reason != "graph-node:builder" || reservations[1].Reason != "graph-node:builder" || reservations[2].Reason != "graph-node:builder" {
		t.Fatalf("Builder attempts were not reserved exactly at GraphRunner Builder entry: %#v", ledger.Snapshot())
	}
}

func TestDynamicMethodWorkPackageRunsWithIsolatedReceipt(t *testing.T) {
	item := graph.WorkPackage{
		ID: "inspect-api", Goal: "inspect API", Responsibility: graph.WorkResearch,
		ContextRefs: []string{"repository-index"}, ExpectedArtifacts: []string{"api-notes"},
	}
	template := graph.GraphTemplate{Version: "method-work-test/v1", Nodes: []graph.NodeTemplate{{
		ID: "work-inspect-api", Kind: graph.NodeResearch, Role: graph.RoleAligner, WorkPackageID: item.ID,
		Contract: graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "work-package-receipt", ForbiddenPowers: []string{"write-file", "declare-success"}},
	}}}
	instance, err := graph.Compile(
		template,
		graph.FrozenTask{Goal: "inspect", Requirements: []string{"inspect API"}, RevisionHash: "revision"},
		graph.ExecutionContract{Acceptance: []graph.AcceptanceItem{{ID: "inspect-api", Requirement: "inspect API", Kind: "artifact", Expected: "api notes"}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	instance.TaskFrozen, instance.AcceptanceFrozen, instance.Sealed = true, true, true
	executor := &runNodeExecutor{roles: coupledRolePorts{
		MethodWork: syntheticMethodWorkRunner{}, MethodTask: graph.FrozenTask{Goal: "inspect"},
		MethodPlan: graph.MethodPlan{Revision: 1, TaskHash: instance.FrozenTaskHash, Reason: "inspect", WorkPackages: []graph.WorkPackage{item}},
	}}
	result, err := (graph.Runner{Executor: executor, BeforeExecute: executor.PrepareNode}).Run(context.Background(), instance)
	if err != nil {
		t.Fatal(err)
	}
	if result.State["work-inspect-api"].Status != graph.Passed {
		t.Fatalf("dynamic package state = %#v", result.State["work-inspect-api"])
	}
	artifact, ok := executor.CoupledArtifact("work-inspect-api").(adapter.MethodWorkResult)
	if !ok || artifact.PackageID != item.ID || artifact.SessionID == "" {
		t.Fatalf("dynamic package artifact = %#v", executor.CoupledArtifact("work-inspect-api"))
	}
}

func TestDynamicMethodWorkPackageProjectsReferencedPublishedDependencyWithoutTranscript(t *testing.T) {
	design := graph.WorkPackage{
		ID: "design", Goal: "write a public design", Responsibility: graph.WorkL2,
		ContextRefs: []string{"frozen-task"}, ExpectedArtifacts: []string{"design-notes"},
	}
	critique := graph.WorkPackage{
		ID: "critique", Goal: "review the published design", Dependencies: []string{"design"}, Responsibility: graph.WorkCritic,
		ContextRefs: []string{"design-notes (artifact of design)"}, ExpectedArtifacts: []string{"critique-notes"},
	}
	unrelated := graph.WorkPackage{ID: "unrelated", Goal: "unrelated note", Responsibility: graph.WorkL2, ContextRefs: []string{"frozen-task"}, ExpectedArtifacts: []string{"unrelated-notes"}}
	runner := &recordingMethodWorkRunner{results: map[string]adapter.MethodWorkResult{
		"design": {
			PackageID: "design", Summary: "published toy design", Findings: []string{"use a seeded baseline"},
			Artifacts: []string{"design-notes"}, EvidenceIDs: []string{"frozen-task"}, StopReason: "package-complete",
			Transcript: "private design transcript must not cross contexts",
		},
		"critique": {
			PackageID: "critique", Summary: "design is reviewable", Findings: []string{"baseline is explicit"},
			Artifacts: []string{"critique-notes"}, EvidenceIDs: []string{"design"}, StopReason: "package-complete",
		},
		"unrelated": {
			PackageID: "unrelated", Summary: "unrelated published note", EvidenceIDs: []string{"frozen-task"}, StopReason: "package-complete",
		},
	}}
	executor := &runNodeExecutor{roles: coupledRolePorts{
		MethodWork: runner, MethodTask: graph.FrozenTask{Goal: "validate a toy"}, MethodContext: "base method context",
		MethodPlan: graph.MethodPlan{WorkPackages: []graph.WorkPackage{design, critique, unrelated}},
	}}
	instance := graph.GraphInstance{FrozenTaskHash: "task", RevisionHash: "revision"}
	for _, item := range []graph.WorkPackage{design, critique} {
		receipt, err := executor.executeMethodWorkPackage(context.Background(), graph.NodeTemplate{ID: "work-" + item.ID, WorkPackageID: item.ID}, instance)
		if err != nil || receipt.Status != graph.Passed {
			t.Fatalf("package %s receipt=%+v err=%v", item.ID, receipt, err)
		}
	}
	contextView := runner.contexts["critique"]
	for _, want := range []string{"base method context", "published toy design", "seeded baseline", "design-notes"} {
		if !strings.Contains(contextView, want) {
			t.Fatalf("Critic context omitted published dependency %q:\n%s", want, contextView)
		}
	}
	if strings.Contains(contextView, "private design transcript") {
		t.Fatalf("Critic context leaked a private method transcript:\n%s", contextView)
	}
	if strings.Contains(contextView, "unrelated published note") {
		t.Fatalf("Critic context leaked an unreferenced method result:\n%s", contextView)
	}
}

func TestAdvisoryMethodWorkEvidenceInsufficientDoesNotBlockBuilderPath(t *testing.T) {
	advice := graph.WorkPackage{
		ID: "advisory-review", Goal: "review an optional implementation concern", Responsibility: graph.WorkCritic,
		ContextRefs: []string{"frozen-task"}, ExpectedArtifacts: []string{"advisory-notes"},
	}
	writer := graph.WorkPackage{
		ID: "implement", Goal: "implement the task", Responsibility: graph.WorkL3,
		WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"candidate"}, VerificationRefs: []string{"acceptance"},
	}
	runner := &recordingMethodWorkRunner{results: map[string]adapter.MethodWorkResult{
		advice.ID: {
			PackageID: advice.ID, Summary: "the optional review lacks discriminating evidence",
			EvidenceIDs: []string{"frozen-task"}, StopReason: "evidence-insufficient",
		},
	}}
	executor := &runNodeExecutor{roles: coupledRolePorts{
		MethodWork: runner, MethodTask: graph.FrozenTask{Goal: "implement"}, MethodContext: "method context",
		MethodPlan: graph.MethodPlan{WorkPackages: []graph.WorkPackage{advice, writer}},
	}}
	receipt, err := executor.executeMethodWorkPackage(context.Background(), graph.NodeTemplate{ID: "work-" + advice.ID, WorkPackageID: advice.ID}, graph.GraphInstance{})
	if err != nil {
		t.Fatalf("optional method work stopped the task: receipt=%+v err=%v", receipt, err)
	}
	if receipt.Status != graph.Skipped || receipt.StopReason != "advisory-evidence-insufficient" || receipt.Signals["method_package_advisory"] != "true" {
		t.Fatalf("optional evidence gap must be an auditable skip, got %+v", receipt)
	}
	contextView, err := executor.methodBuilderContextView()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(contextView, "optional review lacks discriminating evidence") {
		t.Fatalf("incomplete advisory evidence leaked into Builder context: %s", contextView)
	}
}

func TestRequiredMethodWorkEvidenceInsufficientStillBlocksBuilderPath(t *testing.T) {
	preflight := graph.WorkPackage{
		ID: "required-preflight", Goal: "establish a required fact", Responsibility: graph.WorkL2,
		ContextRefs: []string{"frozen-task"}, ExpectedArtifacts: []string{"preflight-fact"},
	}
	writer := graph.WorkPackage{
		ID: "implement", Goal: "implement the task", Dependencies: []string{preflight.ID}, Responsibility: graph.WorkL3,
		WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"candidate"}, VerificationRefs: []string{"acceptance"},
	}
	runner := &recordingMethodWorkRunner{results: map[string]adapter.MethodWorkResult{
		preflight.ID: {
			PackageID: preflight.ID, Summary: "the required fact is unavailable",
			EvidenceIDs: []string{"frozen-task"}, StopReason: "evidence-insufficient",
		},
	}}
	executor := &runNodeExecutor{roles: coupledRolePorts{
		MethodWork: runner, MethodTask: graph.FrozenTask{Goal: "implement"},
		MethodPlan: graph.MethodPlan{WorkPackages: []graph.WorkPackage{preflight, writer}},
	}}
	receipt, err := executor.executeMethodWorkPackage(context.Background(), graph.NodeTemplate{ID: "work-" + preflight.ID, WorkPackageID: preflight.ID}, graph.GraphInstance{})
	if err == nil || receipt.Status != graph.Blocked || receipt.StopReason != "evidence-insufficient" {
		t.Fatalf("required method evidence gap must stop the task, receipt=%+v err=%v", receipt, err)
	}
}

func TestDynamicL3PackagesUseOneGraphRunnerBuilderAttempt(t *testing.T) {
	inspect := graph.WorkPackage{ID: "inspect", Goal: "inspect repository", Responsibility: graph.WorkResearch, ContextRefs: []string{"repository-index"}, ExpectedArtifacts: []string{"notes"}}
	first := graph.WorkPackage{ID: "create-core", Goal: "create core", Responsibility: graph.WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"core"}, VerificationRefs: []string{"acceptance"}}
	second := graph.WorkPackage{ID: "connect-core", Goal: "connect core", Dependencies: []string{first.ID}, Responsibility: graph.WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"integration"}, VerificationRefs: []string{"acceptance"}}
	ledger := graph.NewBuilderAttemptLedger(3)
	phases := &fakeMethodBuilderPhases{}
	executor := &runNodeExecutor{
		request: aipruntime.ExecutionRequest{AttemptLedger: ledger}, session: phases,
		methodBaseContext: "l3-frozen-view",
		roles:             coupledRolePorts{MethodContext: "l2-method-view", MethodPlan: graph.MethodPlan{TaskHash: "task", WorkPackages: []graph.WorkPackage{inspect, first, second}}},
		methodWorkResults: map[string]adapter.MethodWorkResult{"inspect": {PackageID: "inspect", Summary: "repository fact", EvidenceIDs: []string{"repository-index"}, StopReason: "package-complete", Transcript: "private transcript must not cross roles"}},
	}
	instance := graph.GraphInstance{FrozenTaskHash: "task", RevisionHash: "revision"}
	for _, item := range []graph.WorkPackage{first, second} {
		node := graph.NodeTemplate{ID: "work-" + item.ID, Kind: graph.NodeBuilder, Role: graph.RoleBuilder, WorkPackageID: item.ID}
		if err := executor.PrepareNode(node, instance); err != nil {
			t.Fatal(err)
		}
		receipt, err := executor.Execute(context.Background(), node, instance)
		if err != nil || receipt.Signals["builder_succeeded"] != "true" {
			t.Fatalf("package %s receipt=%+v err=%v", item.ID, receipt, err)
		}
	}
	finalizer := graph.NodeTemplate{ID: "builder", Kind: graph.NodeBuilder, Role: graph.RoleBuilder, WorkPackageID: "method-plan:hash"}
	if err := executor.PrepareNode(finalizer, instance); err != nil {
		t.Fatal(err)
	}
	receipt, err := executor.Execute(context.Background(), finalizer, instance)
	if err != nil || receipt.Signals["method_plan_finalized"] != "true" {
		t.Fatalf("finalizer receipt=%+v err=%v", receipt, err)
	}
	if !slices.Equal(phases.packages, []string{first.ID, second.ID}) {
		t.Fatalf("executed packages = %v", phases.packages)
	}
	if len(phases.contexts) != 2 || !strings.Contains(phases.contexts[0], "repository fact") || !strings.Contains(phases.contexts[0], "repository-index") || strings.Contains(phases.contexts[0], "private transcript") {
		t.Fatalf("L3 context did not receive the safe shared evidence projection: %q", phases.contexts)
	}
	if reservations := ledger.Snapshot().Reservations; len(reservations) != 1 || reservations[0].Reason != "graph-node:work-create-core" {
		t.Fatalf("method graph consumed the wrong Builder attempts: %+v", ledger.Snapshot())
	}
}

func TestNativeGraphKeepsGuidanceAndCriticInAuthorityOrder(t *testing.T) {
	template := buildGraphTemplate(false)
	got := make([]string, 0, len(template.Nodes))
	var guidance graph.NodeTemplate
	for _, node := range template.Nodes {
		got = append(got, node.ID)
		if node.ID == "guidance" {
			guidance = node
		}
	}
	want := []string{"inspect", "understand", "guidance", "freeze-task", "scope", "method-graph", "reflection", "baseline", "verifier", "acceptance-critic", "freeze-acceptance", "plan", "precheck", "builder", "harness", "checker", "l1-delivery-report", "deliver"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected native graph order:\n got %#v\nwant %#v", got, want)
	}
	if guidance.Loop == nil || guidance.Loop.MaxIterations != 5 {
		t.Fatalf("guidance is not a five-round bounded graph node: %#v", guidance)
	}
}

func TestRunNodeExecutorReplanPublishesBoundedContextAndRetries(t *testing.T) {
	adapter := &runNodeExecutor{publication: graph.L3OutcomePublication{Attempt: 1, EvidenceIDs: []string{"harness"}}, critic: graph.L2CriticRecord{Findings: []string{"retry policy missed boundary"}, Alternatives: []string{"preserve existing caller"}}, arbitration: graph.L1ArbitrationRecord{Reason: "need a different bounded decomposition"}}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "l2-replan", Kind: graph.NodeDiagnose, Role: graph.RoleAligner}, graph.GraphInstance{})
	if err != nil || receipt.Signals["retry_l3"] != "true" || !strings.Contains(adapter.decisionContext, "Frozen task") {
		t.Fatalf("replan receipt=%#v context=%q err=%v", receipt, adapter.decisionContext, err)
	}
}

func TestRunNodeExecutorReplanUsesFreshL2DecisionInsteadOfBlindRetry(t *testing.T) {
	replanner := &recordingL2Replanner{record: graph.L2ReplanRecord{
		Action: "stop",
		Reason: "the frozen verifier artifact is invalid and L3 has no legal repair",
	}}
	adapter := &runNodeExecutor{
		publication: graph.L3OutcomePublication{Attempt: 1, EvidenceIDs: []string{"harness"}},
		critic:      graph.L2CriticRecord{Findings: []string{"acceptance artifact is invalid"}, Recommendation: "replan_l2", EvidenceIDs: []string{"harness"}},
		arbitration: graph.L1ArbitrationRecord{Decision: "replan_l2", Reason: "L2 must decide a bounded recovery", EvidenceIDs: []string{"harness"}},
		roles:       coupledRolePorts{L2Replanner: replanner, L2Context: "fresh L2 context"},
	}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "l2-replan", Kind: graph.NodeDiagnose, Role: graph.RoleAligner}, graph.GraphInstance{})
	if err == nil || receipt.Status != graph.Blocked || receipt.StopReason != "l2-replan-stop" {
		t.Fatalf("replan receipt=%#v err=%v", receipt, err)
	}
	if !replanner.called || receipt.Signals["retry_l3"] == "true" {
		t.Fatalf("L2 replanner was bypassed: called=%t receipt=%#v", replanner.called, receipt)
	}
}

func TestL2ReplanRejectsUnchangedMethodCandidateAndEvidence(t *testing.T) {
	instructions := "repeat the same parser edit"
	publication := graph.L3OutcomePublication{
		Attempt: 1, PatchHash: "candidate", FailureFingerprint: "failure",
		Commands: []graph.PublicCommandEvidence{{ID: "test", ExitCode: 1}},
		Findings: []string{"same failure"}, EvidenceIDs: []string{"harness"},
	}
	adapter := &runNodeExecutor{
		publication: publication,
		roles: coupledRolePorts{MethodPlan: graph.MethodPlan{
			Revision: 1,
			TaskHash: "task",
			Reason:   "repair",
			WorkPackages: []graph.WorkPackage{{
				ID:                "implement",
				Goal:              "repair parser",
				Responsibility:    graph.WorkL3,
				WriteScopeRefs:    []string{"scope"},
				ExpectedArtifacts: []string{"patch"},
				VerificationRefs:  []string{"acceptance"},
			}},
		}},
	}
	previous := graph.FailureRecord{
		Attempt: 1, FailureFingerprint: "failure", CandidateHash: "candidate",
		MethodFingerprint: adapter.methodFingerprint(instructions), EvidenceHash: currentPublicationEvidenceHash(publication),
	}
	adapter.failureRecords = []graph.FailureRecord{previous}
	record := adapter.applyHostL2RecoveryGuards(graph.L2ReplanRecord{
		Action: "retry_l3", Instructions: instructions, EvidenceIDs: []string{"harness"},
	}, graph.GraphInstance{})
	if record.Action != "stop" || record.Recovery == nil || record.Recovery.Delta.Substantial() {
		t.Fatalf("unchanged recovery was not stopped: %#v", record)
	}

	changed := adapter.applyHostL2RecoveryGuards(graph.L2ReplanRecord{
		Action: "retry_l3", Instructions: "inspect the parser boundary before changing the branch", EvidenceIDs: []string{"harness"},
	}, graph.GraphInstance{})
	if changed.Action != "retry_l3" || changed.Recovery == nil || !changed.Recovery.Delta.Substantial() {
		t.Fatalf("substantial recovery was rejected: %#v", changed)
	}
}

func TestRunNodeExecutorResearchUsesOnlyPublishedOutcomeAndReturnsToL2(t *testing.T) {
	researcher := &recordingOutcomeResearcher{}
	adapter := &runNodeExecutor{
		publication: graph.L3OutcomePublication{Attempt: 1, EvidenceIDs: []string{"harness"}, Findings: []string{"public failure"}},
		critic:      graph.L2CriticRecord{Findings: []string{"need a source"}},
		roles:       coupledRolePorts{OutcomeResearch: researcher, L1Context: "fresh L1 view", L2Context: "fresh L2 view"},
	}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "outcome-research", Kind: graph.NodeResearch, Role: graph.RoleAligner}, graph.GraphInstance{})
	if err != nil || receipt.Signals["research_completed"] != "true" || !researcher.called {
		t.Fatalf("research receipt=%#v called=%t err=%v", receipt, researcher.called, err)
	}
	if researcher.publication.Attempt != 1 || researcher.critic.Findings[0] != "need a source" || researcher.context != "fresh L1 view" {
		t.Fatalf("research saw unexpected context: publication=%#v critic=%#v context=%q", researcher.publication, researcher.critic, researcher.context)
	}
	if !strings.Contains(adapter.roles.L2Context, "https://example.test/reference") || !strings.Contains(adapter.roles.L2Context, "frozen authority") {
		t.Fatalf("research was not republished as an advisory L2 context: %q", adapter.roles.L2Context)
	}
}

func TestRunNodeExecutorAttemptLimitPublishesActualStopReason(t *testing.T) {
	publication := graph.L3OutcomePublication{
		Attempt: 3, StopReason: "public-test-failed", EvidenceIDs: []string{"harness"},
	}
	critic := graph.L2CriticRecord{
		PublicationHash: graph.HashJSONOrEmpty(publication), Recommendation: "retry_l3", EvidenceIDs: []string{"harness"},
	}
	adapter := &runNodeExecutor{
		publication: publication,
		critic:      critic,
		roles: coupledRolePorts{L1Arbiter: fixedL1Arbiter{record: graph.L1ArbitrationRecord{
			Decision: "retry_l3", Reason: "retry L3 with the corrected runtime", Context: "retry L3 now",
		}}},
	}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "l1-arbitrate", Kind: graph.NodeL1Arbitration, Role: graph.RoleAligner}, graph.GraphInstance{})
	if err == nil || receipt.Status != graph.Blocked || receipt.StopReason != "l1-stop" {
		t.Fatalf("attempt limit receipt=%#v err=%v", receipt, err)
	}
	if adapter.arbitration.Decision != "stop" {
		t.Fatalf("decision=%q, want stop", adapter.arbitration.Decision)
	}
	if adapter.arbitration.ProposedDecision != "retry_l3" || adapter.arbitration.HostOverrideReason == "" {
		t.Fatalf("host override did not preserve the model proposal and mechanical reason: %#v", adapter.arbitration)
	}
	if strings.Contains(strings.ToLower(adapter.arbitration.Reason), "retry") || strings.Contains(strings.ToLower(adapter.arbitration.Context), "retry") {
		t.Fatalf("host stop retained contradictory retry explanation: %#v", adapter.arbitration)
	}
}

func TestRunNodeExecutorRoutesPublishedCapabilityGapToUserRevision(t *testing.T) {
	publication := graph.L3OutcomePublication{
		Attempt: 1, StopReason: "public-test-failed", EvidenceIDs: []string{"harness"},
		Commands: []graph.PublicCommandEvidence{{
			ID: "real-training-smoke", ExitCode: 2,
			Stdout: `dependency: image python3 cannot import torch: ModuleNotFoundError("No module named 'torch'")`,
		}},
	}
	critic := graph.L2CriticRecord{
		PublicationHash: graph.HashJSONOrEmpty(publication), Recommendation: "retry_l3", EvidenceIDs: []string{"harness"},
	}
	adapter := &runNodeExecutor{
		publication: publication,
		critic:      critic,
		roles: coupledRolePorts{L1Arbiter: fixedL1Arbiter{record: graph.L1ArbitrationRecord{
			Decision: "retry_l3", Reason: "retry with another interpreter", Context: "retry L3",
		}}},
	}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "l1-arbitrate", Kind: graph.NodeL1Arbitration, Role: graph.RoleAligner}, graph.GraphInstance{})
	if err != nil || receipt.Status != graph.Passed || receipt.Signals["ask_user"] != "true" {
		t.Fatalf("capability gap receipt=%#v err=%v", receipt, err)
	}
	if adapter.arbitration.Decision != "ask_user" || adapter.arbitration.ProposedDecision != "retry_l3" {
		t.Fatalf("capability gap was not routed to a user-authorized revision: %#v", adapter.arbitration)
	}
	if !strings.Contains(strings.ToLower(adapter.arbitration.HostOverrideReason), "frozen task revision") {
		t.Fatalf("capability override lacks the frozen-authority reason: %#v", adapter.arbitration)
	}
	question, requiresRevision := adapter.recoveryAskQuestion()
	if !requiresRevision || question.Options[0].Label != "创建新修订后继续" {
		t.Fatalf("Host fallback classification did not preserve the required user revision: %#v", question)
	}
}

func TestRunNodeExecutorAskUserRecoveryKeepsFrozenAuthority(t *testing.T) {
	adapter := &runNodeExecutor{publication: graph.L3OutcomePublication{EvidenceIDs: []string{"harness"}}, roles: coupledRolePorts{
		Interactive: true,
		Ask: func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
			if len(questions) != 1 || questions[0].ID != "aip-recovery-choice" {
				t.Fatalf("unexpected question=%#v", questions)
			}
			return []event.AskAnswer{{QuestionID: "aip-recovery-choice", Selected: []string{"继续受限修正"}}}, nil
		},
	}}
	receipt, err := adapter.Execute(context.Background(), graph.NodeTemplate{ID: "ask-user-recovery", Kind: graph.NodeAskValue, Role: graph.RoleAligner}, graph.GraphInstance{})
	if err != nil || receipt.Signals["retry_l3"] != "true" || !strings.Contains(adapter.decisionContext, "Frozen task") {
		t.Fatalf("ask receipt=%#v context=%q err=%v", receipt, adapter.decisionContext, err)
	}
}
