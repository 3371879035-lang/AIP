package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestInspectionGetsUserRequirementsWithoutWorkerNarrative(t *testing.T) {
	ctx := context.Background()
	source, stateRoot := copyFixture(t), t.TempDir()
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	parent := testutil.NewMock("interaction",
		testutil.Turn{Text: "parent explanation is not a user requirement", Reasoning: "private-parent-reasoning"},
		testutil.Turn{Text: "I understand the correction.", Reasoning: "private-correction-reasoning"},
		interactionTurn(`{"disposition":"run","message":"Enable the existing setting.","task_contract":{"goal":"enable export","observable_results":["export is enabled"],"constraints":["do not add any other files"]}}`),
	)
	decider, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
	if err != nil {
		t.Fatal(err)
	}
	checker := testutil.NewMock("inspection",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-config", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspection", Name: "aip_submit_inspection", Arguments: `{"findings":[{"id":"export","condition":"export is enabled","status":"pass","scope":"artifact","explanation":"Observed the enabled value.","unverified_parts":[],"observation_ids":["read-config"]}]}`}}},
	)
	harness, err := outcome.NewInspectionHarness(checker)
	if err != nil {
		t.Fatal(err)
	}
	h, err := host.New(host.Dependencies{
		Decider: decider, Engine: newScriptedEngine(t, engineScript{Content: correctConfig, WorkerMessage: "worker justification is not a user requirement"}),
		Diagnoser: rejectingDiagnoser{}, Harness: harness, Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	inputs := []string{
		"I have an export idea; talk it through without changing files.",
		"Correction: only enable the existing setting, not a new export program. Preserve other settings; choose your verification method.",
		"Enable export now, use output, and stay offline.",
	}
	for index, input := range inputs {
		receipt, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "user-source", RequestID: fmt.Sprintf("request-%d", index), UserInput: input, Workspace: source, Authority: runScope(source)})
		if err != nil || (index < 2 && receipt.RunID != "") || (index == 2 && receipt.RunID == "") {
			t.Fatalf("turn %d: %+v, %v", index, receipt, err)
		}
	}
	var payload struct {
		UserRequests []string `json:"user_requests"`
	}
	request := checker.Requests()[0]
	if err := json.Unmarshal([]byte(request.Messages[1].Content), &payload); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(payload.UserRequests, inputs) {
		t.Fatalf("inspection lost the original user requirements: got %q, want %q", payload.UserRequests, inputs)
	}
	for _, message := range request.Messages {
		for _, private := range []string{"parent explanation is not a user requirement", "private-parent-reasoning", "private-correction-reasoning", "worker justification is not a user requirement"} {
			if strings.Contains(message.Content, private) {
				t.Fatalf("model narrative or private reasoning reached independent inspection: %q", private)
			}
		}
	}
	if parent.CallCount() != 3 || checker.CallCount() != 2 {
		t.Fatal("source projection caused another model call")
	}
}

type unavailableInspectionHistory struct{ *interaction.ProviderDecider }

func (*unavailableInspectionHistory) History(string) ([]interaction.HistoryItem, error) {
	return nil, fmt.Errorf("private history read failure: Authorization: Bearer sk-fixture-secret-1234567890")
}

func TestInspectionSourceOutageRetainsCandidateAndRecoversWithoutWorkerReplay(t *testing.T) {
	ctx := context.Background()
	source, stateRoot := copyFixture(t), t.TempDir()
	before, _ := treeHash(source)
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	parent := testutil.NewMock("interaction", interactionTurn(`{"disposition":"run","message":"Enable export.","task_contract":{"goal":"enable export","observable_results":["export is enabled"]}}`))
	conversationRoot := filepath.Join(stateRoot, "conversations")
	decider, err := interaction.NewPersistentProviderDecider(parent, conversationRoot)
	if err != nil {
		t.Fatal(err)
	}
	checker := testutil.NewMock("inspection",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-config", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspection", Name: "aip_submit_inspection", Arguments: `{"findings":[{"id":"export","condition":"enable export","status":"pass","scope":"artifact","explanation":"Observed enabled export.","unverified_parts":[],"observation_ids":["read-config"]}]}`}}},
	)
	harness, err := outcome.NewInspectionHarness(checker)
	if err != nil {
		t.Fatal(err)
	}
	worker := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "done"},
	)
	dependencies := host.Dependencies{
		Decider: &unavailableInspectionHistory{decider}, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{}, Harness: harness,
		Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	}
	h, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	first, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "source-outage", RequestID: "first", UserInput: "enable export", Workspace: source, Authority: runScope(source)})
	if err != nil || first.RunStatus != work.RunBlocked || first.Verification != outcome.Unverified || first.Delivery != outcome.DeliveryCandidate || checker.CallCount() != 0 {
		t.Fatalf("missing user source was treated as verification: %+v, %v", first, err)
	}
	data, _ := json.Marshal(first)
	if strings.Contains(string(data), "private history") {
		t.Fatal("private source error leaked into the public receipt")
	}
	retainedCause := false
	for _, id := range first.EvidenceIDs {
		record, err := store.LoadEvidence(og, wg, first.RunID, id)
		if err != nil {
			t.Fatal(err)
		}
		if finding, ok := record.Finding(); ok && finding.ID == "verification-unavailable" {
			var diagnostic struct {
				Stage string `json:"stage"`
			}
			retainedCause = json.Unmarshal([]byte(finding.Detail), &diagnostic) == nil && diagnostic.Stage == "user-requirements"
			if strings.Contains(finding.Detail, "private history") || strings.Contains(finding.Detail, "sk-fixture-secret-1234567890") {
				t.Fatal("verification diagnostic retained credentials")
			}
		}
	}
	if !retainedCause {
		t.Fatal("verification stopped without preserving its actual failure stage")
	}
	dependencies.Decider, err = interaction.NewPersistentProviderDecider(parent, conversationRoot)
	if err != nil {
		t.Fatal(err)
	}
	dependencies.Store = state.NewStore(stateRoot)
	dependencies.WorkGovernor, dependencies.AuthorityGovernor, dependencies.OutcomeGovernor = persistentGovernors(t, ctx, dependencies.Store)
	h, err = host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: first.ConversationID, RequestID: "continue", ContinueRunID: first.RunID})
	if err != nil || second.RunID != first.RunID || second.AttemptID != first.AttemptID || second.RunStatus != work.RunCompleted || second.Verification != outcome.Verified {
		t.Fatalf("source recovery changed the work or failed verification: %+v, %v", second, err)
	}
	var payload struct {
		UserRequests []string `json:"user_requests"`
	}
	if err := json.Unmarshal([]byte(checker.Requests()[0].Messages[1].Content), &payload); err != nil || !reflect.DeepEqual(payload.UserRequests, []string{"enable export"}) {
		t.Fatalf("recovery lost the original user input: %+v, %v", payload, err)
	}
	after, _ := treeHash(source)
	if before != after || parent.CallCount() != 1 || worker.CallCount() != 2 || checker.CallCount() != 2 {
		t.Fatal("source recovery repeated implementation/model work or modified source")
	}
}

func TestIncompleteConditionCoverageSurvivesDeliveryAndRestart(t *testing.T) {
	ctx := context.Background()
	source := copyFixture(t)
	before, _ := treeHash(source)
	stateRoot := t.TempDir()
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	const combined = "the first property is met and the second property is met"
	const missing = "the second property is met"
	const advisory = "an unrequested implementation choice"
	answer, _ := json.Marshal(map[string]any{"findings": []any{
		map[string]any{"id": "export", "condition": "export is enabled", "status": "pass", "scope": "artifact", "explanation": "The observed configuration enables export.", "unverified_parts": []string{}, "observation_ids": []string{"read-config"}},
		map[string]any{"id": "compound", "condition": combined, "status": "pass", "scope": "artifact", "explanation": "The first property is supported.", "unverified_parts": []string{missing}, "observation_ids": []string{"read-config"}},
		map[string]any{"id": "advisory", "condition": advisory, "status": "fail", "scope": "artifact", "explanation": "An additional assessment, not part of the agreed outcome.", "unverified_parts": []string{}, "observation_ids": []string{"read-config"}},
	}})
	checker := testutil.NewMock("independent",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-config", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "finding", Name: "aip_submit_inspection", Arguments: string(answer)}}},
	)
	harness, err := outcome.NewInspectionHarness(checker)
	if err != nil {
		t.Fatal(err)
	}
	applyManager, err := outcome.NewApplyManager(stateRoot, store)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{Goal: "enable export", ObservableResults: []string{"export is enabled"}, Constraints: []string{combined}}
	dependencies := host.Dependencies{
		Decider:   fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "Enable export.", Contract: &draft}},
		Engine:    newScriptedEngine(t, engineScript{Content: correctConfig, WorkerMessage: "all passed"}),
		Diagnoser: rejectingDiagnoser{}, Harness: harness, Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
		ApplyManager: applyManager, CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	}
	turnHost, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: "partial-coverage", RequestID: "first", UserInput: "enable export", Workspace: source, Authority: authority.Selection{Profile: authority.Auto}})
	if err != nil || receipt.RunStatus != work.RunCompleted || receipt.Verification != outcome.PartiallyVerified || receipt.Delivery != outcome.Delivered {
		t.Fatalf("partial evidence became full verification or blocked work: %+v, %v", receipt, err)
	}
	retained, advisoryRetained := false, false
	for _, id := range receipt.EvidenceIDs {
		record, err := store.LoadEvidence(og, wg, receipt.RunID, id)
		if err != nil {
			t.Fatal(err)
		}
		if finding, ok := record.Finding(); ok && finding.Condition == combined {
			retained = finding.Status == outcome.FindingUnavailable && strings.Contains(finding.Detail, missing) && strings.Contains(finding.Detail, "read-config")
		}
		if finding, ok := record.Finding(); ok && finding.Condition == advisory {
			advisoryRetained = finding.Status == outcome.FindingFail && !finding.Required && strings.Contains(finding.Detail, "read-config")
		}
	}
	after, _ := treeHash(source)
	candidateHash, candidateErr := treeHash(receipt.View.Candidate)
	if !retained || !advisoryRetained || before == after || candidateErr != nil || after != candidateHash || len(receipt.View.Limits) == 0 || strings.Contains(strings.Join(receipt.View.Limits, "\n"), advisory) {
		t.Fatal("coverage limit or observations lost, or automatic delivery differs from the candidate")
	}
	applied, err := turnHost.ApplyDelivery(ctx, receipt.ConversationID, receipt.RunID, receipt.DeliveryID)
	if err != nil || applied.Verification != outcome.PartiallyVerified || applied.Delivery != outcome.Delivered {
		t.Fatalf("partial candidate could not be delivered honestly: %+v, %v", applied, err)
	}
	dependencies.Store = state.NewStore(stateRoot)
	dependencies.WorkGovernor, dependencies.AuthorityGovernor, dependencies.OutcomeGovernor = persistentGovernors(t, ctx, dependencies.Store)
	turnHost, err = host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := turnHost.InspectRun(receipt.ConversationID, receipt.RunID)
	if err != nil || restored.RunID != receipt.RunID || restored.AttemptID != receipt.AttemptID || restored.Verification != outcome.PartiallyVerified || restored.Delivery != outcome.Delivered || len(restored.View.Limits) == 0 || checker.CallCount() != 2 {
		t.Fatalf("restart promoted or repeated inspection: %+v, %v", restored, err)
	}
	for _, id := range restored.EvidenceIDs {
		record, err := dependencies.Store.LoadEvidence(dependencies.OutcomeGovernor, dependencies.WorkGovernor, restored.RunID, id)
		if err != nil {
			t.Fatal(err)
		}
		if finding, ok := record.Finding(); ok && finding.Condition == advisory {
			if finding.Required || finding.Status != outcome.FindingFail || !strings.Contains(finding.Detail, "read-config") {
				t.Fatal("restart changed the advisory into a requirement or erased its evidence")
			}
			return
		}
	}
	t.Fatal("restart lost the additional finding")
}

func TestConcreteInspectionOverridesWorkerDoneWithObservedFailure(t *testing.T) {
	ctx := context.Background()
	source := copyFixture(t)
	store := state.NewStore(t.TempDir())
	wg, ag, og := persistentGovernors(t, ctx, store)
	checker := testutil.NewMock("independent", testutil.Turn{Reasoning: "private-checker-reasoning", ToolCalls: []provider.ToolCall{{ID: "read-config", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}}, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "finding", Name: "aip_submit_inspection", Arguments: `{"findings":[{"id":"export","condition":"export is enabled","status":"fail","scope":"artifact","explanation":"The observed configuration disables export.","observation_ids":["read-config"]}]}`}}})
	harness, err := outcome.NewInspectionHarness(checker)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{Goal: "enable export", ObservableResults: []string{"export is enabled"}}
	turnHost, err := host.New(host.Dependencies{
		Decider:   fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "Enable export.", Contract: &draft}},
		Engine:    newScriptedEngine(t, engineScript{Content: `{"export":{"enabled":false}}`, WorkerMessage: "worker-private-claim: done, verified"}),
		Diagnoser: rejectingDiagnoser{}, Harness: harness, Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{UserInput: "enable export", Workspace: source, Authority: runScope(source)})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunStatus != work.RunBlocked || receipt.Verification != outcome.Unverified || receipt.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("receipt=%+v", receipt)
	}
	for _, request := range checker.Requests() {
		for _, message := range request.Messages {
			if strings.Contains(message.Content, "worker-private-claim") {
				t.Fatal("worker claim reached checker")
			}
		}
	}
	observed := false
	for _, id := range receipt.EvidenceIDs {
		record, err := store.LoadEvidence(og, wg, receipt.RunID, id)
		if err != nil {
			t.Fatal(err)
		}
		if finding, ok := record.Finding(); ok {
			if strings.Contains(finding.Detail, "private-checker-reasoning") {
				t.Fatal("checker reasoning persisted as evidence")
			}
			observed = strings.Contains(finding.Detail, "enabled") && strings.Contains(finding.Detail, "false") && strings.Contains(finding.Detail, "read-config")
		}
	}
	if !observed {
		t.Fatal("actual inspection output was not persisted")
	}
}

func TestTruncatedInspectionPreservesCandidateAndResumesOnlyVerification(t *testing.T) {
	testInspectionPauseAndResume(t, "", true, "finish_reason=length")
}

func TestPlainInspectionResponseRetainsSafeFailureFacts(t *testing.T) {
	testInspectionPauseAndResume(t, "", false, outcome.ErrInspectionResult.Error())
}

func TestEmptyOrOffContractInspectionPreservesCandidateAndResumesOnlyVerification(t *testing.T) {
	for _, arguments := range []string{
		`{"findings":[]}`,
		`{"findings":[{"id":"unrelated","condition":"a different task result","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"Observed a file, but did not assess this task.","observation_ids":["read-config"]}]}`,
		`{"findings":[{"id":"placeholder","condition":"placeholder","status":"unavailable","scope":"artifact","explanation":"placeholder","observation_ids":[]}]}`,
	} {
		t.Run(arguments, func(t *testing.T) {
			testInspectionPauseAndResume(t, arguments, false, "inspection did not assess a confirmed task condition")
		})
	}
}

func testInspectionPauseAndResume(t *testing.T, arguments string, truncated bool, wantError string) {
	t.Helper()
	ctx := context.Background()
	source := copyFixture(t)
	before, err := treeHash(source)
	if err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(t.TempDir())
	wg, ag, og := persistentGovernors(t, ctx, store)
	read := testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-config", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}}
	final := testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "finding", Name: "aip_submit_inspection", Arguments: `{"findings":[{"id":"export","condition":"export is enabled","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The observed configuration enables export.","observation_ids":["read-config"]}]}`}}}
	incomplete := final
	incomplete.ToolCalls = append([]provider.ToolCall(nil), final.ToolCalls...)
	if arguments != "" {
		incomplete.ToolCalls[0].Arguments = arguments
	}
	if truncated {
		incomplete.Usage = &provider.Usage{FinishReason: "length", CompletionTokens: 8192}
	}
	if arguments == "" && !truncated {
		incomplete.ToolCalls, incomplete.Text = nil, "done secret-token"
	}
	checker := testutil.NewMock("independent", read, incomplete, read, final)
	inspection, err := outcome.NewInspectionHarness(checker)
	if err != nil {
		t.Fatal(err)
	}
	harness := &observedSmokeHarness{Harness: inspection}
	worker := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "change", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "worker says done"},
	)
	draft := work.ContractDraft{Goal: "enable export", ObservableResults: []string{"export is enabled"}}
	dependencies := host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "Enable export.", Contract: &draft}},
		Engine:  mustEngine(t, worker), Diagnoser: rejectingDiagnoser{}, Harness: harness, Store: store,
		WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: t.TempDir(),
		Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	}
	turnHost, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	first, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: "inspection-cutoff", RequestID: "first", UserInput: "enable export", Workspace: source, Authority: runScope(source)})
	if err != nil || first.RunStatus != work.RunBlocked || first.Verification != outcome.Unverified || first.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("incomplete inspection declared completion: %+v, %v", first, err)
	}
	candidate, err := os.ReadFile(filepath.Join(first.View.Candidate, "config", "app.json"))
	if err != nil || string(candidate) != correctConfig || worker.CallCount() != 2 || checker.CallCount() != 2 {
		t.Fatalf("candidate lost or automatic retry: candidate=%s worker=%d checker=%d err=%v", candidate, worker.CallCount(), checker.CallCount(), err)
	}
	if len(harness.errors) != 1 || !strings.Contains(harness.errors[0], wantError) {
		t.Fatalf("inspection lost the response termination cause: %v", harness.errors)
	}
	unavailable := false
	for _, id := range first.EvidenceIDs {
		record, err := store.LoadEvidence(og, wg, first.RunID, id)
		if err != nil {
			t.Fatal(err)
		}
		if finding, ok := record.Finding(); ok {
			unavailable = unavailable || finding.Status == outcome.FindingUnavailable
			if arguments == "" && !truncated {
				var diagnostic struct {
					Missing bool `json:"missing_structured_result"`
				}
				if json.Unmarshal([]byte(finding.Detail), &diagnostic) != nil || !diagnostic.Missing || strings.Contains(finding.Detail, "secret-token") {
					t.Fatal("missing structured inspection result was lost or model narration became diagnostic data")
				}
			}
		}
	}
	if !unavailable {
		t.Fatal("inspection interruption did not preserve an honest unavailable finding")
	}
	// Rebuild the entrypoint. Continuing rechecks the sealed candidate rather
	// than creating an implementation failure, another Attempt or new writes.
	turnHost, err = host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	second, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: first.ConversationID, RequestID: "continue", ContinueRunID: first.RunID})
	if err != nil || second.RunID != first.RunID || second.AttemptID != first.AttemptID || second.RunStatus != work.RunCompleted || second.Verification != outcome.Verified || second.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("verification recovery changed the work or did not complete: %+v, %v", second, err)
	}
	after, err := treeHash(source)
	if err != nil || after != before || worker.CallCount() != 2 || checker.CallCount() != 4 {
		t.Fatalf("verification recovery reran worker or wrote source: worker=%d checker=%d err=%v", worker.CallCount(), checker.CallCount(), err)
	}
}
