package diagnosis_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
	"reasonix/internal/provider/openai"
)

func TestCheckpointRepresentationsPreserveDiffMetricsAndEvidence(t *testing.T) {
	wg, og := work.NewGovernor(), outcome.NewGovernor()
	now := time.Unix(100, 0).UTC()
	contract, err := wg.NewTaskContractRevision("run-1", 1, work.ContractDraft{
		Goal: "repair the project", ObservableResults: []string{"the check passes"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	run, err := wg.NewRun(work.NewRunParams{ID: "run-1", ContractRevision: contract,
		AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := wg.NewAttempt(run, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	changes := []execution.FileChange{
		{Path: "first", Change: "new file mode 100644\n--- /dev/null\n+++ b/first\n+one\n+two"},
		{Path: "first", Change: "--- a/first\n+++ b/first\n@@ -1 +1 @@\n-one\n+three"},
		{Path: "second", Change: "Binary files differ"},
	}
	for _, atomic := range []bool{false, true} {
		t.Run(fmt.Sprintf("atomic=%t", atomic), func(t *testing.T) {
			groups := make([][]outcome.EvidenceRecord, 2)
			groupChanges := [][]execution.FileChange{changes, append(slices.Clone(changes), execution.FileChange{
				Path: "third", Change: "--- /dev/null\n+++ b/third\n+new content",
			})}
			var expectedIDs []string
			for i := range groups {
				var groupIDs []string
				failure := execution.ToolResult{ToolName: "check", Error: "same check failed", Output: "observed failure"}
				facts := []execution.Fact{{Kind: execution.FactRepairCheckpoint, RepairCheckpoint: &execution.RepairCheckpoint{
					Sequence: i + 1, Changes: groupChanges[i], Failure: failure,
				}}}
				if !atomic {
					facts = nil
					for _, change := range groupChanges[i] {
						facts = append(facts, execution.NewFileChangeFact(change.Path, change.Change))
					}
					facts = append(facts, execution.NewToolResultFact(failure.ToolName, failure.Output, errors.New(failure.Error)))
				}
				for j, fact := range facts {
					id := fmt.Sprintf("evidence-%d-%d", 2-i, len(facts)-j)
					record, err := og.RecordExecutionFact(id, contract, run, attempt, fact)
					if err != nil {
						t.Fatal(err)
					}
					groups[i] = append(groups[i], record)
					groupIDs = append(groupIDs, id)
					ignored, err := og.RecordExecutionFact(id+"-narrative", contract, run, attempt,
						execution.NewWorkerMessageFact("I already chose the right architecture"))
					if err != nil {
						t.Fatal(err)
					}
					groups[i] = append(groups[i], ignored)
				}
				slices.Sort(groupIDs)
				expectedIDs = append(expectedIDs, groupIDs...)
			}
			request, err := diagnosis.NewCheckpointRequest(contract, run, attempt, groups[0], groups[1])
			if err != nil {
				t.Fatal(err)
			}
			model := testutil.NewMock("diagnosis", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "finding", Name: "aip_submit_repair_diagnosis",
				Arguments: `{"scope":"local","explanation":"The same check failed.","next_step":"Inspect the edits."}`}}})
			diagnoser, _ := diagnosis.NewProviderDiagnoser(model)
			result, err := diagnoser.Diagnose(context.Background(), request)
			want := outcome.PatchMetrics{AddedLines: 7, DeletedLines: 2, ChangedFiles: 3, NewFiles: 3, SameFailureCount: 2}
			if err != nil || result.Metrics != want || !slices.Equal(result.EvidenceIDs, expectedIDs) || model.CallCount() != 1 {
				t.Fatalf("diagnosis changed observed facts: %+v, %v", result, err)
			}
			if !slices.Equal(result.AttemptIDs, []string{attempt.ID()}) || request.ValidateResult(result) != nil {
				t.Fatalf("checkpoint diagnosis changed work identity: %+v", result)
			}
			messages := model.Requests()[0].Messages
			if strings.Contains(messages[len(messages)-1].Content, "I already chose the right architecture") {
				t.Fatal("interleaved worker narrative reached diagnosis")
			}
			var payload struct {
				Attempts []struct {
					Diffs []string `json:"public_diffs"`
				} `json:"failed_observations"`
			}
			if err := json.Unmarshal([]byte(messages[len(messages)-1].Content), &payload); err != nil {
				t.Fatal(err)
			}
			if len(payload.Attempts) != 2 {
				t.Fatalf("diagnosis lost observations: %+v", payload)
			}
			for i, observed := range payload.Attempts {
				var expectedDiffs []string
				for _, change := range groupChanges[i] {
					expectedDiffs = append(expectedDiffs, change.Change)
				}
				if !slices.Equal(observed.Diffs, expectedDiffs) {
					t.Fatalf("public diff ordering changed: %+v", observed)
				}
			}
		})
	}
}

func TestThinkingDiagnosisUsesAutomaticToolsButRequiresStructuredFinding(t *testing.T) {
	for _, mode := range []string{"structured", "prose", "invalid", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct {
					ToolChoice json.RawMessage `json:"tool_choice"`
					Thinking   struct {
						Type string `json:"type"`
					} `json:"thinking"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				if body.Thinking.Type != "enabled" {
					t.Error("diagnosis disabled configured thinking")
				}
				if len(body.ToolChoice) != 0 && string(body.ToolChoice) != `"auto"` {
					http.Error(w, "Thinking mode does not support this tool_choice", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"Inspect only the supplied facts.\"}}]}\n\n")
				if mode == "truncated" {
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\n")
				} else if mode == "prose" {
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Continue patching.\"},\"finish_reason\":\"stop\"}]}\n\n")
				} else {
					arguments := `{"scope":"unknown","explanation":"Insufficient evidence.","next_step":"Inspect before editing."}`
					if mode == "invalid" {
						arguments = `{"scope":"invented"}`
					}
					fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"finding\",\"type\":\"function\",\"function\":{\"name\":\"aip_submit_repair_diagnosis\",\"arguments\":%q}}]},\"finish_reason\":\"tool_calls\"}]}\n\n", arguments)
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer server.Close()
			model, err := openai.New(provider.Config{Name: "thinking-fixture", Model: "deepseek-v4-flash", BaseURL: server.URL, APIKey: "fixture",
				Extra: map[string]any{"thinking": "enabled", "reasoning_protocol": "deepseek"}})
			if err != nil {
				t.Fatal(err)
			}
			diagnoser, err := diagnosis.NewProviderDiagnoser(model)
			if err != nil {
				t.Fatal(err)
			}
			result, err := diagnoser.Diagnose(context.Background(), repeatedFailureRequest(t))
			if mode == "structured" && (err != nil || result.Scope != outcome.RepairUnknown) {
				t.Fatalf("thinking diagnosis rejected: %+v %v", result, err)
			}
			if mode != "structured" && (err == nil || result.Scope != "") {
				t.Fatalf("invalid finding accepted: %+v %v", result, err)
			}
			if calls.Load() != 1 {
				t.Fatalf("unexpected retry: %d requests", calls.Load())
			}
		})
	}
}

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
	if providerRequest.RequiredTool != "" || len(providerRequest.Tools) != 1 || providerRequest.Tools[0].Name != "aip_submit_repair_diagnosis" {
		t.Fatalf("tool contract = %+v", providerRequest)
	}
	visible := providerRequest.Messages[len(providerRequest.Messages)-1].Content
	var payload struct {
		Task         work.ContractDraft `json:"confirmed_task"`
		Observations []json.RawMessage  `json:"failed_observations"`
	}
	if err := json.Unmarshal([]byte(visible), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Task.Goal != "repair the application configuration" ||
		!slices.Equal(payload.Task.ObservableResults, []string{"the application starts", "existing settings remain"}) ||
		len(payload.Observations) != 2 {
		t.Fatalf("diagnosis lost the confirmed task or failure pair: %+v", payload)
	}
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

func TestProviderDiagnoserUsesStructuredFindingNotAccompanyingNarration(t *testing.T) {
	request := repeatedFailureRequest(t)
	model := testutil.NewMock("diagnosis", testutil.Turn{Text: "I will report the evidence-based diagnosis.", ToolCalls: []provider.ToolCall{{
		ID: "diagnosis", Name: "aip_submit_repair_diagnosis",
		Arguments: `{"scope":"unknown","explanation":"The observations do not establish a cause.","next_step":"Inspect the failure before editing."}`,
	}}})
	diagnoser, _ := diagnosis.NewProviderDiagnoser(model)
	result, err := diagnoser.Diagnose(context.Background(), request)
	if err != nil || result.Scope != outcome.RepairUnknown || model.CallCount() != 1 {
		t.Fatalf("narration prevented a valid finding: result=%+v calls=%d err=%v", result, model.CallCount(), err)
	}
}

func TestProviderDiagnoserRejectsInvalidStreamsWithoutRetry(t *testing.T) {
	call := provider.ToolCall{ID: "finding", Name: "aip_submit_repair_diagnosis",
		Arguments: `{"scope":"unknown","explanation":"Insufficient facts.","next_step":"Inspect first."}`}
	for _, tc := range []struct {
		name string
		turn testutil.Turn
	}{
		{"no completion", testutil.Turn{Chunks: []provider.Chunk{{Type: provider.ChunkToolCall, ToolCall: &call}}}},
		{"late result", testutil.Turn{Chunks: []provider.Chunk{{Type: provider.ChunkDone}, {Type: provider.ChunkToolCall, ToolCall: &call}}}},
		{"nil call", testutil.Turn{Chunks: []provider.Chunk{{Type: provider.ChunkToolCall}}}},
		{"stream failure", testutil.Turn{ToolCalls: []provider.ToolCall{call}, ChunkError: errors.New("disconnected")}},
		{"duplicate result", testutil.Turn{ToolCalls: []provider.ToolCall{call, call}}},
		{"executable proposal", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "shell", Name: "bash", Arguments: `{}`}}}},
		{"mixed proposal", testutil.Turn{ToolCalls: []provider.ToolCall{call, {ID: "shell", Name: "bash", Arguments: `{}`}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := testutil.NewMock("diagnosis", tc.turn)
			diagnoser, _ := diagnosis.NewProviderDiagnoser(model)
			result, err := diagnoser.Diagnose(context.Background(), repeatedFailureRequest(t))
			if err == nil || result.Scope != "" || model.CallCount() != 1 {
				t.Fatalf("invalid response accepted or retried: result=%+v calls=%d err=%v", result, model.CallCount(), err)
			}
		})
	}
}

func TestProviderDiagnoserHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	model := testutil.NewMock("diagnosis")
	diagnoser, _ := diagnosis.NewProviderDiagnoser(model)
	result, err := diagnoser.Diagnose(ctx, repeatedFailureRequest(t))
	if !errors.Is(err, context.Canceled) || result.Scope != "" || len(model.Requests()) != 0 {
		t.Fatalf("cancelled diagnosis continued: result=%+v requests=%d err=%v", result, len(model.Requests()), err)
	}
}

func TestProviderDiagnoserRejectsInvalidArgumentsWithoutRetry(t *testing.T) {
	for _, raw := range []string{
		`{"scope":"unknown","explanation":"uncertain","next_step":"inspect","completed":true}`,
		`{"scope":"unknown","explanation":"uncertain","next_step":"inspect"} {}`,
		`{"scope":"invented","explanation":"uncertain","next_step":"inspect"}`,
		`{"scope":"unknown","next_step":"inspect"}`,
		`{"scope":"unknown","explanation":"uncertain"}`,
	} {
		t.Run(raw, func(t *testing.T) {
			model := testutil.NewMock("diagnosis", testutil.Turn{ToolCalls: []provider.ToolCall{{
				ID: "finding", Name: "aip_submit_repair_diagnosis", Arguments: raw,
			}}})
			diagnoser, _ := diagnosis.NewProviderDiagnoser(model)
			result, err := diagnoser.Diagnose(context.Background(), repeatedFailureRequest(t))
			if err == nil || result.Scope != "" || model.CallCount() != 1 {
				t.Fatalf("invalid finding accepted or retried: result=%+v calls=%d err=%v", result, model.CallCount(), err)
			}
		})
	}
}

func TestDiagnosisSubmissionRequiresOneJSONValue(t *testing.T) {
	const answer = `{"scope":"unknown","explanation":"Insufficient facts.","next_step":"Inspect first."}`
	for _, suffix := range []string{"", " \r\n\t", " {}", " null", " []", " true", " 1", ` "extra"`, " garbage", " {"} {
		t.Run(fmt.Sprintf("suffix=%q", suffix), func(t *testing.T) {
			request := repeatedFailureRequest(t)
			model := testutil.NewMock("diagnosis", testutil.Turn{ToolCalls: []provider.ToolCall{{
				ID: "finding", Name: "aip_submit_repair_diagnosis", Arguments: answer + suffix,
			}}})
			diagnoser, _ := diagnosis.NewProviderDiagnoser(model)
			result, err := diagnoser.Diagnose(context.Background(), request)
			if strings.TrimSpace(suffix) == "" {
				if err != nil || result.Scope != outcome.RepairUnknown || request.ValidateResult(result) != nil || result.Metrics.SameFailureCount != 2 {
					t.Fatalf("diagnosis facts changed: %+v, %v", result, err)
				}
			} else if err == nil || result.Scope != "" {
				t.Fatalf("trailing content accepted: %+v, %v", result, err)
			}
			if model.CallCount() != 1 {
				t.Fatalf("parsing caused another model call: %d", model.CallCount())
			}
		})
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
	for _, change := range []struct {
		name string
		edit func(*outcome.RepairDiagnosis)
	}{
		{"replaced evidence", func(r *outcome.RepairDiagnosis) { r.EvidenceIDs[0] = "different-evidence" }},
		{"missing evidence", func(r *outcome.RepairDiagnosis) { r.EvidenceIDs = r.EvidenceIDs[:1] }},
		{"reordered evidence", func(r *outcome.RepairDiagnosis) { slices.Reverse(r.EvidenceIDs) }},
		{"reordered attempts", func(r *outcome.RepairDiagnosis) { slices.Reverse(r.AttemptIDs) }},
		{"changed metrics", func(r *outcome.RepairDiagnosis) { r.Metrics.AddedLines++ }},
	} {
		t.Run(change.name, func(t *testing.T) {
			modified := result
			modified.EvidenceIDs = slices.Clone(result.EvidenceIDs)
			modified.AttemptIDs = slices.Clone(result.AttemptIDs)
			change.edit(&modified)
			if err := request.ValidateResult(modified); err == nil {
				t.Fatal("Diagnoser changed AIP-owned failure facts")
			}
		})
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

func TestChangedFailuresRequireReviewOnlyWithTwoChangedVersions(t *testing.T) {
	for _, changed := range []string{"neither", "first", "second", "both"} {
		t.Run(changed, func(t *testing.T) {
			contract, first, second, _ := repeatedFailureInputs(t, false, "a different check failed")
			for i, input := range []*diagnosis.AttemptFacts{&first, &second} {
				if changed == "both" || (i == 0 && changed == "first") || (i == 1 && changed == "second") {
					continue
				}
				input.Evidence = slices.DeleteFunc(input.Evidence, func(record outcome.EvidenceRecord) bool {
					fact, ok := record.ExecutionFact()
					return ok && fact.FileChange != nil
				})
			}
			request, err := diagnosis.NewRequest(contract, first, second)
			if changed != "both" {
				if !errors.Is(err, diagnosis.ErrNoRepairSequence) {
					t.Fatalf("unrelated errors became a repair sequence: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			model := testutil.NewMock("diagnosis", testutil.Turn{ToolCalls: []provider.ToolCall{{
				ID: "review", Name: "aip_submit_repair_diagnosis",
				Arguments: `{"scope":"unknown","explanation":"The failed edits have different symptoms.","next_step":"Inspect their shared implementation."}`,
			}}})
			diagnoser, _ := diagnosis.NewProviderDiagnoser(model)
			result, err := diagnoser.Diagnose(context.Background(), request)
			if err != nil || result.Metrics.SameFailureCount != 1 || len(result.AttemptIDs) != 2 {
				t.Fatalf("changed failures lost truthful facts: %+v %v", result, err)
			}
			visible := model.Requests()[0].Messages[1].Content
			if !strings.Contains(visible, "same edit failed") || !strings.Contains(visible, "a different check failed") {
				t.Fatalf("review lost an observed failure: %s", visible)
			}
			result.Metrics.SameFailureCount = 2
			if request.ValidateResult(result) == nil {
				t.Fatal("diagnoser could misreport different failures as identical")
			}
		})
	}
}

func repeatedFailureInputs(t *testing.T, withInterruption bool, secondFailure ...string) (work.TaskContractRevision, diagnosis.AttemptFacts, diagnosis.AttemptFacts, []work.AttemptRecord) {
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
	failure := "same edit failed"
	if len(secondFailure) != 0 {
		failure = secondFailure[0]
	}
	failed2, err := workGovernor.FailAttempt(run2, attempt2, failure, now.Add(5*time.Second))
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
