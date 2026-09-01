package native

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/control"
	"reasonix/internal/event"
)

const l1CorrectionRequest = "从零创建一个本地训练实验，只在新实验目录写入；验收必须包含 forward、loss、gradient、参数更新和 checkpoint 重载。"

func TestTaskFreezerRecompilesTypedL1CorrectionBeforeFirstFreeze(t *testing.T) {
	initialBrief := `{"intent_summary":"创建一个本地训练实验","state_change_required":true,"requirements":["在新实验目录实现训练原型","执行 forward、loss、gradient 和参数更新"],"non_goals":["不限制外部平台"],"unknowns":[],"evidence_refs":["source:user-request"]}`
	revisedBrief := `{"intent_summary":"创建仅在新实验目录写入的本地训练实验","state_change_required":true,"requirements":["只在新实验目录实现训练原型","执行 forward、loss、gradient 和参数更新","checkpoint 必须能够重新加载"],"non_goals":["不接入外部平台"],"unknowns":[],"evidence_refs":["source:user-request","source:user-correction"]}`

	backend := testutil.NewMock("l1-correction-test", testutil.Turn{Text: initialBrief}, testutil.Turn{Text: revisedBrief})
	var answers []string
	var recordedCorrections []string
	result, intake, err := freezeL1CorrectionFixture(t, backend, func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		if len(questions) != 1 || !strings.HasPrefix(questions[0].ID, "aip-understanding-") {
			t.Fatalf("unexpected question: %#v", questions)
		}
		answers = append(answers, questions[0].ID)
		answer := "不要接入外部平台；checkpoint 重载是必须验收。"
		if len(answers) == 2 {
			answer = understandingConfirmedLabel
		}
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{answer}}}, nil
	}, func(_ context.Context, reply string) {
		recordedCorrections = append(recordedCorrections, reply)
	})
	if err != nil {
		t.Logf("alignment error artifact: %s", taskFreezerArtifactText(intake.Store.Dir, "alignment-error.json"))
		t.Fatalf("freeze: %v", err)
	}
	if len(answers) != 2 {
		t.Fatalf("understanding confirmations=%d, want 2", len(answers))
	}
	if got := backend.CallCount(); got != 2 {
		t.Fatalf("aligner calls=%d, want initial plus one re-alignment", got)
	}
	if len(recordedCorrections) != 1 || !strings.Contains(recordedCorrections[0], "不要接入外部平台") {
		t.Fatalf("parent correction bridge=%#v", recordedCorrections)
	}
	if !result.Graph.TaskFrozen || result.Graph.FrozenTaskHash == "" {
		t.Fatalf("task did not freeze after final confirmation: %#v", result.Graph)
	}
	if result.Graph.State["builder"].Status != graph.Pending {
		t.Fatalf("builder ran before scope/acceptance: %#v", result.Graph.State["builder"])
	}
	if !strings.Contains(result.Draft.RawRequest, "不要接入外部平台") {
		t.Fatalf("frozen draft lost typed correction: %q", result.Draft.RawRequest)
	}
	draftJSON, _ := json.Marshal(result.Draft)
	for _, want := range []string{"只在新实验目录写入", "checkpoint 重载是必须验收", "不要接入外部平台"} {
		if !strings.Contains(string(draftJSON), want) {
			t.Fatalf("user-authored meaning was not compiled into FrozenTask: missing %q in %s", want, draftJSON)
		}
	}
	for _, advisory := range []string{"只在新实验目录实现训练原型", "checkpoint 必须能够重新加载"} {
		if strings.Contains(string(draftJSON), advisory) {
			t.Fatalf("model-authored paraphrase became frozen authority: %q in %s", advisory, draftJSON)
		}
	}

	for _, name := range []string{
		"idea-brief-understanding-initial.json",
		"meaning-frame-understanding-initial.json",
		"l1-understanding-correction-01.json",
		"l1-understanding-correction-01-compiled.json",
		"idea-brief-understanding-revision-01.json",
		"meaning-frame-understanding-revision-01.json",
		"l1-understanding-revision-01-confirmation.json",
		"frozen-task-semantics.json",
	} {
		if _, statErr := os.Stat(filepath.Join(intake.Store.Dir, name)); statErr != nil {
			t.Fatalf("missing correction artifact %s: %v", name, statErr)
		}
	}

	var correction l1UnderstandingCorrectionReceipt
	readJSONForTaskFreezerTest(t, filepath.Join(intake.Store.Dir, "l1-understanding-correction-01-compiled.json"), &correction)
	if correction.Status != "compiled" || correction.InitialMeaningFrameHash == "" || correction.RevisedRequestHash == "" || correction.RevisedIntentID != result.Draft.ID {
		t.Fatalf("correction receipt did not link revisions: %#v", correction)
	}
	var publication contract.L1UnderstandingPublication
	readJSONForTaskFreezerTest(t, filepath.Join(intake.Store.Dir, "l1-understanding.json"), &publication)
	if publication.ConfirmationStatus != "confirmed" || publication.UserResponse != understandingConfirmedLabel {
		t.Fatalf("final L1 confirmation=%#v", publication)
	}
	requests := backend.Requests()
	if len(requests) != 2 || !strings.Contains(providerRequestText(requests[1]), "不要接入外部平台") {
		t.Fatalf("typed correction did not reach re-alignment call: %#v", requests)
	}
}

func TestTaskFreezerReturnsToReadOnlyAfterConfirmedCorrection(t *testing.T) {
	initialBrief := `{"intent_summary":"修复 API 响应慢问题","state_change_required":true,"requirements":["降低 API 延迟"],"non_goals":[],"unknowns":[],"evidence_refs":["source:user-request"]}`
	revisedBrief := `{"intent_summary":"只诊断 API 响应慢的原因","state_change_required":false,"requirements":["基于现有证据说明原因"],"non_goals":["不修改工程"],"unknowns":[],"evidence_refs":["source:user-request","source:user-correction"]}`
	backend := testutil.NewMock("l1-read-only-correction", testutil.Turn{Text: initialBrief}, testutil.Turn{Text: revisedBrief})
	answers := 0

	result, intake, err := freezeL1CorrectionFixture(t, backend, func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		answers++
		answer := "我只想定位原因，不要修改代码。"
		if answers == 2 {
			answer = understandingConfirmedLabel
		}
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{answer}}}, nil
	}, nil)
	if err != nil {
		t.Fatalf("freeze read-only correction: %v", err)
	}
	if result.Brief.StateChangeRequired == nil || *result.Brief.StateChangeRequired {
		t.Fatalf("confirmed read-only correction did not withdraw execution admission: %#v", result.Brief)
	}
	if result.Graph.TaskFrozen || result.Graph.FrozenTaskHash != "" {
		t.Fatalf("read-only correction froze an Execute task: %#v", result.Graph)
	}
	if _, statErr := os.Stat(filepath.Join(intake.Store.Dir, "frozen-task-semantics.json")); !os.IsNotExist(statErr) {
		t.Fatalf("read-only correction wrote frozen task semantics: %v", statErr)
	}
}

func TestTaskFreezerWithdrawsExecutionWhenInitialUnderstandingIsReadOnly(t *testing.T) {
	brief := `{"intent_summary":"只诊断 API 响应慢的原因","run_required":false,"state_change_required":false,"requirements":["基于现有证据说明原因"],"non_goals":["不修改工程"],"unknowns":[],"evidence_refs":["source:user-request"]}`
	backend := testutil.NewMock("l1-initial-read-only", testutil.Turn{Text: brief})

	result, intake, err := freezeL1CorrectionFixture(t, backend, func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{understandingConfirmedLabel}}}, nil
	}, nil)
	if err != nil {
		t.Fatalf("freeze initial read-only understanding: %v", err)
	}
	if result.Graph.TaskFrozen || result.Graph.FrozenTaskHash != "" {
		t.Fatalf("initial read-only understanding froze an Execute task: %#v", result.Graph)
	}
	if _, statErr := os.Stat(filepath.Join(intake.Store.Dir, "execution-admission-withdrawn.json")); statErr != nil {
		t.Fatalf("missing withdrawn execution receipt: %v", statErr)
	}
}

func TestTaskFreezerFreezesDurableReadOnlyRunWithoutMutationIntent(t *testing.T) {
	runRequired, stateChangeRequired := true, false
	admission := contract.NormalizeBrief(contract.IdeaBrief{
		IntentSummary:       "审计整个项目并交付带证据的报告",
		RunRequired:         &runRequired,
		StateChangeRequired: &stateChangeRequired,
		Requirements:        []string{"跨步骤检查项目", "保留进度", "交付带证据的结论"},
		NonGoals:            []string{"不修改工程"},
		EvidenceRefs:        []string{"source:user-request"},
	})
	result, intake, err := freezeL1CorrectionFixtureWithAdmission(t, nil, func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{understandingConfirmedLabel}}}, nil
	}, nil, &admission)
	if err != nil {
		t.Fatalf("freeze durable read-only Run: %v", err)
	}
	if !result.Graph.TaskFrozen || result.Graph.FrozenTaskHash == "" {
		t.Fatalf("durable read-only work was reduced to transient exploration: %#v", result.Graph)
	}
	if result.Brief.StateChangeRequired == nil || *result.Brief.StateChangeRequired {
		t.Fatalf("durable read-only Run gained mutation intent: %#v", result.Brief)
	}
	if _, statErr := os.Stat(filepath.Join(intake.Store.Dir, "execution-admission-withdrawn.json")); !os.IsNotExist(statErr) {
		t.Fatalf("durable read-only Run wrote withdrawal receipt: %v", statErr)
	}
}

func TestTaskFreezerStopsAfterSecondTypedL1CorrectionWithoutFreezing(t *testing.T) {
	brief := `{"intent_summary":"创建一个本地训练实验","requirements":["在新实验目录实现训练原型"],"non_goals":[],"unknowns":[],"evidence_refs":["source:user-request"]}`
	backend := testutil.NewMock("l1-correction-limit", testutil.Turn{Text: brief}, testutil.Turn{Text: brief})
	var recordedCorrections []string
	_, intake, err := freezeL1CorrectionFixture(t, backend, func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		if len(questions) != 1 {
			t.Fatalf("unexpected questions: %#v", questions)
		}
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{"仍需补充另一条边界"}}}, nil
	}, func(_ context.Context, reply string) {
		recordedCorrections = append(recordedCorrections, reply)
	})
	if err == nil || !strings.Contains(err.Error(), "understanding-correction-limit") {
		t.Logf("alignment error artifact: %s", taskFreezerArtifactText(intake.Store.Dir, "alignment-error.json"))
		t.Fatalf("freeze error=%v, want bounded correction stop", err)
	}
	if got := backend.CallCount(); got != 2 {
		t.Fatalf("aligner calls=%d, want initial plus one bounded re-alignment", got)
	}
	if len(recordedCorrections) != 1 {
		t.Fatalf("parent correction bridge=%#v, want only first correction", recordedCorrections)
	}
	if _, statErr := os.Stat(filepath.Join(intake.Store.Dir, "frozen-task-semantics.json")); !os.IsNotExist(statErr) {
		t.Fatalf("task froze despite a second unresolved correction: %v", statErr)
	}
	if intake.Store.Status.State != contract.StateNeedsInput || intake.Store.Status.StopReason != "understanding-correction-limit" {
		t.Fatalf("terminal state=%#v", intake.Store.Status)
	}
}

func TestTaskFreezerLiteralL1PauseStopsBeforeFreeze(t *testing.T) {
	brief := `{"intent_summary":"创建一个本地训练实验","requirements":["在新实验目录实现训练原型"],"non_goals":[],"unknowns":[],"evidence_refs":["source:user-request"]}`
	backend := testutil.NewMock("l1-pause", testutil.Turn{Text: brief})
	var recordedCorrections []string
	_, intake, err := freezeL1CorrectionFixture(t, backend, func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		if len(questions) != 1 {
			t.Fatalf("unexpected questions: %#v", questions)
		}
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{understandingRevisionLabel}}}, nil
	}, func(_ context.Context, reply string) {
		recordedCorrections = append(recordedCorrections, reply)
	})
	if err == nil || !strings.Contains(err.Error(), "understanding-revision-required") {
		t.Fatalf("freeze error=%v, want literal pause stop", err)
	}
	if got := backend.CallCount(); got != 1 {
		t.Fatalf("aligner calls=%d, want no re-alignment call after literal pause", got)
	}
	if len(recordedCorrections) != 0 {
		t.Fatalf("literal pause was recorded as a typed correction: %#v", recordedCorrections)
	}
	if _, statErr := os.Stat(filepath.Join(intake.Store.Dir, "frozen-task-semantics.json")); !os.IsNotExist(statErr) {
		t.Fatalf("task froze despite literal pause: %v", statErr)
	}
	if intake.Store.Status.State != contract.StateNeedsInput || intake.Store.Status.StopReason != "understanding-revision-required" {
		t.Fatalf("terminal state=%#v", intake.Store.Status)
	}
}

func freezeL1CorrectionFixture(
	t *testing.T,
	backend *testutil.MockProvider,
	ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error),
	record func(context.Context, string),
) (taskFreezeResult, runIntakeResult, error) {
	return freezeL1CorrectionFixtureWithAdmission(t, backend, ask, record, nil)
}

func freezeL1CorrectionFixtureWithAdmission(
	t *testing.T,
	backend *testutil.MockProvider,
	ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error),
	record func(context.Context, string),
	admission *contract.IdeaBrief,
) (taskFreezeResult, runIntakeResult, error) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("local test fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	coordinator := &Coordinator{
		Factory:       &Factory{Provider: backend, SystemPrompt: "AIP test", MaxSteps: 3},
		ProjectRoot:   root,
		StoreHome:     t.TempDir(),
		Budget:        contract.Money{Amount: 1, Currency: "CNY"},
		MaxModelCalls: 6,
		MaxSteps:      3,
		Model:         "test-model",
		Provider:      "test-provider",
	}
	request := control.AIPRunRequest{
		Input: l1CorrectionRequest, RawInput: l1CorrectionRequest, WorkspaceRoot: root,
		Interactive: true, Ask: ask, RecordUserSemanticReply: record, AdmissionBrief: admission,
	}
	intake, err := (RunIntake{Coordinator: coordinator, Compiler: GraphCompiler{}}).Start(context.Background(), request)
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	// This fixture exercises the bounded correction protocol itself. Explicit
	// A2 assurance makes that checkpoint structural without relying on words
	// such as "from zero" or "training" in the request.
	intake.Assurance = userAssurancePreference{Explicit: true, Requested: graph.AssuranceA2}
	prepared, err := advancePreparedGraphNodePersisted(context.Background(), intake.Graph, "inspect", graph.Passed, "fixture-inspection-complete", nil, nil, intake.Journal, "project-inspection.json")
	if err != nil {
		t.Fatalf("prepare inspect node: %v", err)
	}
	intake.Graph = prepared
	inspection, err := aipruntime.InspectProjectMetadata(intake.Root, nil)
	if err != nil {
		t.Fatalf("metadata inspection: %v", err)
	}
	result, freezeErr := (TaskFreezer{Coordinator: coordinator}).Freeze(context.Background(), taskFreezeInput{
		Request: intake.Request, Assurance: intake.Assurance, Interaction: InteractionPolicy{TaskMode: TaskModeExecute}, Root: intake.Root,
		Route: intake.Route, Inspection: inspection,
		Budget: intake.Budget, Store: intake.Store, Graph: intake.Graph, Journal: intake.Journal,
	})
	return result, intake, freezeErr
}

func readJSONForTaskFreezerTest(t *testing.T, path string, target any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

func providerRequestText(request any) string {
	data, _ := json.Marshal(request)
	return string(data)
}

func taskFreezerArtifactText(dir, name string) string {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err.Error()
	}
	return string(data)
}
