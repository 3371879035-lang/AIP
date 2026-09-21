package diagnosis_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestProviderDiagnoserSeesOnlyPublicFailureFacts(t *testing.T) {
	request := repeatedFailureRequest(t)
	model := testutil.NewMock("diagnosis", testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "diagnosis-1", Name: "aip_submit_repair_diagnosis",
		Arguments: `{"scope":"local","explanation":"Both attempts failed at the same configuration edit.","next_step":"Rebuild that edit from the current candidate."}`,
	}}})
	diagnoser, err := diagnosis.NewProviderDiagnoser(model)
	if err != nil {
		t.Fatal(err)
	}

	result, err := diagnoser.Diagnose(context.Background(), request)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if result.Scope != outcome.RepairLocal || result.Metrics.SameFailureCount != 2 {
		t.Fatalf("diagnosis = %+v", result)
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d", model.CallCount())
	}
	providerRequest := model.Requests()[0]
	if providerRequest.RequiredTool != "aip_submit_repair_diagnosis" || len(providerRequest.Tools) != 1 {
		t.Fatalf("tool contract = %+v", providerRequest)
	}
	visible := providerRequest.Messages[len(providerRequest.Messages)-1].Content
	for _, required := range []string{"attempt-0001", "attempt-0002", "same edit failed", "@@ -1 +1 @@", "evidence-failure-1"} {
		if !strings.Contains(visible, required) {
			t.Fatalf("diagnosis input omitted %q: %s", required, visible)
		}
	}
	for _, forbidden := range []string{"I already chose the right architecture", "private tool output", "worker_message"} {
		if strings.Contains(visible, forbidden) {
			t.Fatalf("diagnosis input leaked %q: %s", forbidden, visible)
		}
	}
}

func TestProviderDiagnoserRejectsNonContractOutputWithoutRetry(t *testing.T) {
	request := repeatedFailureRequest(t)
	model := testutil.NewMock("diagnosis", testutil.Turn{Text: "I would keep patching."})
	diagnoser, err := diagnosis.NewProviderDiagnoser(model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := diagnoser.Diagnose(context.Background(), request); err == nil {
		t.Fatal("visible prose was accepted as a repair diagnosis")
	}
	if model.CallCount() != 1 {
		t.Fatalf("provider calls = %d, want exactly 1", model.CallCount())
	}
}

func TestRequestRejectsDiagnoserChangingAIPFailureFacts(t *testing.T) {
	request := repeatedFailureRequest(t)
	model := testutil.NewMock("diagnosis", testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "diagnosis-1", Name: "aip_submit_repair_diagnosis",
		Arguments: `{"scope":"local","explanation":"The facts justify one local correction.","next_step":"Rebuild the bounded edit."}`,
	}}})
	diagnoser, err := diagnosis.NewProviderDiagnoser(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := diagnoser.Diagnose(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	result.EvidenceIDs[0] = "different-evidence"
	if err := request.ValidateResult(result); err == nil {
		t.Fatal("Diagnoser changed an AIP-owned Evidence link")
	}
}

func repeatedFailureRequest(t *testing.T) diagnosis.Request {
	t.Helper()
	contract, first, second, _ := repeatedFailureInputs(t, false)
	request, err := diagnosis.NewRequest(contract, first, second)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestTerminalFailureDoesNotDependOnEvidenceFileOrder(t *testing.T) {
	contract, first, second, _ := repeatedFailureInputs(t, false)
	slices.Reverse(first.Evidence)
	if _, err := diagnosis.NewRequest(contract, first, second); err != nil {
		t.Fatalf("record order changed the failure fingerprint: %v", err)
	}
}

func TestDiagnosisRequiresEvidenceForInterruptedGaps(t *testing.T) {
	contract, first, second, interruptions := repeatedFailureInputs(t, true)
	if _, err := diagnosis.NewRequest(contract, first, second); err == nil {
		t.Fatal("unexplained gap accepted")
	}
	if _, err := diagnosis.NewRequest(contract, first, second, first.Attempt); err == nil {
		t.Fatal("failure treated as setup interruption")
	}
	request, err := diagnosis.NewRequest(contract, first, second, interruptions...)
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("diagnosis", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "diagnose", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"local","explanation":"Two implementations failed.","next_step":"Repair the bounded defect."}`}}})
	diagnoser, _ := diagnosis.NewProviderDiagnoser(model)
	result, err := diagnoser.Diagnose(context.Background(), request)
	if err != nil || result.Metrics.SameFailureCount != 2 {
		t.Fatalf("diagnosis: %+v %v", result, err)
	}
	if len(result.AttemptIDs) != 2 || result.AttemptIDs[1] != "attempt-0003" {
		t.Fatalf("wrong implementation identities: %+v", result.AttemptIDs)
	}
}

func repeatedFailureInputs(t *testing.T, withInterruption bool) (work.TaskContractRevision, diagnosis.AttemptFacts, diagnosis.AttemptFacts, []work.AttemptRecord) {
	t.Helper()
	now := time.Unix(100, 0).UTC()
	workGovernor := work.NewGovernor()
	contract, err := workGovernor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
		Goal:              "repair the application configuration",
		ObservableResults: []string{"the application starts", "existing settings remain"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	run1, err := workGovernor.NewRun(work.NewRunParams{
		ID: "run-1", ContractRevision: contract, AuthorityGrantID: "authority-1",
		CandidateWorkspaceRoot: t.TempDir(), CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt1, err := workGovernor.NewAttempt(run1, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	failed1, err := workGovernor.FailAttempt(run1, attempt1, "same edit failed", now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	blocked1, err := workGovernor.BlockRun(run1, "execution did not finish", now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	outcomeGovernor := outcome.NewGovernor()
	evidence1 := failureEvidence(t, outcomeGovernor, contract, blocked1, failed1, "1")

	run2, attempt2, err := workGovernor.ResumeRun(blocked1, now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var interruptions []work.AttemptRecord
	if withInterruption {
		interrupted, err := workGovernor.InterruptAttempt(run2, attempt2, "service unavailable", now.Add(3*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		blocked, err := workGovernor.BlockRun(run2, "setup unavailable", now.Add(3*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		interruptions = append(interruptions, interrupted)
		run2, attempt2, err = workGovernor.ResumeRun(blocked, now.Add(4*time.Second))
		if err != nil {
			t.Fatal(err)
		}
	}
	failed2, err := workGovernor.FailAttempt(run2, attempt2, "same edit failed", now.Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	blocked2, err := workGovernor.BlockRun(run2, "execution did not finish", now.Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	evidence2 := failureEvidence(t, outcomeGovernor, contract, blocked2, failed2, "2")

	return contract,
		diagnosis.AttemptFacts{Attempt: failed1, Evidence: evidence1},
		diagnosis.AttemptFacts{Attempt: failed2, Evidence: evidence2}, interruptions
}

func failureEvidence(t *testing.T, governor *outcome.Governor, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, suffix string) []outcome.EvidenceRecord {
	t.Helper()
	facts := []struct {
		id   string
		fact execution.Fact
	}{
		{"evidence-worker-" + suffix, execution.NewWorkerMessageFact("I already chose the right architecture")},
		{"evidence-tool-" + suffix, execution.NewToolResultFact("write_file", "private tool output", nil)},
		{"evidence-intermediate-" + suffix, execution.NewToolResultFact("read_file", "", assertionError("an earlier negative query"))},
		{"evidence-diff-" + suffix, execution.NewFileChangeFact("config/app.json", "@@ -1 +1 @@\n-false\n+true")},
		{"evidence-failure-" + suffix, execution.NewExecutionErrorFact(assertionError("same edit failed"))},
	}
	records := make([]outcome.EvidenceRecord, 0, len(facts))
	for _, item := range facts {
		record, err := governor.RecordExecutionFact(item.id, contract, run, attempt, item.fact)
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	return records
}

type assertionError string

func (e assertionError) Error() string { return string(e) }
