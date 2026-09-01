package native

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestFinalizeGraphFailureProjectsResumableRepairAndReceipt(t *testing.T) {
	request := aipruntime.ExecutionRequest{TaskView: aipruntime.WorkerTaskView{
		ProgramID: "program-1", SemanticSHA256: "semantic", GraphSHA256: "graph",
	}}
	result := aipruntime.ExecutionResult{
		State: contract.StateExecuting,
		Attempts: []aipruntime.AttemptResult{{
			Attempt: 3, WorkerSession: "builder-3", WorkerCall: "call-3",
		}},
	}
	instance := graph.GraphInstance{
		Template: graph.GraphTemplate{Nodes: []graph.NodeTemplate{{ID: "l1-arbitrate"}}},
		State: map[string]graph.GraphState{
			"l1-arbitrate": {Status: graph.Blocked, Reason: "l1-stop"},
		},
	}
	receipt := graph.NodeReceipt{NodeID: "l1-arbitrate", Status: graph.Blocked, StopReason: "l1-stop"}

	got := finalizeGraphFailure(request, result, instance, receipt, errors.New("node l1-arbitrate stopped: l1-stop"))

	if got.State != contract.StateRepair || got.CurrentNode != "l1-arbitrate" || got.StopReason != "l1-stop" {
		t.Fatalf("graph failure was not finalized: %+v", got)
	}
	if got.NodeStopReason != "l1-stop" {
		t.Fatalf("graph stop was not projected: %+v", got)
	}
	if got.Receipt.State != contract.StateRepair || got.Receipt.StopReason != "l1-stop" || got.Receipt.HarnessVerified {
		t.Fatalf("verification receipt overclaimed graph failure: %+v", got.Receipt)
	}
	if len(got.Receipt.WorkerCalls) != 1 || got.Receipt.WorkerCalls[0] != "call-3" {
		t.Fatalf("attempt evidence was lost: %+v", got.Receipt.WorkerCalls)
	}
}

func TestFinalizeGraphFailurePreservesHumanPrerequisiteAsResumableInput(t *testing.T) {
	request := aipruntime.ExecutionRequest{TaskView: aipruntime.WorkerTaskView{ProgramID: "program-1", SemanticSHA256: "semantic", GraphSHA256: "graph"}}
	instance := graph.GraphInstance{
		Template: graph.GraphTemplate{Nodes: []graph.NodeTemplate{{ID: "precheck"}}},
		State:    map[string]graph.GraphState{"precheck": {Status: graph.Failed, Reason: "human-prerequisite:gamecore-server-not-ready"}},
	}
	receipt := graph.NodeReceipt{NodeID: "precheck", Status: graph.Failed, StopReason: "human-prerequisite:gamecore-server-not-ready"}
	got := finalizeGraphFailure(request, aipruntime.ExecutionResult{State: contract.StatePrecheck}, instance, receipt, errors.New("platform service is not ready"))
	if got.State != contract.StateNeedsInput || got.StopReason != "human-prerequisite:gamecore-server-not-ready" {
		t.Fatalf("human prerequisite was not retained as resumable input: %+v", got)
	}
	if got.Receipt.State != contract.StateNeedsInput || got.Receipt.HarnessVerified {
		t.Fatalf("human prerequisite receipt overclaimed execution: %+v", got.Receipt)
	}
	report := buildPreExecutionTerminalL1DeliveryReport(got.State, "human-prerequisite", got.StopReason, "terminal-stop-evidence", true)
	if len(report.Decisions) != 1 || report.Claims[0].Status != graph.ClaimUnknown || !strings.Contains(report.Decisions[0].Choice, "运行前提") {
		t.Fatalf("human prerequisite delivery was not actionable and honest: %#v", report)
	}
}

func TestFinalizeGraphFailurePreservesRuntimeOwnedUnverifiedCandidateState(t *testing.T) {
	request := aipruntime.ExecutionRequest{TaskView: aipruntime.WorkerTaskView{ProgramID: "program-1", SemanticSHA256: "semantic", GraphSHA256: "graph"}}
	result := aipruntime.ExecutionResult{
		State: contract.StateNeedsHumanReview, CurrentNode: "verification", StopReason: "verification-unavailable",
		FinalDiff: []byte("candidate"), CandidateCheckpoints: []graph.CandidateCheckpoint{{Attempt: 1, VerificationStatus: "unverified"}},
	}
	instance := graph.GraphInstance{
		Template: graph.GraphTemplate{Nodes: []graph.NodeTemplate{{ID: "harness"}}},
		State:    map[string]graph.GraphState{"harness": {Status: graph.Blocked, Reason: "verification-unavailable"}},
	}
	receipt := graph.NodeReceipt{NodeID: "harness", Status: graph.Blocked, StopReason: "verification-unavailable"}

	got := finalizeGraphFailure(request, result, instance, receipt, errors.New("verification-unavailable"))

	if got.State != contract.StateNeedsHumanReview || got.CurrentNode != "harness" || got.StopReason != "verification-unavailable" {
		t.Fatalf("unverified candidate state was overwritten as a repair failure: %+v", got)
	}
	if len(got.CandidateCheckpoints) != 1 || string(got.FinalDiff) != "candidate" {
		t.Fatalf("unverified candidate evidence was lost: %+v", got)
	}
	if got.Receipt.HarnessVerified {
		t.Fatalf("manual candidate was falsely marked verified: %+v", got.Receipt)
	}
}

func TestPersistExecutionArtifactsWritesFinalizedFailure(t *testing.T) {
	home := t.TempDir()
	store, err := aipruntime.NewSessionStore(home, "fix parser", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	artifactsDir := filepath.Join(store.Dir, "evidence")
	request := aipruntime.ExecutionRequest{
		TaskView:     aipruntime.WorkerTaskView{ProgramID: "program", SemanticSHA256: "semantic", GraphSHA256: "graph"},
		ArtifactsDir: artifactsDir,
	}
	result := aipruntime.ExecutionResult{
		State: contract.StateNeedsHumanReview, CurrentNode: "l1-arbitrate", StopReason: "l1-stop",
		Attempts: []aipruntime.AttemptResult{{Attempt: 3, WorkerCall: "call-3"}},
	}
	result.Receipt = aipruntime.BuildVerificationReceipt(request, result)

	resultPath, err := persistExecutionArtifacts(store, request, result)
	if err != nil {
		t.Fatal(err)
	}
	var persisted aipruntime.ExecutionResult
	data, err := os.ReadFile(resultPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.State != contract.StateNeedsHumanReview || persisted.StopReason != "l1-stop" || len(persisted.Attempts) != 1 {
		t.Fatalf("execution artifact did not preserve terminal evidence: %+v", persisted)
	}
	receiptData, err := os.ReadFile(filepath.Join(artifactsDir, "verification-receipt.json"))
	if err != nil {
		t.Fatal(err)
	}
	var receipt aipruntime.VerificationReceipt
	if err := json.Unmarshal(receiptData, &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.State != contract.StateNeedsHumanReview || receipt.StopReason != "l1-stop" || receipt.HarnessVerified {
		t.Fatalf("verification artifact overclaimed failure: %+v", receipt)
	}
}

func TestBuildTerminalL1DeliveryReportIsHonestAndRetainsCandidateEvidence(t *testing.T) {
	context := graph.L1DeliveryContext{
		WorkKind:    graph.DeliveryGreenfield,
		Goal:        "create a bounded experiment",
		CreatePaths: []string{"experiments/demo.py"},
		Forecast:    graph.DeliveryForecast{Low: 0.4, High: 0.7, RecordedBeforeRun: true},
	}
	result := aipruntime.ExecutionResult{
		State:       contract.StateNeedsHumanReview,
		CurrentNode: "l1-arbitrate",
		StopReason:  "l1-stop",
		CandidateCheckpoints: []graph.CandidateCheckpoint{{
			Attempt: 1, ChangedPaths: []string{"experiments/demo.py"},
		}},
	}
	publication := graph.L3OutcomePublication{
		Attempt: 1, ChangedPaths: []string{"experiments/demo.py"}, EvidenceIDs: []string{"harness"},
		Commands: []graph.PublicCommandEvidence{
			{ID: "bootstrap-unittest", ExitCode: 0},
			{ID: "bootstrap-smoke", ExitCode: 1, Stderr: "Traceback (most recent call last):\n  File \"C:\\\\private\\\\workspace\\\\probe.py\", line 14, in <module>\nModuleNotFoundError: No module named 'hok'"},
		},
	}
	report := buildTerminalL1DeliveryReport(context, result, publication, graph.GraphInstance{}, graph.NodeReceipt{}, nil, graph.RepairNonCode)
	if report.WorkKind != graph.DeliveryGreenfield || report.Summary == "" || len(report.FileChanges) != 1 || report.FileChanges[0].Path != "experiments/demo.py" {
		t.Fatalf("terminal report omitted candidate explanation: %#v", report)
	}
	if len(report.Modules) != 1 || len(report.Modules[0].Files) != 1 || report.Modules[0].Files[0] != "experiments/demo.py" {
		t.Fatalf("terminal report did not explain greenfield candidate modules: %#v", report.Modules)
	}
	if !strings.Contains(report.Summary, "验证 bootstrap-unittest 通过（退出码 0）") || !strings.Contains(report.Summary, "验证 bootstrap-smoke 失败（退出码 1）") || !strings.Contains(report.Summary, "ModuleNotFoundError: No module named 'hok'") {
		t.Fatalf("terminal report omitted concrete Harness outcomes: %q", report.Summary)
	}
	if !strings.Contains(report.Summary, "停止类别：环境或人工前提缺失") {
		t.Fatalf("terminal report omitted the plain-language repair category: %q", report.Summary)
	}
	if strings.Contains(report.Summary, "C:\\private\\workspace") {
		t.Fatalf("terminal report leaked a private traceback path: %q", report.Summary)
	}
	for _, claim := range report.Claims {
		if claim.Status == graph.ClaimVerified {
			t.Fatalf("terminal failure report overclaimed verification: %#v", report)
		}
	}
	if err := graph.ValidateClaimSet(report, []graph.ClaimEvidence{{ID: "harness", Kind: "harness", SupportsVerified: true}}); err != nil {
		t.Fatalf("terminal report made an invalid evidence claim: %v", err)
	}
}

func TestBuildTerminalL1DeliveryReportSeparatesWorkerAndAcceptancePaths(t *testing.T) {
	context := graph.L1DeliveryContext{
		WorkKind: graph.DeliveryGreenfield, Goal: "create a bounded experiment",
		CreatePaths: []string{"experiments/train.py", "experiments/test_train.py"},
	}
	result := aipruntime.ExecutionResult{State: contract.StateNeedsHumanReview}
	publication := graph.L3OutcomePublication{
		Attempt:            1,
		ChangedPaths:       []string{"experiments/train.py", "experiments/test_train.py"},
		WorkerChangedPaths: []string{"experiments/train.py"},
		AcceptancePaths:    []string{"experiments/test_train.py"},
		EvidenceIDs:        []string{"harness"},
	}
	report := buildTerminalL1DeliveryReport(context, result, publication, graph.GraphInstance{}, graph.NodeReceipt{}, nil)
	if len(report.FileChanges) != 1 || report.FileChanges[0].Path != "experiments/train.py" {
		t.Fatalf("terminal report treated verifier acceptance as Builder code: %#v", report.FileChanges)
	}
	if len(report.VerificationAssets) != 1 || report.VerificationAssets[0].Path != "experiments/test_train.py" || !strings.Contains(report.VerificationAssets[0].Purpose, "Verifier") {
		t.Fatalf("terminal report did not explain the verifier-owned acceptance asset: %#v", report.VerificationAssets)
	}
}

func TestBuildPreExecutionTerminalL1DeliveryReportNeverClaimsCodeWasVerified(t *testing.T) {
	report := buildPreExecutionTerminalL1DeliveryReport(contract.StateNeedsInput, "value-question", "awaiting-user-value-decision", "terminal-stop-evidence", true)
	if report.Summary == "" || len(report.Decisions) != 1 || len(report.Claims) != 1 {
		t.Fatalf("pre-execution terminal report is incomplete: %#v", report)
	}
	if report.Claims[0].Status != graph.ClaimUnknown || report.Claims[0].Status == graph.ClaimVerified {
		t.Fatalf("pre-execution report overclaimed completion: %#v", report.Claims)
	}
	if len(report.FileChanges) != 0 || len(report.Modules) != 0 {
		t.Fatalf("pre-execution report invented code changes: %#v", report)
	}
	if err := graph.ValidateClaimSet(report, []graph.ClaimEvidence{{ID: "terminal-stop-evidence", Kind: "host-state"}}); err != nil {
		t.Fatalf("pre-execution report has invalid evidence: %v", err)
	}
}

func TestBuildPreExecutionTerminalL1DeliveryReportDoesNotAskForTechnicalInputOnInternalStop(t *testing.T) {
	report := buildPreExecutionTerminalL1DeliveryReport(contract.StateNeedsHumanReview, "awaiting-scope", "method-scope-planning-failed", "terminal-stop-evidence", false)
	if len(report.Decisions) != 1 {
		t.Fatalf("decision count = %d, want 1", len(report.Decisions))
	}
	decision := report.Decisions[0]
	if decision.Choice != "停止当前运行并保留证据" {
		t.Fatalf("choice = %q, want internal stop", decision.Choice)
	}
	joined := strings.Join(append(append([]string{}, decision.Alternatives...), decision.Mitigations...), "\n")
	if strings.Contains(joined, "由用户提供下一步决定") || strings.Contains(joined, "补充必要信息") {
		t.Fatalf("internal stop incorrectly asks user for technical input: %q", joined)
	}
	if !strings.Contains(joined, "不要求用户补充技术文件或命令") {
		t.Fatalf("internal stop did not explain that technical input is unnecessary: %q", joined)
	}
}

func TestVerifiedNoSourceRuntimeRequiresVerifiedNoChangeEvidence(t *testing.T) {
	result := aipruntime.ExecutionResult{
		NoSourceChanges: true,
		Receipt:         aipruntime.VerificationReceipt{HarnessVerified: true},
		Attempts:        []aipruntime.AttemptResult{{Checker: contract.CheckResult{Verdict: "pass"}}},
	}
	if !verifiedNoSourceResult(result) {
		t.Fatalf("verified Host no-source runtime was not recognized: %#v", result)
	}
	result.FinalSHA256 = "unexpected-patch"
	if verifiedNoSourceResult(result) {
		t.Fatalf("result with a patch hash was treated as no-source: %#v", result)
	}
	result.FinalSHA256 = ""
	result.Receipt.HarnessVerified = false
	if verifiedNoSourceResult(result) {
		t.Fatalf("unverified runtime was treated as delivered: %#v", result)
	}
}

func TestExecutionResultKeepsDeliveryAndVerificationAxesIndependent(t *testing.T) {
	result := aipruntime.ExecutionResult{
		FinalDiff: []byte("candidate"),
		Receipt:   aipruntime.VerificationReceipt{HarnessVerified: true},
		Attempts: []aipruntime.AttemptResult{{
			ScopeValid: true,
			Commands:   []aipruntime.CommandResult{{ID: "test", ExitCode: 0}},
		}},
	}
	if got := executionDeliveryState(result); got != contract.DeliveryStateCandidate {
		t.Fatalf("delivery state = %q, want candidate", got)
	}
	if got := executionVerificationState(result); got != contract.VerificationStatePartiallyVerified {
		t.Fatalf("Harness-only verification = %q, want partially_verified", got)
	}
	result.Attempts[0].Checker.Verdict = "pass"
	if got := executionVerificationState(result); got != contract.VerificationStateVerified {
		t.Fatalf("Harness and Checker verification = %q, want verified", got)
	}
	result.Receipt.HarnessVerified = false
	result.Attempts[0].Checker.Verdict = ""
	result.Attempts[0].Commands = nil
	if got := executionVerificationState(result); got != contract.VerificationStateUnverified {
		t.Fatalf("evidence-free verification = %q, want unverified", got)
	}
}

func TestRequiresUserDeliveryAcceptanceOnlyForA4(t *testing.T) {
	for _, assurance := range []graph.AssuranceLevel{
		graph.AssuranceA0,
		graph.AssuranceA1,
		graph.AssuranceA2,
		graph.AssuranceA3,
	} {
		if requiresUserDeliveryAcceptance(assurance) {
			t.Fatalf("%s unexpectedly requires a final user acceptance question", assurance)
		}
	}
	if !requiresUserDeliveryAcceptance(graph.AssuranceA4) {
		t.Fatal("A4 must retain its final user acceptance question")
	}
}
