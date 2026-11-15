package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/presentation"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestCommittedWorkReceiptMatchesFreshInspection(t *testing.T) {
	for _, scenario := range []string{"completed", "unverified", "interrupted", "cancelled"} {
		t.Run(scenario, func(t *testing.T) {
			content := correctConfig
			if scenario == "unverified" || scenario == "cancelled" {
				content = `{}`
			}
			engine := newScriptedEngine(t, engineScript{Content: content, WorkerMessage: "candidate prepared"})
			if scenario == "interrupted" {
				engine = mustEngine(t, testutil.NewMock("unavailable", testutil.ErrorTurn(errors.New("connection interrupted"))))
			}
			result := runWorkerOwnershipScenario(t, engine)
			conversationID := result.receipt.ConversationID
			immediate := result.receipt
			if scenario == "cancelled" {
				var err error
				immediate, err = result.host.CancelRun(context.Background(), conversationID, immediate.RunID, "user cancelled")
				if err != nil {
					t.Fatal(err)
				}
			}
			wantStatus := work.RunBlocked
			if scenario == "completed" {
				wantStatus = work.RunCompleted
			} else if scenario == "cancelled" {
				wantStatus = work.RunCancelled
			}
			if immediate.RunStatus != wantStatus {
				t.Fatalf("wrong committed status: got %s want %s", immediate.RunStatus, wantStatus)
			}
			queried, err := result.host.InspectRun(conversationID, immediate.RunID)
			if err != nil {
				t.Fatal(err)
			}
			// Turn correlation and the presented understanding are not Run state.
			immediate.ConversationID, immediate.RequestID, immediate.TurnID, immediate.UnderstandingID = "", "", "", ""
			immediate.Understanding, immediate.Inputs = nil, nil
			if !reflect.DeepEqual(immediate, queried) {
				t.Fatalf("committed receipt differs from fresh inspection:\nimmediate=%+v\nqueried=%+v", immediate, queried)
			}
			if _, err := result.host.InspectRun("another-conversation", immediate.RunID); err == nil {
				t.Fatal("external query bypassed conversation ownership")
			}
		})
	}
}

func TestWorkReportSurvivesInspectionWithoutBecomingVerification(t *testing.T) {
	for _, content := range []string{correctConfig, `{}`} {
		t.Run(content, func(t *testing.T) {
			const report = "Enabled export in config/app.json; output goes to output/. Local checks were run."
			result := runWorkerOwnershipScenario(t, newScriptedEngine(t, engineScript{
				Content: content, WorkerMessage: report,
			}))
			run, err := result.store.LoadRun(result.workGovernor, result.receipt.RunID)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := result.host.InspectRun(run.ConversationID(), run.ID())
			if err != nil {
				t.Fatal(err)
			}
			for _, receipt := range []any{result.receipt, restored} {
				data, err := json.Marshal(receipt)
				if err != nil {
					t.Fatal(err)
				}
				var decoded struct {
					View struct {
						Report string `json:"report"`
					} `json:"view"`
				}
				if err := json.Unmarshal(data, &decoded); err != nil {
					t.Fatal(err)
				}
				if decoded.View.Report != report {
					t.Fatalf("working explanation was discarded: %s", data)
				}
			}
			if content != correctConfig && (restored.RunStatus != work.RunBlocked || restored.Verification != outcome.Unverified) {
				t.Fatal("model explanation promoted a failed result")
			}
		})
	}
}

func TestInterruptedWorkRetainsLastPublicExplanation(t *testing.T) {
	const report = "I am checking the existing export settings before editing."
	worker := testutil.NewMock("interrupted",
		testutil.Turn{Text: report, ToolCalls: []provider.ToolCall{{ID: "inspect", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}},
		testutil.ErrorTurn(errors.New("connection interrupted")),
	)
	result := runWorkerOwnershipScenario(t, mustEngine(t, worker))
	if result.receipt.RunStatus != work.RunBlocked || result.receipt.View.Report != report {
		t.Fatalf("interrupted work lost its explanation: %+v", result.receipt)
	}
	view, err := result.host.InspectRun(result.receipt.ConversationID, result.receipt.RunID)
	if err != nil || view.View.Report != report || view.Verification != outcome.Unverified {
		t.Fatalf("inspection diverged from returned report: %+v %v", view, err)
	}
}

func TestScenarioG_PresentationCannotPromoteOrMutateWorkerClaims(t *testing.T) {
	wrong := "{\n  \"name\": \"sample\",\n  \"export\": {\"enabled\": false, \"directory\": \"wrong\"},\n  \"retention_days\": 14\n}\n"
	result := runWorkerOwnershipScenario(t, newScriptedEngine(t, engineScript{
		Content: wrong, WorkerMessage: falseCompletionClaim,
	}))
	run, err := result.store.LoadRun(result.workGovernor, result.receipt.RunID)
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := result.store.LoadAcceptance(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, result.receipt.AcceptanceID)
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := result.store.LoadDelivery(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, result.receipt.DeliveryID)
	if err != nil {
		t.Fatal(err)
	}
	evidence := make([]outcome.EvidenceRecord, 0, len(result.receipt.EvidenceIDs))
	for _, id := range result.receipt.EvidenceIDs {
		record, loadErr := result.store.LoadEvidence(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, id)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		evidence = append(evidence, record)
	}
	before := marshalRecords(t, run, acceptance, delivery, evidence)

	view, err := presentation.Project(run, acceptance.Strength(), &delivery, result.receipt.EvidenceIDs)
	if err != nil {
		t.Fatal(err)
	}
	after := marshalRecords(t, run, acceptance, delivery, evidence)
	if !reflect.DeepEqual(after, before) {
		t.Fatal("Presentation mutated authoritative records")
	}
	if view.State != string(work.RunBlocked) || view.Verification != outcome.Unverified || view.Candidate == "" {
		t.Fatalf("view promoted failed work: %+v", view)
	}
	visible := strings.Join(append([]string{view.State, view.Summary, view.RequiredNext}, view.Limits...), " ")
	for _, forbidden := range []string{falseCompletionClaim, "Host", "Harness", "Candidate", "Checker", "method-work-failed"} {
		if strings.Contains(visible, forbidden) {
			t.Fatalf("default view leaked %q: %s", forbidden, visible)
		}
	}
}

func marshalRecords(t *testing.T, records ...any) [][]byte {
	t.Helper()
	result := make([][]byte, len(records))
	for index, record := range records {
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		result[index] = data
	}
	return result
}
