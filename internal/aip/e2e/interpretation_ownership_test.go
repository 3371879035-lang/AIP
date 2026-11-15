package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

// The same additional finding only becomes binding when its source is the
// user. The model draft and observed artifacts are otherwise identical.
func TestTaskInterpretationOwnership(t *testing.T) {
	cases := []struct {
		name, request, file, before, after, result, extra, field string
	}{
		{"configuration", "Enable export in app.json. Preserve unrelated setting values; formatting is yours to choose. Implement and verify the change.", "app.json", "{\n  \"enabled\": false,\n  \"retention\": 14\n}\n", "{\"enabled\":true,\"retention\":14}\n", "export is enabled and retention remains 14", "Put each JSON property on its own line, indented with two spaces", "observable_results"},
		{"document", "Correct the heading in report.txt to Results. Preserve the wording of the body; paragraph spacing is yours to choose.", "report.txt", "Resutls\n\nMeasurements are complete.\n", "Results\nMeasurements are complete.\n", "the heading is Results and the body text is preserved", "Keep a blank line between the heading and the body", "non_goals"},
		{"data", "Update summary.json to contain count 2. Preserve the source data in tasks.csv. You may keep a verification note; choose how to check the result.", "summary.json", "{\"count\":1}\n", "{\"count\":2}\n", "summary contains count 2 and tasks.csv is unchanged", "The delivered result must not contain verification notes", "constraints"},
	}
	for _, tc := range cases {
		for _, origin := range []string{"no-extra-limit", "user-required", "model-generated", "user-confirmed"} {
			t.Run(tc.name+"/"+origin, func(t *testing.T) {
				ctx := context.Background()
				source, stateRoot := t.TempDir(), t.TempDir()
				if err := os.WriteFile(filepath.Join(source, tc.file), []byte(tc.before), 0600); err != nil {
					t.Fatal(err)
				}
				if tc.name == "data" {
					if err := os.WriteFile(filepath.Join(source, "tasks.csv"), []byte("task,status\na,done\nb,done\n"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				before, err := treeHash(source)
				if err != nil {
					t.Fatal(err)
				}
				request := tc.request
				draft := work.ContractDraft{Goal: tc.request, ObservableResults: []string{tc.result}}
				if origin != "no-extra-limit" {
					switch tc.field {
					case "observable_results":
						draft.ObservableResults = append(draft.ObservableResults, tc.extra)
					case "constraints":
						draft.Constraints = []string{tc.extra}
					case "non_goals":
						draft.NonGoals = []string{tc.extra}
					}
				}
				if origin == "user-required" {
					request += " Correction: for this run, override that choice with the following boundary. " + tc.extra
				}
				disposition := interaction.Run
				if origin == "user-confirmed" {
					disposition = interaction.Clarify
				}
				admission, err := json.Marshal(interaction.Result{Disposition: disposition, Message: "Apply the requested edit.", Contract: &draft})
				if err != nil {
					t.Fatal(err)
				}
				parent := testutil.NewMock("parent", interactionTurn(string(admission)))
				decider, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
				if err != nil {
					t.Fatal(err)
				}
				writeArgs, _ := json.Marshal(map[string]string{"path": tc.file, "content": tc.after})
				calls := []provider.ToolCall{{ID: "write-result", Name: "write_file", Arguments: string(writeArgs)}}
				if tc.name == "data" {
					calls = append(calls, provider.ToolCall{ID: "write-note", Name: "write_file", Arguments: `{"path":"verification.txt","content":"Compared count against the source data.\n"}`})
				}
				worker := testutil.NewMock("worker", testutil.Turn{ToolCalls: calls}, testutil.Turn{Text: "The requested edit is present."})
				readArgs, _ := json.Marshal(map[string]string{"path": tc.file})
				readCalls := []provider.ToolCall{{ID: "read-result", Name: "read_file", Arguments: string(readArgs)}}
				if tc.name == "data" {
					readCalls = append(readCalls,
						provider.ToolCall{ID: "read-input", Name: "read_file", Arguments: `{"path":"tasks.csv"}`},
						provider.ToolCall{ID: "read-note", Name: "read_file", Arguments: `{"path":"verification.txt"}`})
				}
				ids := []string{"read-result"}
				if tc.name == "data" {
					ids = append(ids, "read-input", "read-note")
				}
				findings := []map[string]any{{"id": "requested", "condition": tc.result, "status": "pass", "scope": "artifact", "explanation": "The observed result has the requested values or text.", "unverified_parts": []string{}, "observation_ids": ids}}
				findings = append(findings, map[string]any{"id": "source", "condition": request, "status": "pass", "scope": "artifact", "explanation": "The requested edit and preserved data are visible; implementation choices are not extra obligations. Additional findings may contradict this assessment.", "unverified_parts": []string{}, "observation_ids": ids})
				if origin != "no-extra-limit" {
					findings = append(findings, map[string]any{"id": "additional", "condition": tc.extra, "status": "fail", "scope": "artifact", "explanation": "The observed formatting or verification note does not satisfy this additional condition.", "unverified_parts": []string{}, "observation_ids": ids})
				}
				report, _ := json.Marshal(map[string]any{"findings": findings})
				checker := testutil.NewMock("checker", testutil.Turn{ToolCalls: readCalls}, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspection", Name: "aip_submit_inspection", Arguments: string(report)}}})
				harness, err := outcome.NewInspectionHarness(checker)
				if err != nil {
					t.Fatal(err)
				}
				store := state.NewStore(stateRoot)
				wg, ag, og := persistentGovernors(t, ctx, store)
				h, err := host.New(host.Dependencies{
					Decider: decider, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{}, Harness: harness,
					Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og,
					CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
				})
				if err != nil {
					t.Fatal(err)
				}
				receipt, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "ownership", RequestID: "first", UserInput: request, Workspace: source, Authority: runScope(source)})
				if err != nil {
					t.Fatal(err)
				}
				wantSources := []string{request}
				if origin == "user-confirmed" {
					if receipt.Disposition != interaction.Clarify || receipt.RunID != "" || worker.CallCount() != 0 {
						t.Fatal("confirmation started work before the user accepted")
					}
					receipt, err = h.HandleTurn(ctx, host.TurnRequest{ConversationID: receipt.ConversationID, RequestID: "confirm", UserInput: "Yes", InReplyToTurnID: receipt.TurnID, ConfirmUnderstandingID: receipt.UnderstandingID, Workspace: source, Authority: runScope(source)})
					if err != nil {
						t.Fatal(err)
					}
					wantSources = append(wantSources, "Yes")
				}
				var payload struct {
					UserRequests []string `json:"user_requests"`
				}
				if err := json.Unmarshal([]byte(checker.Requests()[0].Messages[1].Content), &payload); err != nil || !reflect.DeepEqual(payload.UserRequests, wantSources) {
					t.Fatalf("fixture lost the authentic source: %+v, %v", payload, err)
				}
				after, err := treeHash(source)
				if err != nil || after != before || parent.CallCount() != 1 || worker.CallCount() != 2 || checker.CallCount() != 2 {
					t.Fatal("source changed or unexpected model work/confirmation occurred")
				}
				if receipt.View == nil || receipt.View.Candidate == "" {
					t.Fatal("the candidate projection is missing")
				}
				data, err := os.ReadFile(filepath.Join(receipt.View.Candidate, tc.file))
				if err != nil || string(data) != tc.after {
					t.Fatalf("candidate does not contain the requested result: %q, %v", data, err)
				}
				run, contract, err := store.LoadRunWithContract(wg, receipt.RunID)
				if err != nil {
					t.Fatal(err)
				}
				var observed []outcome.Finding
				for _, id := range receipt.EvidenceIDs {
					record, err := store.LoadEvidence(og, wg, run.ID(), id)
					if err != nil {
						t.Fatal(err)
					}
					if finding, ok := record.Finding(); ok {
						observed = append(observed, finding)
					}
				}
				snapshot, err := json.Marshal(map[string]any{"origin": origin, "user_requests": payload.UserRequests, "contract": contract.Draft(), "receipt": receipt, "findings": observed, "source_hash_before": before, "source_hash_after": after, "calls": []int{parent.CallCount(), worker.CallCount(), checker.CallCount()}})
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("ownership_receipt=%s", snapshot)
				if receipt.Delivery != outcome.DeliveryCandidate {
					t.Fatal("the sealed result was lost")
				}
				want := work.RunCompleted
				if origin == "user-required" || origin == "user-confirmed" {
					want = work.RunBlocked
				}
				if receipt.RunStatus != want {
					t.Errorf("%s/%s became a task boundary: got Run %s, want %s; the additional condition's source must matter", tc.field, origin, receipt.RunStatus, want)
				}
				if want == work.RunCompleted && receipt.Verification != outcome.Verified {
					t.Errorf("an unrequested condition weakened verification: %s", receipt.Verification)
				}
			})
		}
	}
}
