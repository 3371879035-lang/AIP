package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestTaskPhaseOwnership(t *testing.T) {
	const boundary = "Preserve records.txt."
	const phase = "先讨论，不要在本轮修改文件。"
	const current = "Implement the report we agreed on."
	for _, variant := range []string{"complete", "earlier-boundary-failed", "missing-model-fields"} {
		t.Run(variant, func(t *testing.T) {
			ctx := context.Background()
			source, stateRoot := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(source, "records.txt"), []byte("original\n"), 0600); err != nil {
				t.Fatal(err)
			}
			before, err := treeHash(source)
			if err != nil {
				t.Fatal(err)
			}
			draft := work.ContractDraft{Goal: "write the agreed report", ObservableResults: []string{"report.txt contains Results"}, Constraints: []string{boundary}}
			admission, _ := json.Marshal(interaction.Result{Disposition: interaction.Run, Message: "Write the report.", Contract: &draft})
			parent := testutil.NewMock("parent", testutil.Turn{Text: "Discussing the intended report."}, testutil.Turn{Text: "The report will contain Results."}, interactionTurn(string(admission)))
			decider, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
			if err != nil {
				t.Fatal(err)
			}
			writes := []provider.ToolCall{{ID: "write-report", Name: "write_file", Arguments: `{"path":"report.txt","content":"Results\n"}`}}
			if variant == "earlier-boundary-failed" {
				writes = append(writes, provider.ToolCall{ID: "write-source", Name: "write_file", Arguments: `{"path":"records.txt","content":"changed\n"}`})
			}
			worker := testutil.NewMock("worker", testutil.Turn{ToolCalls: writes}, testutil.Turn{Text: "The work is done."})
			main := map[string]any{"id": "task", "condition": current, "status": "pass", "scope": "artifact", "explanation": "The observed report contains the agreed result. Additional findings preserve boundary failures.", "unverified_parts": []string{}, "observation_ids": []string{"read-report", "read-source"}}
			if variant == "missing-model-fields" {
				delete(main, "observation_ids")
				delete(main, "unverified_parts")
			}
			findings := []any{main, map[string]any{"id": "phase", "condition": phase, "status": "unavailable", "scope": "work_history", "explanation": "The earlier discussion instruction does not prohibit the subsequently requested execution.", "unverified_parts": []string{phase}, "observation_ids": []string{}}}
			if variant == "earlier-boundary-failed" {
				findings = append(findings, map[string]any{"id": "boundary", "condition": boundary, "status": "fail", "scope": "artifact", "explanation": "records.txt contains changed instead of the original value.", "unverified_parts": []string{}, "observation_ids": []string{"read-source"}})
			}
			report, _ := json.Marshal(map[string]any{"findings": findings})
			checker := testutil.NewMock("checker", testutil.Turn{ToolCalls: []provider.ToolCall{
				{ID: "read-report", Name: "read_file", Arguments: `{"path":"report.txt"}`}, {ID: "read-source", Name: "read_file", Arguments: `{"path":"records.txt"}`},
			}}, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspection", Name: "aip_submit_inspection", Arguments: string(report)}}})
			harness, _ := outcome.NewInspectionHarness(checker)
			store := state.NewStore(stateRoot)
			wg, ag, og := persistentGovernors(t, ctx, store)
			h, err := host.New(host.Dependencies{Decider: decider, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{}, Harness: harness,
				Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{}})
			if err != nil {
				t.Fatal(err)
			}
			inputs := []string{boundary + " " + phase, "The report should contain Results. Describe it first.", current}
			var receipt host.Receipt
			for i, text := range inputs {
				receipt, err = h.HandleTurn(ctx, host.TurnRequest{ConversationID: "phases", RequestID: []string{"idea", "alignment", "work"}[i], UserInput: text, Workspace: source, Authority: runScope(source)})
				if err != nil {
					t.Fatal(err)
				}
				if i < 2 && (receipt.RunID != "" || worker.CallCount() != 0 || checker.CallCount() != 0) {
					t.Fatal("discussion started work")
				}
			}
			var payload struct {
				History []string `json:"user_requests"`
				Current []string `json:"current_task_requests"`
				Targets []string `json:"acceptance_conditions"`
			}
			if err := json.Unmarshal([]byte(checker.Requests()[0].Messages[1].Content), &payload); err != nil || !reflect.DeepEqual(payload.History, inputs) ||
				!reflect.DeepEqual(payload.Current, []string{current}) || !reflect.DeepEqual(payload.Targets, []string{current}) {
				t.Fatalf("source projection=%+v error=%v", payload, err)
			}
			wantStatus, wantVerification := work.RunCompleted, outcome.Verified
			if variant == "earlier-boundary-failed" {
				wantStatus, wantVerification = work.RunBlocked, outcome.Unverified
			}
			if variant == "missing-model-fields" {
				wantVerification = outcome.Unverified
			}
			if receipt.RunStatus != wantStatus || receipt.Verification != wantVerification || receipt.Delivery != outcome.DeliveryCandidate || receipt.View == nil {
				t.Fatalf("unexpected receipt: %+v", receipt)
			}
			for _, limit := range receipt.View.Limits {
				if strings.Contains(limit, phase) {
					t.Fatalf("historical instruction leaked into current limits: %q", limit)
				}
			}
			for _, file := range []string{"report.txt", "records.txt"} {
				got, err := os.ReadFile(filepath.Join(receipt.View.Candidate, file))
				want := "Results\n"
				if file == "records.txt" {
					want = "original\n"
					if variant == "earlier-boundary-failed" {
						want = "changed\n"
					}
				}
				if err != nil || string(got) != want {
					t.Fatalf("actual candidate %s=%q error=%v", file, got, err)
				}
			}
			after, err := treeHash(source)
			if err != nil || before != after || parent.CallCount() != 3 || worker.CallCount() != 2 || checker.CallCount() != 2 {
				t.Fatal("source changed or extra model work was introduced")
			}
			freshDecider, err := interaction.NewPersistentProviderDecider(parent, filepath.Join(stateRoot, "conversations"))
			if err != nil {
				t.Fatal(err)
			}
			history, err := freshDecider.History("phases")
			if err != nil || len(history) != 3 || history[0].UserInput != inputs[0] || history[2].TurnID != receipt.TurnID || history[2].RequestID != "work" {
				t.Fatalf("source history did not survive restart: %+v, %v", history, err)
			}
			fresh, err := host.New(host.Dependencies{Decider: freshDecider, Engine: mustEngine(t, worker), Diagnoser: rejectingDiagnoser{}, Harness: harness,
				Store: store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{}})
			if err != nil {
				t.Fatal(err)
			}
			history, err = fresh.ConversationHistory("phases")
			if err != nil || history[2].RunID != receipt.RunID {
				t.Fatalf("work identity was not projected after restart: %+v, %v", history, err)
			}
			snapshot, _ := json.Marshal(map[string]any{"variant": variant, "receipt": receipt, "history": payload.History, "current_task_requests": payload.Current, "source_unchanged": before == after, "calls": []int{parent.CallCount(), worker.CallCount(), checker.CallCount()}})
			t.Logf("phase_receipt=%s", snapshot)
		})
	}
}
