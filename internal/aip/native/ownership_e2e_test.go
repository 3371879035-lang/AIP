package native

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/control"
	"reasonix/internal/event"
)

// These tests describe product ownership at the AIP/Worker boundary. They are
// intentionally independent of a particular model, programming language, or
// document parser.

type replaceableOwnershipWorker struct {
	request aipruntime.WorkerRequest
}

func (w *replaceableOwnershipWorker) Execute(_ context.Context, request aipruntime.WorkerRequest) (aipruntime.WorkerResult, error) {
	w.request = request
	return aipruntime.WorkerResult{Text: "done", SessionID: "mock-worker", CallID: "mock-call"}, nil
}

type startingOwnershipWorker struct {
	called  bool
	request aipruntime.WorkerRequest
}

func (w *startingOwnershipWorker) Execute(_ context.Context, request aipruntime.WorkerRequest) (aipruntime.WorkerResult, error) {
	w.called = true
	w.request = request
	output := filepath.Join(request.WorkspaceRoot, "output", "summary.json")
	if err := os.MkdirAll(filepath.Dir(output), 0o700); err != nil {
		return aipruntime.WorkerResult{}, err
	}
	if err := os.WriteFile(output, []byte("{\"total\":5}\n"), 0o600); err != nil {
		return aipruntime.WorkerResult{}, err
	}
	return aipruntime.WorkerResult{Text: "candidate created", SessionID: "mock-worker", CallID: "mock-call"}, nil
}

type ownershipPassChecker struct{}

func (ownershipPassChecker) Review(_ context.Context, input checker.Input) (contract.CheckReview, error) {
	result := contract.CheckResult{
		Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID,
		Phase: input.Phase, Verdict: "pass",
	}
	return contract.CheckReview{Result: result, ActualSessionID: input.CheckerSessionID}, nil
}

type ownershipFactory struct{}

func (ownershipFactory) NewAIPController(context.Context, string, adapter.ReasonixOptions, control.AIPRole, control.AIPPolicySpec, event.Sink) (*control.Controller, error) {
	return nil, errors.New("unexpected model controller construction in ownership fixture")
}

func TestOwnershipE2ECoordinatorDependsOnWorkerPortNotReasonix(t *testing.T) {
	mock := &replaceableOwnershipWorker{}
	coordinator := &Coordinator{Worker: mock, WorkerKind: "reasonix"}
	selected, err := coordinator.worker(nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if selected != mock {
		t.Fatalf("Coordinator selected %T instead of the injected Worker port", selected)
	}
	authority := contract.AuthorityEnvelope{
		ProjectRoot:  t.TempDir(),
		Capabilities: []contract.AuthorityCapability{contract.AuthorityReadLocal},
		ReadRoots:    []string{"."},
	}
	if _, err := selected.Execute(context.Background(), aipruntime.WorkerRequest{AuthorityEnvelope: authority}); err != nil {
		t.Fatal(err)
	}
	if mock.request.AuthorityEnvelope.ProjectRoot != authority.ProjectRoot {
		t.Fatalf("AIP Authority was not passed unchanged through the Worker port: %+v", mock.request.AuthorityEnvelope)
	}
}

func TestOwnershipE2EExplicitUserInputSurvivesAIPAuthority(t *testing.T) {
	root := t.TempDir()
	inputPath, err := control.SaveAttachmentBytesInRoot(root, "research-plan.docx", []byte("user supplied input"))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := authorityEnvelopeFromProfile(root, contract.AuthorityProfileAutomatic, []contract.AuthorityInput{{
		ID: "input-document", Kind: contract.AuthorityInputFile, LocalPath: filepath.Join(root, filepath.FromSlash(inputPath)),
		DisplayName:  "research-plan.docx",
		Capabilities: []contract.AuthorityCapability{contract.AuthorityReadLocal, contract.AuthorityDiscloseModel},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !authorityAllowsReadPath(envelope, inputPath) {
		t.Fatalf("explicit user input %q is not readable under the AIP authority: %+v", inputPath, envelope)
	}
	if authorityAllowsPath(envelope, inputPath, envelope.WriteRoots) {
		t.Fatalf("read-only user input %q unexpectedly inherited project write authority", inputPath)
	}
}

func TestOwnershipE2EExplicitInputIsMaterializedIntoWorkerWorkspace(t *testing.T) {
	root := t.TempDir()
	inputPath, err := control.SaveAttachmentBytesInRoot(root, "research-plan.docx", []byte("user supplied input"))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := authorityEnvelopeFromProfile(root, contract.AuthorityProfileAutomatic, []contract.AuthorityInput{{
		ID: "input-document", Kind: contract.AuthorityInputFile, LocalPath: filepath.Join(root, filepath.FromSlash(inputPath)),
		DisplayName:  "research-plan.docx",
		Capabilities: []contract.AuthorityCapability{contract.AuthorityReadLocal, contract.AuthorityDiscloseModel},
	}})
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := aipruntime.PrepareEmptyRestrictedIsolatedWorkspace(root, filepath.Join(t.TempDir(), "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	workspace, err = aipruntime.MaterializeAuthorizedInputs(workspace, envelope)
	if err != nil {
		t.Fatal(err)
	}
	projected := authorityEnvelopeForWorkspace(envelope, workspace)
	workerPath := workspace.InputPaths["input-document"]
	if data, readErr := os.ReadFile(workerPath); readErr != nil || string(data) != "user supplied input" {
		t.Fatalf("materialized input data=%q err=%v", data, readErr)
	}
	gate := control.NewAIPPermissionGate(workspace.Root, control.AIPPolicySpec{
		Authority: projected, ReadRoots: projected.ReadRoots, DeniedRoots: projected.DeniedRoots, ReadOnly: true,
	})
	allow, reason, err := gate.Check(context.Background(), "read_file", json.RawMessage(`{"path":"`+filepath.ToSlash(workerPath)+`"}`), true)
	if err != nil || !allow {
		t.Fatalf("worker input read allow=%t reason=%q err=%v", allow, reason, err)
	}
}

func TestOwnershipE2EConfirmedNormalTaskReachesWorkerWithoutMethodGate(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "tasks.csv"), []byte("task,status\na,done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("legacy check: unavailable-runtime --verify old-output\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runRequired, stateChangeRequired := true, true
	brief := contract.IdeaBrief{
		Version: contract.Version, RawRequest: "summarize tasks.csv",
		IntentSummary:       "create an offline task summary",
		RunRequired:         &runRequired,
		StateChangeRequired: &stateChangeRequired,
		Requirements: []string{
			"read tasks.csv without changing it",
			"count rows by status",
			"create output/summary.json",
		},
		NonGoals: []string{"network access"},
	}
	worker := &startingOwnershipWorker{}
	coordinator := &Coordinator{
		ProjectRoot: root, StoreHome: t.TempDir(), Provider: "test-provider", Model: "test-model",
		Budget: contract.Money{Amount: 1, Currency: "CNY"}, Factory: ownershipFactory{}, Worker: worker,
		Checker: ownershipPassChecker{}, SyntheticProvider: "ownership-fixture",
	}
	request := control.AIPRunRequest{
		Input: "summarize tasks.csv", RawInput: "summarize tasks.csv", Mode: control.AIPModeNormal,
		WorkspaceRoot: root, AuthorityProfile: contract.AuthorityProfileAutomatic,
		Interactive: true, UserRecorded: true, AdmissionBrief: &brief,
		Ask: func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
			answers := make([]event.AskAnswer, 0, len(questions))
			for _, question := range questions {
				if len(question.Options) == 0 {
					t.Fatalf("AIP asked a decision without options: %#v", question)
				}
				answers = append(answers, event.AskAnswer{QuestionID: question.ID, Selected: []string{question.Options[0].Label}})
			}
			return answers, nil
		},
	}

	err := coordinator.Run(context.Background(), request)
	if !worker.called {
		t.Fatalf("confirmed normal task never reached the Worker: err=%v status=%+v", err, coordinator.Status())
	}
	if len(worker.request.Commands) != 0 {
		t.Fatalf("historical project commands were frozen before the Worker chose a method: %#v", worker.request.Commands)
	}
	if !authorityAllowsPath(worker.request.AuthorityEnvelope, "output/summary.json", worker.request.AuthorityEnvelope.CreateRoots) {
		t.Fatalf("Worker did not receive AIP create authority for its chosen output: %#v", worker.request.AuthorityEnvelope)
	}
	if data, readErr := os.ReadFile(filepath.Join(worker.request.WorkspaceRoot, "output", "summary.json")); readErr != nil || !strings.Contains(string(data), "\"total\":5") {
		t.Fatalf("AIP did not retain the Worker candidate: data=%q err=%v", data, readErr)
	}
	status := coordinator.Status()
	if status.StopReason == "method-scope-planning-failed" || status.StopReason == "scope-violation" {
		t.Fatalf("legacy method/scope policy still terminated the Run: err=%v status=%+v", err, status)
	}
	if status.DeliveryState != contract.DeliveryStateCandidate || status.VerificationState != contract.VerificationStateUnverified {
		t.Fatalf("candidate/evidence states were collapsed after execution: err=%v status=%+v", err, status)
	}
}

func TestOwnershipE2EAttemptFailureDoesNotTerminateRun(t *testing.T) {
	request := aipruntime.ExecutionRequest{TaskView: aipruntime.WorkerTaskView{
		ProgramID: "program-1", SemanticSHA256: "semantic", GraphSHA256: "graph",
	}}
	result := aipruntime.ExecutionResult{
		State: contract.StateExecuting,
		Attempts: []aipruntime.AttemptResult{{
			Attempt: 1, WorkerSession: "worker-1", WorkerCall: "call-1",
		}},
	}
	instance := graph.GraphInstance{
		Template: graph.GraphTemplate{Nodes: []graph.NodeTemplate{{ID: "method-work"}}},
		State: map[string]graph.GraphState{
			"method-work": {Status: graph.Failed, Reason: "method-work-failed"},
		},
	}
	receipt := graph.NodeReceipt{NodeID: "method-work", Status: graph.Failed, StopReason: "method-work-failed"}

	got := finalizeGraphFailure(request, result, instance, receipt, errors.New("worker attempt failed"))

	if got.State != contract.StateRepair {
		t.Fatalf("one failed attempt terminated the run as %q; want resumable repair state", got.State)
	}
	if got.Receipt.HarnessVerified {
		t.Fatal("failed attempt was incorrectly marked verified")
	}
}

func TestOwnershipE2EWorkerDoneCannotOverrideMissingVerification(t *testing.T) {
	request := aipruntime.ExecutionRequest{TaskView: aipruntime.WorkerTaskView{
		ProgramID: "program-1", SemanticSHA256: "semantic", GraphSHA256: "graph",
	}}
	workerClaim := aipruntime.ExecutionResult{
		State: contract.StateReady,
		Receipt: aipruntime.VerificationReceipt{
			State: contract.StateReady, HarnessVerified: false,
		},
	}

	got := finalizeGraphFailure(request, workerClaim, graph.GraphInstance{}, graph.NodeReceipt{}, nil)
	if got.State == contract.StateReady {
		t.Fatalf("worker ready/done survived without Harness verification: %+v", got)
	}
}

func TestOwnershipE2EResumeIntakeReopensSameRunAndKeepsConfirmedMeaning(t *testing.T) {
	root := t.TempDir()
	storeHome := t.TempDir()
	coordinator := &Coordinator{
		ProjectRoot: root, StoreHome: storeHome,
		Provider: "test-provider", Model: "test-model",
		Budget: contract.Money{Amount: 1, Currency: "CNY"},
	}
	authority, err := authorityEnvelopeFromProfile(root, contract.AuthorityProfileAutomatic, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := control.AIPRunRequest{
		Input: "prepare a durable report", RawInput: "prepare a durable report",
		Mode: control.AIPModeGoal, WorkspaceRoot: root, Authority: authority,
	}
	first, err := (RunIntake{Coordinator: coordinator, Compiler: GraphCompiler{}}).Start(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	confirmed := contract.NormalizeBrief(contract.IdeaBrief{
		Version: contract.Version, ID: "idea-confirmed", RawRequest: request.RawInput,
		IntentSummary: "produce the requested durable report",
		Requirements:  []string{"produce the requested durable report"},
	})
	if _, err := first.Store.WriteJSON("idea-brief.json", confirmed); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Store.WriteJSON("authority-envelope.json", authority); err != nil {
		t.Fatal(err)
	}
	if err := first.Store.ProjectState(contract.StateNeedsInput, "run.blocked", "", "environment unavailable"); err != nil {
		t.Fatal(err)
	}

	resumedRequest := request
	resumedRequest.Input = "continue"
	resumedRequest.RawInput = "continue"
	resumedRequest.ResumeRunID = first.Store.Status.SessionID
	second, err := (RunIntake{Coordinator: coordinator, Compiler: GraphCompiler{}}).Start(context.Background(), resumedRequest)
	if err != nil {
		t.Fatal(err)
	}
	if second.Store.Status.SessionID != first.Store.Status.SessionID || second.Store.Dir != first.Store.Dir {
		t.Fatalf("resume created a different Run: first=%s second=%s", first.Store.Dir, second.Store.Dir)
	}
	if !second.Resumed || second.ExecutionResume != nil {
		t.Fatalf("pre-execution resume state = resumed:%t execution:%#v", second.Resumed, second.ExecutionResume)
	}
	if second.Request.AdmissionBrief == nil || second.Request.AdmissionBrief.IntentSummary != confirmed.IntentSummary {
		t.Fatalf("confirmed user meaning was not restored: %#v", second.Request.AdmissionBrief)
	}
	if second.Request.Authority.ProjectRoot != authority.ProjectRoot {
		t.Fatalf("authority was not restored for the same Run: %#v", second.Request.Authority)
	}
}

func TestOwnershipE2EExecutionCheckpointReopensSameRunAuthorityAndLedger(t *testing.T) {
	root := t.TempDir()
	coordinator := &Coordinator{
		ProjectRoot: root, StoreHome: t.TempDir(),
		Provider: "test-provider", Model: "test-model",
		Budget: contract.Money{Amount: 1, Currency: "CNY"},
	}
	authority, err := authorityEnvelopeFromProfile(root, contract.AuthorityProfileAutomatic, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := control.AIPRunRequest{
		Input: "produce a durable result", RawInput: "produce a durable result",
		Mode: control.AIPModeGoal, WorkspaceRoot: root, Authority: authority,
	}
	first, err := (RunIntake{Coordinator: coordinator, Compiler: GraphCompiler{}}).Start(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	instance := first.Graph
	instance.ExecutionHash = "execution-checkpoint"
	workspace := aipruntime.Workspace{SourceRoot: root, Root: t.TempDir(), BaselineCommit: "baseline"}
	execution := aipruntime.ExecutionRequest{
		TaskView:          aipruntime.WorkerTaskView{ProgramID: "program-checkpoint", SemanticSHA256: "semantic", GraphSHA256: "graph"},
		AuthorityEnvelope: authority, Workspace: workspace, ArtifactsDir: filepath.Join(first.Store.Dir, "evidence"),
	}
	roles := coupledRolePorts{}
	if err := persistExecutionResumeManifest(first.Store, instance, execution, graph.L1DeliveryContext{}, graph.FrozenTask{TaskID: "task-checkpoint", Goal: request.RawInput}, "repository", semantic.CompileResult{}, graph.AssuranceA1, roles); err != nil {
		t.Fatal(err)
	}
	executor := newRunNodeExecutor(execution)
	snapshot, err := executor.runSnapshot(instance)
	executor.Close()
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Authority = authority
	snapshot.EvidenceIDs = []string{"frozen-task", "graph-compiled"}
	if _, err := first.Journal.Commit(context.Background(), snapshot, nil); err != nil {
		t.Fatal(err)
	}
	if err := first.Store.ProjectState(contract.StateNeedsInput, "run.blocked", "", "environment unavailable"); err != nil {
		t.Fatal(err)
	}

	resumedRequest := request
	resumedRequest.ResumeRunID = first.Store.Status.SessionID
	second, err := (RunIntake{Coordinator: coordinator, Compiler: GraphCompiler{}}).Start(context.Background(), resumedRequest)
	if err != nil {
		t.Fatal(err)
	}
	if second.Store.Status.SessionID != first.Store.Status.SessionID || second.ExecutionResume == nil {
		t.Fatalf("execution checkpoint did not reopen the same Run: %#v", second)
	}
	if second.ExecutionResume.AttemptLedger.Version != graph.ExecutionStateVersion {
		t.Fatalf("Builder ledger was not restored: %#v", second.ExecutionResume.AttemptLedger)
	}
	if second.Request.Authority.ProjectRoot != authority.ProjectRoot || len(second.ExecutionResume.EvidenceIDs) != 2 {
		t.Fatalf("Authority/Evidence were not restored: authority=%#v evidence=%#v", second.Request.Authority, second.ExecutionResume.EvidenceIDs)
	}
}

func TestOwnershipE2EManualDeliveryDecisionResumesTerminalGraphWithinSameRun(t *testing.T) {
	root := t.TempDir()
	coordinator := &Coordinator{
		ProjectRoot: root, StoreHome: t.TempDir(),
		Provider: "test-provider", Model: "test-model",
		Budget: contract.Money{Amount: 1, Currency: "CNY"},
	}
	authority, err := authorityEnvelopeFromProfile(root, contract.AuthorityProfileAutomatic, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := control.AIPRunRequest{
		Input: "deliver a verified result", RawInput: "deliver a verified result",
		Mode: control.AIPModeGoal, WorkspaceRoot: root, Authority: authority,
	}
	first, err := (RunIntake{Coordinator: coordinator, Compiler: GraphCompiler{}}).Start(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	instance := first.Graph
	instance.ExecutionHash = "execution-awaiting-delivery"
	for nodeID := range instance.State {
		instance.State[nodeID] = graph.GraphState{Status: graph.Passed}
	}
	workspace := aipruntime.Workspace{SourceRoot: root, Root: t.TempDir(), BaselineCommit: "baseline"}
	execution := aipruntime.ExecutionRequest{
		TaskView:          aipruntime.WorkerTaskView{ProgramID: "program-delivery", SemanticSHA256: "semantic", GraphSHA256: "graph"},
		AuthorityEnvelope: authority, Workspace: workspace, ArtifactsDir: filepath.Join(first.Store.Dir, "evidence"),
	}
	if err := persistExecutionResumeManifest(first.Store, instance, execution, graph.L1DeliveryContext{}, graph.FrozenTask{TaskID: "task-delivery", Goal: request.RawInput}, "repository", semantic.CompileResult{}, graph.AssuranceA4, coupledRolePorts{}); err != nil {
		t.Fatal(err)
	}
	executor := newRunNodeExecutor(execution)
	snapshot, err := executor.runSnapshot(instance)
	executor.Close()
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Authority = authority
	if _, err := first.Journal.Commit(context.Background(), snapshot, nil); err != nil {
		t.Fatal(err)
	}
	if err := first.Store.ProjectState(contract.StateNeedsHumanReview, "delivery.blocked", "", "user-delivery-decision-required"); err != nil {
		t.Fatal(err)
	}
	if err := first.Store.UpdateResult("delivery", "user-delivery-decision-required", "", "", 0); err != nil {
		t.Fatal(err)
	}
	if !snapshot.Terminal {
		commit, loadErr := first.Journal.Load(context.Background())
		if loadErr != nil || !commit.Snapshot.Terminal {
			t.Fatalf("fixture did not produce a terminal graph: commit=%#v err=%v", commit, loadErr)
		}
	}

	resumedRequest := request
	resumedRequest.ResumeRunID = first.Store.Status.SessionID
	second, err := (RunIntake{Coordinator: coordinator, Compiler: GraphCompiler{}}).Start(context.Background(), resumedRequest)
	if err != nil {
		t.Fatal(err)
	}
	if second.Store.Status.SessionID != first.Store.Status.SessionID || second.ExecutionResume == nil || !second.ExecutionResume.Terminal {
		t.Fatalf("manual delivery resume did not preserve the same terminal Run: %#v", second)
	}
}

func TestOwnershipE2EDefaultPresentationHidesInternalRuntimeLanguage(t *testing.T) {
	report := graph.L1DeliveryReport{
		Summary: "任务在 work-inspect-evidence 停止：method-work-failed。以下内容是可审计的终止说明，不是成功声明。",
		Decisions: []graph.DeliveryDecision{{
			Choice:        "停止当前运行并保留证据",
			Why:           "Host 根据图状态和 Harness 结果停止，Candidate 未通过 Checker。",
			Benefits:      []string{"不误报完成"},
			Drawbacks:     []string{"暂不可用"},
			Alternatives:  []string{"继续当前任务修复"},
			Risks:         []string{"候选未验证"},
			Mitigations:   []string{"重新验证"},
			Reversibility: "保留当前检查点",
		}},
		Claims: []graph.DeliveryClaim{{Statement: "尚未通过验证", Status: graph.ClaimFailed}},
		Risks:  []string{"停止原因：method-work-failed"},
	}

	got := formatL1DeliveryReport(report)
	for _, internal := range []string{
		"Host", "Harness", "Candidate", "Checker", "method-work-failed", "work-inspect-evidence",
		"方案选择：", "为什么这样做：", "可逆性：", "结果声明 [",
	} {
		if strings.Contains(got, internal) {
			t.Fatalf("default AIP presentation leaked internal/audit text %q:\n%s", internal, got)
		}
	}
	if len([]rune(got)) > 700 {
		t.Fatalf("default AIP presentation is %d runes; want a concise user projection:\n%s", len([]rune(got)), got)
	}
}
