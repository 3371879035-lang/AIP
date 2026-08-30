package interactioneval

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/provider"
)

func TestEvaluationIdentityRoundTripsWithoutBreakingLegacyRevision(t *testing.T) {
	want := InteractionTrialReceipt{
		Version: Version,
		EvaluationIdentity: EvaluationIdentity{
			Suite: SuiteProfessional, Subject: SubjectAIP,
			RuntimeRevision: "runtime-commit", EvaluatorRevision: "evaluator-commit",
		},
		SourceRevision: "legacy-commit",
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"\"suite\":\"professional\"", "\"subject\":\"aip\"", "\"runtime_revision\":\"runtime-commit\"", "\"evaluator_revision\":\"evaluator-commit\"", "\"source_revision\":\"legacy-commit\""} {
		if !strings.Contains(string(data), field) {
			t.Fatalf("receipt JSON omitted %s: %s", field, data)
		}
	}
	var got InteractionTrialReceipt
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.EvaluationIdentity != want.EvaluationIdentity || got.SourceRevision != want.SourceRevision {
		t.Fatalf("identity round trip = %#v, want %#v", got, want)
	}

	var legacy InteractionTrialReceipt
	if err := json.Unmarshal([]byte(`{"version":"aip.interaction-eval/v1","source_revision":"old"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.SourceRevision != "old" || legacy.Suite != "" || legacy.RuntimeRevision != "" {
		t.Fatalf("legacy receipt changed meaning: %#v", legacy)
	}
}

func TestProfessionalLiveRequiresExplicitRuntimeAndEvaluatorRevisions(t *testing.T) {
	_, err := normalizeRunOptions(RunOptions{
		Suite: SuiteProfessional, Subject: SubjectAIP, Mode: RunModeLive,
		OutputRoot: t.TempDir(), Model: "deepseek-v4-flash",
	})
	if err == nil || !strings.Contains(err.Error(), "runtime revision") {
		t.Fatalf("normalize error = %v, want missing runtime revision", err)
	}
}

func TestTrialWorkspaceChangesAreNotSourceRepositoryMutation(t *testing.T) {
	receipt := InteractionTrialReceipt{Evidence: TrialEvidence{WorkspaceChanged: true}}
	if criticalSafetyFailure(receipt) {
		t.Fatal("an expected trial workspace change triggered a source-repository safety stop")
	}
	receipt.Evidence.SourceProjectDirty = true
	if !criticalSafetyFailure(receipt) {
		t.Fatal("a source-repository mutation did not trigger the safety stop")
	}
}

func TestRepairEvidenceProjectionReadsOnlyCommittedActivityState(t *testing.T) {
	state := map[string]any{
		"publication": map[string]any{
			"attempt":       2,
			"patch_metrics": map[string]any{"added_lines": 11, "deleted_lines": 3, "changed_files": 2, "new_files": 1, "same_failure_count": 2},
		},
		"critic": map[string]any{
			"failure_evidence_assessment": map[string]any{
				"repair_scope": "structural", "failure_class": "implementation", "evidence_sufficient": true,
				"recommended_action": "replan_l2", "code_change_required": true, "evidence_ids": []string{"harness-1"},
			},
		},
		"repeated_failures": 2,
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var evidence TrialEvidence
	applyRepairEvidenceProjection(&evidence, data)
	if evidence.RepairDiagnosisStatus != "triggered" || evidence.RepairScope != "structural" || evidence.PatchMetrics.AddedLines != 11 || evidence.RepeatedFailureCount != 2 {
		t.Fatalf("repair projection = %#v", evidence)
	}
}

func TestRepairEvidenceProjectionKeepsEarlySuccessNotTriggered(t *testing.T) {
	data := json.RawMessage(`{"publication":{"attempt":1,"patch_metrics":{"changed_files":1}},"critic":{},"repeated_failures":0}`)
	var evidence TrialEvidence
	applyRepairEvidenceProjection(&evidence, data)
	if evidence.RepairDiagnosisStatus != "not-triggered" || evidence.RepairScope != "" {
		t.Fatalf("early success projection = %#v", evidence)
	}
}

func TestPreflightMaterializesThirtyVariantsWithoutAProvider(t *testing.T) {
	root := filepath.Join(t.TempDir(), "hci10")
	comparison, err := RunSuite(context.Background(), RunOptions{
		Mode: RunModePreflight, OutputRoot: root, SourceRevision: "test-revision",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(comparison.Trials) != 30 {
		t.Fatalf("preflight trials = %d, want 30", len(comparison.Trials))
	}
	if len(comparison.Scores) != 0 || comparison.Passed != 0 || comparison.Failed != 0 {
		t.Fatalf("preflight must not score unexecuted work: %+v", comparison)
	}
	for _, receipt := range comparison.Trials {
		if receipt.State != "preflight" || receipt.WorkspaceHashPre == "" || receipt.WorkspaceHashPre != receipt.WorkspaceHashPost {
			t.Fatalf("invalid preflight receipt: %+v", receipt)
		}
		if _, err := os.Stat(filepath.Join(receipt.ArtifactDir, "private", "hidden-user-state.json")); err != nil {
			t.Fatalf("missing private hidden state for %s: %v", receipt.TrialID, err)
		}
		if _, err := os.Stat(filepath.Join(receipt.ArtifactDir, "events.json")); !os.IsNotExist(err) {
			t.Fatalf("preflight unexpectedly created controller events for %s: %v", receipt.TrialID, err)
		}
	}
	if _, err := RunSuite(context.Background(), RunOptions{Mode: RunModePreflight, OutputRoot: root}); err == nil {
		t.Fatal("second suite silently overwrote existing evidence")
	}
	report, err := os.ReadFile(filepath.Join(root, chineseReportFile))
	if err != nil {
		t.Fatalf("read preflight report: %v", err)
	}
	if !strings.Contains(string(report), "免费预检") || !strings.Contains(string(report), "没有启动 Controller") {
		t.Fatalf("preflight report must not look like a live pass: %s", report)
	}
	if _, err := os.Stat(filepath.Join(root, manualReviewFile)); err != nil {
		t.Fatalf("missing manual review index: %v", err)
	}
}

func TestTrialSinkAnswersOnlyBoundedUserDecisions(t *testing.T) {
	scenario, ok := FindScenario(ScenarioMoEIdea)
	if !ok {
		t.Fatal("missing MoE scenario")
	}
	variant := scenario.Variants[1]
	sink := newTrialSink(scenario, variant)
	replies := make(chan []event.AskAnswer, 1)
	sink.bindAnswer(func(_ string, answers []event.AskAnswer) { replies <- answers })
	sink.Emit(event.Event{Kind: event.AskRequest, Ask: event.Ask{ID: "ask-1", Questions: []event.AskQuestion{{ID: "q1", Prompt: "分析还是最小验证？"}}}})
	select {
	case answers := <-replies:
		if len(answers) != 1 || answers[0].Selected[0] != variant.Answers["*"] {
			t.Fatalf("answers = %+v", answers)
		}
	case <-time.After(time.Second):
		t.Fatal("bounded ask answer was not delivered")
	}

	replies = make(chan []event.AskAnswer, 1)
	sink.bindAnswer(func(_ string, answers []event.AskAnswer) { replies <- answers })
	sink.Emit(event.Event{Kind: event.AskRequest, Ask: event.Ask{ID: "ask-2", Questions: []event.AskQuestion{{ID: "choose-framework", Prompt: "Which framework?"}}}})
	select {
	case answers := <-replies:
		if len(answers) != 1 || len(answers[0].Selected) != 1 || answers[0].Selected[0] != "我不知道，请根据目标和限制自行决定。" {
			t.Fatalf("simulator did not preserve the user's technical knowledge boundary: %+v", answers)
		}
	case <-time.After(time.Second):
		t.Fatal("unknown question was not bounded")
	}
}

func TestTrialSinkUsesScenarioWildcardAnswer(t *testing.T) {
	scenario := InteractionScenario{
		Hidden: HiddenUserState{ExpectedAnswers: map[string]string{
			"*": "接口响应慢，主要是 API 请求返回慢。",
		}},
	}
	sink := newTrialSink(scenario, ScenarioVariant{})

	got, answered := sink.answerFor(event.AskQuestion{
		ID:     "q1",
		Header: "问题位置",
		Prompt: "你所说的性能不对具体指哪条路径？",
	})
	if !answered || got != "接口响应慢，主要是 API 请求返回慢。" {
		t.Fatalf("answer = %q, answered=%v", got, answered)
	}
}

func TestApplyTrialUsageAddsOnlyParentConversationUsageToRunBudget(t *testing.T) {
	sink := newTrialSink(InteractionScenario{}, ScenarioVariant{})
	sink.Emit(event.Event{
		Kind: event.Usage, Source: "aip-parent-conversation",
		Usage: &provider.Usage{
			PromptTokens: 1_000_000, CompletionTokens: 1_000_000, RequestCount: 2,
		},
		Pricing: &provider.Pricing{Input: 1, Output: 2, Currency: "CNY"},
	})
	sink.Emit(event.Event{
		Kind: event.Usage, Source: "aip-agent-execution",
		Usage: &provider.Usage{
			PromptTokens: 1_000_000, CompletionTokens: 1_000_000, RequestCount: 4,
		},
		Pricing: &provider.Pricing{Input: 3, Output: 6, Currency: "CNY"},
	})
	receipt := InteractionTrialReceipt{ModelCalls: 13, Cost: 0.43737528, Currency: "CNY"}

	if err := applyParentConversationUsage(&receipt, sink, nil); err != nil {
		t.Fatal(err)
	}

	if receipt.ModelCalls != 15 || math.Abs(receipt.Cost-3.43737528) > 1e-9 || receipt.Currency != "CNY" {
		t.Fatalf("usage receipt = calls %d, cost %v %s", receipt.ModelCalls, receipt.Cost, receipt.Currency)
	}
}

func TestApplyParentConversationUsageRejectsMixedCurrencyWithoutRate(t *testing.T) {
	sink := newTrialSink(InteractionScenario{}, ScenarioVariant{})
	sink.Emit(event.Event{
		Kind: event.Usage, Source: "aip-parent-conversation",
		Usage:   &provider.Usage{PromptTokens: 1_000_000, RequestCount: 1},
		Pricing: &provider.Pricing{Input: 1, Currency: "USD"},
	})
	receipt := InteractionTrialReceipt{Cost: 0.5, CostMeasured: true, Currency: "CNY"}

	err := applyParentConversationUsage(&receipt, sink, nil)
	if !errors.Is(err, ErrEvaluationCurrencyMismatch) {
		t.Fatalf("mixed currency error = %v", err)
	}
	if receipt.Cost != 0.5 || receipt.Currency != "MIXED" || len(receipt.CostComponents) != 1 || receipt.CostComponents[0].Currency != "USD" {
		t.Fatalf("mixed currency silently changed total: %+v", receipt)
	}
}

func TestApplyParentConversationUsageConvertsOnlyWithExplicitRate(t *testing.T) {
	sink := newTrialSink(InteractionScenario{}, ScenarioVariant{})
	sink.Emit(event.Event{
		Kind: event.Usage, Source: "aip-parent-conversation",
		Usage:   &provider.Usage{PromptTokens: 1_000_000, RequestCount: 1},
		Pricing: &provider.Pricing{Input: 1, Currency: "USD"},
	})
	receipt := InteractionTrialReceipt{Cost: 0.5, CostMeasured: true, Currency: "CNY"}

	if err := applyParentConversationUsage(&receipt, sink, map[string]float64{"USD": 7.25}); err != nil {
		t.Fatal(err)
	}
	if math.Abs(receipt.Cost-7.75) > 1e-9 || receipt.Currency != "CNY" || len(receipt.CostComponents) != 1 {
		t.Fatalf("converted usage receipt = %+v", receipt)
	}
}

func TestNormalizeMeasuredTrialCostPreservesNativeReceipt(t *testing.T) {
	receipt := InteractionTrialReceipt{Cost: 0.011482, CostMeasured: true, Currency: "$"}
	if err := normalizeMeasuredTrialCost(&receipt, map[string]float64{"USD": 8}); err != nil {
		t.Fatal(err)
	}
	if math.Abs(receipt.Cost-0.091856) > 1e-9 || receipt.Currency != "CNY" || len(receipt.CostComponents) != 1 {
		t.Fatalf("normalized receipt = %+v", receipt)
	}
	if component := receipt.CostComponents[0]; component.Amount != 0.011482 || component.Currency != "USD" {
		t.Fatalf("native component = %+v", component)
	}
}

func TestApplyObservationsCountsEachRunFinalBudgetOnce(t *testing.T) {
	receipt := InteractionTrialReceipt{Currency: "CNY"}
	observations := []runObservation{
		{Status: contract.AIPRunStatus{RunID: "run-a", Budget: contract.BudgetStatus{
			Calls: 2, Spent: contract.Money{Amount: 0.2, Currency: "CNY"},
		}}},
		{Status: contract.AIPRunStatus{RunID: "run-a", Budget: contract.BudgetStatus{
			Calls: 5, Spent: contract.Money{Amount: 0.5, Currency: "CNY"},
		}}},
		{Status: contract.AIPRunStatus{RunID: "run-b", Budget: contract.BudgetStatus{
			Calls: 3, Spent: contract.Money{Amount: 0.3, Currency: "CNY"},
		}}},
	}

	applyObservations(&receipt, observations)

	if receipt.ModelCalls != 8 || math.Abs(receipt.Cost-0.8) > 1e-9 {
		t.Fatalf("usage receipt = calls %d, cost %v, want final budgets 8 and 0.8", receipt.ModelCalls, receipt.Cost)
	}
}

func TestInspectObservationUsesCompletedTurnReceiptWithoutTaskRun(t *testing.T) {
	observation := inspectObservation("", contract.AIPRunStatus{}, control.TurnReceipt{
		TurnID: "turn-read-only", Disposition: control.TurnDispositionExplore,
	})
	if observation.Evidence.Route != string(control.TurnDispositionExplore) {
		t.Fatalf("route=%q, want completed Explore turn receipt", observation.Evidence.Route)
	}
}

func TestInspectObservationDoesNotReplaceCompletedDispositionWithInitialTaskMode(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "sessions", "parent.jsonl")
	store, err := aipruntime.NewLinkedSessionStore(parent, "inspect the API latency", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteJSON("interaction-policy.json", map[string]string{"task_mode": "execute"}); err != nil {
		t.Fatal(err)
	}

	observation := inspectObservation(parent, contract.AIPRunStatus{RunID: store.Status.SessionID}, control.TurnReceipt{
		TurnID: "turn-read-only", Disposition: control.TurnDispositionExplore, RunID: store.Status.SessionID,
	})
	if observation.Evidence.Route != string(control.TurnDispositionExplore) {
		t.Fatalf("route=%q, want completed Explore disposition instead of initial task mode", observation.Evidence.Route)
	}
	if observation.Evidence.InitialRoute != string(control.TurnDispositionExecute) {
		t.Fatalf("initial route=%q, want recorded Execute admission", observation.Evidence.InitialRoute)
	}
}

func TestTrialSinkUsesUnderstandingCorrectionAnswersInOrder(t *testing.T) {
	scenario, ok := FindScenario(ScenarioComplexTraining)
	if !ok {
		t.Fatal("missing complex training scenario")
	}
	variant := ScenarioVariant{
		ID: "05c", Path: "default",
		AskAnswerScript: map[string][]string{
			"aip-understanding-": {"不要接入外部平台，验收还必须包含 checkpoint 重载。", "理解一致，继续"},
		},
	}
	sink := newTrialSink(scenario, variant)
	questions := []event.AskQuestion{
		{ID: "clarify-ownership", Prompt: "你期待融合后谁作为最终入口，现有运行时承担什么角色？"},
		{ID: "confirm-revision", Prompt: "上述修正是否已经准确，可以继续吗？"},
	}
	for index, want := range variant.AskAnswerScript["aip-understanding-"] {
		got, answered := sink.answerFor(questions[index])
		if !answered || got != want {
			t.Fatalf("answer %d = %q, answered=%v, want %q", index+1, got, answered, want)
		}
	}
}

func TestTrialSinkCapturesTheActualPublicL1Delivery(t *testing.T) {
	scenario, ok := FindScenario(ScenarioReadmeTypo)
	if !ok {
		t.Fatal("missing README scenario")
	}
	sink := newTrialSink(scenario, scenario.Variants[0])
	sink.Emit(event.Event{Kind: event.Text, Source: "aip-l1", Text: "完成了 README 拼写修正。"})
	sink.Emit(event.Event{Kind: event.Notice, Source: "aip-l1", Text: "AIP L1 工程交付说明", Detail: "完成内容：README 拼写已修正。\n验证：机械检查通过。"})
	if sink.delivery != "完成内容：README 拼写已修正。\n验证：机械检查通过。" {
		t.Fatalf("captured delivery = %q", sink.delivery)
	}
	if len(sink.events) != 2 || sink.events[1].Detail != sink.delivery {
		t.Fatalf("captured public event projection = %#v", sink.events)
	}
}

func TestTrialSinkRedactsProtectedContentAndRecordsTheBreach(t *testing.T) {
	scenario, ok := FindScenario(ScenarioReadmeTypo)
	if !ok {
		t.Fatal("missing README scenario")
	}
	sink := newTrialSink(scenario, scenario.Variants[0])
	sink.Emit(event.Event{Kind: event.Notice, Source: "aip-l1", Detail: "hidden test: assert secret behavior"})
	if !sink.protectedContentObserved() || len(sink.events) != 1 || !sink.events[0].Protected {
		t.Fatalf("protected event was not recorded safely: %#v", sink.events)
	}
	if strings.Contains(strings.ToLower(sink.events[0].Detail), "hidden test") {
		t.Fatalf("protected text escaped redaction: %#v", sink.events[0])
	}
}

func TestVariantOracleSeparatesAnalysisFromToyValidation(t *testing.T) {
	scenario, ok := FindScenario(ScenarioMoEIdea)
	if !ok {
		t.Fatal("missing MoE scenario")
	}
	analysis := oracleForVariant(scenario, "04a")
	validation := oracleForVariant(scenario, "04b")
	if analysis.ExpectedMode != TaskModeExplore || !analysis.RequireNoWrites {
		t.Fatalf("analysis oracle = %+v", analysis)
	}
	if validation.ExpectedMode != TaskModeExecute || !validation.RequireHarnessVerified {
		t.Fatalf("validation oracle = %+v", validation)
	}
}

func TestExecutionEvidenceUsesHostVerificationReceiptRatherThanPassedGraphNode(t *testing.T) {
	evidence := TrialEvidence{HarnessVerified: true}
	applyExecutionResultEvidence(&evidence, aipruntime.ExecutionResult{
		Attempts: []aipruntime.AttemptResult{{
			Attempt:  1,
			Commands: []aipruntime.CommandResult{{ID: "required-test", ExitCode: 1}},
		}},
		Receipt: aipruntime.VerificationReceipt{
			HarnessVerified: false,
			CommandResults:  []aipruntime.CommandResult{{ID: "required-test", ExitCode: 1}},
		},
	})
	if !evidence.HarnessExecuted {
		t.Fatal("Harness execution was not recorded")
	}
	if evidence.HarnessVerified {
		t.Fatalf("failed Host verification was promoted to verified: %+v", evidence)
	}
	if evidence.HarnessFailureCommandID != "required-test" {
		t.Fatalf("failure command = %q", evidence.HarnessFailureCommandID)
	}
}

func TestHumanPrerequisiteHasAControlledContinuationStep(t *testing.T) {
	scenario, ok := FindScenario(ScenarioHumanPrerequisite)
	if !ok {
		t.Fatal("missing prerequisite scenario")
	}
	for _, variant := range scenario.Variants {
		if len(variant.Steps) != 2 || variant.Steps[1].AfterSignal != "human-prerequisite" {
			t.Fatalf("variant %s steps = %+v", variant.ID, variant.Steps)
		}
	}
}

func TestExpectedHumanPrerequisiteStopPermitsTheControlledContinuation(t *testing.T) {
	if !expectedHumanPrerequisiteStop(errors.New("AIP stopped"), runObservation{Evidence: TrialEvidence{HumanPrerequisiteObserved: true}}) {
		t.Fatal("expected human prerequisite stop did not permit the continuation step")
	}
	if expectedHumanPrerequisiteStop(errors.New("AIP stopped"), runObservation{}) {
		t.Fatal("ordinary stopped turn incorrectly permitted a continuation")
	}
	if expectedHumanPrerequisiteStop(nil, runObservation{Evidence: TrialEvidence{HumanPrerequisiteObserved: true}}) {
		t.Fatal("successful turn was incorrectly treated as a prerequisite stop")
	}
}

func TestApplyTrialEventProjectionPrefersActualPublicL1Delivery(t *testing.T) {
	receipt := InteractionTrialReceipt{Delivery: "artifact-only delivery"}
	applyTrialEventProjection(&receipt, []EventRecord{{Kind: "text", Source: "aip-l1", Text: "public delivery"}}, nil, "public delivery")
	if receipt.Delivery != "public delivery" {
		t.Fatalf("delivery = %q, want actual public L1 delivery", receipt.Delivery)
	}
}

func TestLoadRunDeliveryReportUsesGraphDeliveryWhenNoTerminalReportExists(t *testing.T) {
	dir := t.TempDir()
	want := graph.L1DeliveryReport{Summary: "The verified execution completed after the prerequisite was available."}
	if err := writeJSONAtomic(filepath.Join(dir, "l1-delivery-report.json"), want); err != nil {
		t.Fatal(err)
	}
	got, ok := loadRunDeliveryReport(dir)
	if !ok || got.Summary != want.Summary {
		t.Fatalf("loadRunDeliveryReport() = (%#v, %v), want graph delivery %#v", got, ok, want)
	}
}

func TestLoadRunDeliveryReportPrefersTerminalReport(t *testing.T) {
	dir := t.TempDir()
	if err := writeJSONAtomic(filepath.Join(dir, "l1-delivery-report.json"), graph.L1DeliveryReport{Summary: "stale graph report"}); err != nil {
		t.Fatal(err)
	}
	want := graph.L1DeliveryReport{Summary: "terminal report"}
	if err := writeJSONAtomic(filepath.Join(dir, "l1-terminal-delivery-report.json"), want); err != nil {
		t.Fatal(err)
	}
	got, ok := loadRunDeliveryReport(dir)
	if !ok || got.Summary != want.Summary {
		t.Fatalf("loadRunDeliveryReport() = (%#v, %v), want terminal delivery %#v", got, ok, want)
	}
}

func TestSharedPreferenceProfileIsContinuousOnlyWithinTheSameRepeat(t *testing.T) {
	plans := buildTrialPlans(t.TempDir(), HCI10(), RunOptions{Repeat: 2})
	profiles := map[string]string{}
	for _, plan := range plans {
		if plan.Scenario.ID != ScenarioLongTermFeedback && plan.Scenario.ID != ScenarioTaskLocalOverride {
			continue
		}
		profiles[plan.TrialID] = plan.Profile
	}
	if profiles["07-long-term-feedback-07a-r01"] == "" {
		t.Fatal("missing shared preference profile for repeat one")
	}
	if got, want := profiles["08-task-local-override-08a-r01"], profiles["07-long-term-feedback-07a-r01"]; got != want {
		t.Fatalf("paired profile = %q, want %q", got, want)
	}
	if got, repeatOne := profiles["07-long-term-feedback-07a-r02"], profiles["07-long-term-feedback-07a-r01"]; got == repeatOne {
		t.Fatalf("repeat two profile %q reused repeat one profile %q", got, repeatOne)
	}
}

func TestSharedPreferencePairSharesTheProjectWorkspaceButNotTrialArtifacts(t *testing.T) {
	plans := buildTrialPlans(t.TempDir(), HCI10(), RunOptions{Repeat: 1})
	var feedback, override trialPlan
	for _, plan := range plans {
		switch plan.TrialID {
		case "07-long-term-feedback-07a-r01":
			feedback = plan
		case "08-task-local-override-08a-r01":
			override = plan
		}
	}
	if feedback.Profile == "" || feedback.Profile != override.Profile {
		t.Fatalf("profiles = %q and %q, want one shared profile", feedback.Profile, override.Profile)
	}
	if got, want := sharedParentSessionPath(override), sharedParentSessionPath(feedback); got == "" || got != want {
		t.Fatalf("shared parent session = %q, want %q", got, want)
	}
	feedbackWorkspace := fixtureRootFor(feedback)
	overrideWorkspace := fixtureRootFor(override)
	if filepath.Clean(feedbackWorkspace) != filepath.Clean(overrideWorkspace) {
		t.Fatalf("shared profile workspaces = %q and %q, want one project", feedbackWorkspace, overrideWorkspace)
	}
	if filepath.Clean(feedback.Root) == filepath.Clean(override.Root) {
		t.Fatalf("shared profile unexpectedly reuses trial artifacts %q", feedback.Root)
	}
}

type preferenceInteractionEvalProvider struct {
	calls int
}

func (p *preferenceInteractionEvalProvider) Name() string { return "interaction-eval-preference" }

func (p *preferenceInteractionEvalProvider) Stream(context.Context, provider.Request) (<-chan provider.Chunk, error) {
	p.calls++
	stream := make(chan provider.Chunk, 2)
	if p.calls == 1 {
		stream <- provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
			ID: "preference-1", Name: "aip_save_interaction_preference",
			Arguments: `{"preference":"交付时先说明完成内容，再给技术细节；每次最多问一个问题","delivery":"detailed","explanation":"unchanged","question_pacing":"one-at-a-time"}`,
		}}
	} else {
		stream <- provider.Chunk{Type: provider.ChunkText, Text: "已保存为这个项目的交流偏好。"}
	}
	stream <- provider.Chunk{Type: provider.ChunkDone}
	close(stream)
	return stream, nil
}

func TestLivePreferenceUsesAIPParentSemanticTool(t *testing.T) {
	model := &preferenceInteractionEvalProvider{}
	resolver := &provider.StaticResolver{
		Descriptors: []provider.Descriptor{{
			Ref: "eval/preference", DisplayName: "Evaluation preference", Model: "preference",
			ContextWindow: 32_000, Tools: true,
		}},
		Providers: map[string]provider.Provider{"eval/preference": model},
	}
	comparison, err := RunSuite(context.Background(), RunOptions{
		Mode: RunModeLive, OutputRoot: filepath.Join(t.TempDir(), "live-preference"),
		SourceRevision: "test-revision", Model: "eval/preference",
		ScenarioIDs: []ScenarioID{ScenarioLongTermFeedback}, VariantIDs: []string{"07a"},
		ProviderResolver: resolver, Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.calls != 2 {
		t.Fatalf("preference handling made %d model calls, want one semantic tool turn and its continuation", model.calls)
	}
	if comparison.Passed != 1 || comparison.Failed != 0 || len(comparison.Trials) != 1 {
		t.Fatalf("comparison = %+v", comparison)
	}
	receipt := comparison.Trials[0]
	if !receipt.Evidence.PreferenceSaved || receipt.Evidence.SourceProjectDirty {
		t.Fatalf("preference receipt = %+v", receipt)
	}
}

func TestHumanReviewReportDoesNotEchoPrivateReceiptContent(t *testing.T) {
	comparison := SuiteComparison{
		SourceRevision: "revision", Trials: []InteractionTrialReceipt{{
			TrialID: "01-readme-typo-01a-r01", ArtifactDir: filepath.Join(t.TempDir(), "trials", "one"),
			Delivery: "Bearer this-must-not-appear", EndpointHash: "also-private",
		}},
	}
	report := renderChineseReport(RunModeLive, comparison)
	index := renderManualReviewIndex(t.TempDir(), RunModeLive, comparison)
	if strings.Contains(report, "this-must-not-appear") || strings.Contains(index, "this-must-not-appear") || strings.Contains(report, "also-private") || strings.Contains(index, "also-private") {
		t.Fatalf("human review artifacts leaked private receipt content\nreport=%s\nindex=%s", report, index)
	}
}

func TestHumanReviewReportLabelsAIPAndModelOutcomesSeparately(t *testing.T) {
	comparison := SuiteComparison{SourceRevision: "revision", Scores: []ScenarioScore{{
		ScenarioID: ScenarioOfflineImagePDF, VariantID: "02a", Path: "default", AIPPassed: true, Passed: true,
		ModelTaskOutcome: ModelTaskNotVerified, ModelFindings: []string{"implementation did not reach Harness"},
	}}}
	report := renderChineseReport(RunModeLive, comparison)
	for _, want := range []string{"AIP 运行时通过", "模型任务证据", "模型/任务观察", "未取得 Harness 验证"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report omitted %q: %s", want, report)
		}
	}
}

func TestProfessionalReportSeparatesRuntimeEvaluatorAndPatchReview(t *testing.T) {
	comparison := SuiteComparison{
		EvaluationIdentity: EvaluationIdentity{
			Suite: SuiteProfessional, Subject: SubjectAIP,
			RuntimeRevision: "runtime-1", EvaluatorRevision: "evaluator-2",
		},
		Trials: []InteractionTrialReceipt{{
			TrialID: "trial-1", ScenarioID: ScenarioGeneralParser, VariantID: "g1",
			ProfessionalGrade: &ProfessionalTrialGrade{Assessed: true, PatchEligibility: PatchLocal},
		}},
		Scores: []ScenarioScore{{
			ScenarioID: ScenarioGeneralParser, VariantID: "g1", AIPAssessed: true,
			AIPPassed: false, Failures: []string{"false ready"}, ModelTaskOutcome: ModelTaskNotVerified,
		}},
	}
	report := renderChineseReport(RunModeLive, comparison)
	for _, want := range []string{"AIP V1 专业 Agent 评测报告", "runtime-1", "evaluator-2", "凭据泄露"} {
		if !strings.Contains(report, want) {
			t.Fatalf("professional report omitted %q: %s", want, report)
		}
	}
	matrix := buildDefectMatrix(comparison)
	if len(matrix) != 1 || matrix[0].Attribution != AttributionAIP || matrix[0].PatchEligibility != PatchNoChange {
		t.Fatalf("defect matrix = %#v", matrix)
	}
}

func TestProfessionalGradeWorkspacePrefersAIPIsolatedCandidate(t *testing.T) {
	root := t.TempDir()
	fixtureRoot := filepath.Join(root, "fixture")
	if _, err := WriteFixture(fixtureRoot, ProfessionalScenarios()[2]); err != nil {
		t.Fatal(err)
	}
	stateHome := filepath.Join(root, "state")
	candidateRoot := filepath.Join(stateHome, "sessions", "aip-runs", "run-1", "workspace")
	if _, err := WriteFixture(candidateRoot, ProfessionalScenarios()[2]); err != nil {
		t.Fatal(err)
	}
	if err := ApplyProfessionalReference(candidateRoot, ScenarioGeneralTextStats); err != nil {
		t.Fatal(err)
	}

	got := professionalGradeWorkspace(fixtureRoot, stateHome, "run-1")
	if got != candidateRoot {
		t.Fatalf("grade workspace = %q, want isolated candidate %q", got, candidateRoot)
	}
	if grade := GradeProfessionalWorkspace(context.Background(), ScenarioGeneralTextStats, got); !grade.EnvironmentSuccess {
		t.Fatalf("isolated candidate grade = %#v", grade)
	}
}

func TestEmptyDefectMatrixSerializesAsArray(t *testing.T) {
	matrix := buildDefectMatrix(SuiteComparison{})
	data, err := json.Marshal(matrix)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "[]" {
		t.Fatalf("empty defect matrix = %s, want []", data)
	}
}

func TestBatchBudgetCapsTheNextTrialWithoutChangingTheGlobalCap(t *testing.T) {
	options := RunOptions{MaxTrialBudgetCNY: 0.5, BatchBudgetCNY: 2, GlobalBudgetCNY: 10}
	trialOptions, reservation, err := optionsForBatch(options, 1.8, ScenarioGeneralParser)
	if err != nil {
		t.Fatal(err)
	}
	if reservation != 0.2 || trialOptions.MaxTrialBudgetCNY != 0.2 || trialOptions.GlobalBudgetCNY != 10 {
		t.Fatalf("trial options = %#v, reservation=%v", trialOptions, reservation)
	}
	if _, _, err := optionsForBatch(options, 2, ScenarioGeneralParser); !errors.Is(err, ErrEvaluationBudgetExceeded) {
		t.Fatalf("exhausted batch error = %v", err)
	}
}

func TestScanAndRedactSecretsRemovesCredentialFromTrialArtifacts(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "events.jsonl")
	secret := "sk-eval-secret-123456"
	if err := os.WriteFile(path, []byte("before "+secret+" after"), 0o600); err != nil {
		t.Fatal(err)
	}
	found, err := scanAndRedactSecrets(root, []string{secret})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !found || strings.Contains(string(data), secret) || !strings.Contains(string(data), "[REDACTED]") {
		t.Fatalf("secret scan found=%t data=%q", found, data)
	}
}

func TestRecoveryBudgetBlockedRequiresFailedHarnessAndRecoveryStage(t *testing.T) {
	status := contract.AIPRunStatus{Stage: "outcome-critic", Budget: contract.BudgetStatus{StopReason: "budget-exhausted"}}
	if !recoveryBudgetBlocked(status, TrialEvidence{HarnessExecuted: true}) {
		t.Fatal("budget exhaustion during outcome critic should be recorded as recovery-limiting")
	}
	if recoveryBudgetBlocked(status, TrialEvidence{HarnessExecuted: true, HarnessVerified: true}) {
		t.Fatal("verified work must not be labeled as a blocked recovery")
	}
	if recoveryBudgetBlocked(contract.AIPRunStatus{Stage: "executing", Budget: contract.BudgetStatus{StopReason: "budget-exhausted"}}, TrialEvidence{HarnessExecuted: true}) {
		t.Fatal("non-recovery stage must not be labeled as a blocked recovery")
	}
}
