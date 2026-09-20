package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"reasonix/internal/agent/testutil"
	aipapp "reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

func TestPluginDeniedStartupCannotCompleteRun(t *testing.T) {
	root := t.TempDir()
	interactionModel := testutil.NewMock("interaction", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "decision", Name: "aip_submit_turn", Arguments: `{"disposition":"run","message":"Inspect the project.","task_contract":{"goal":"Inspect project","observable_results":["A project report"]}}`}}})
	engineModel := testutil.NewMock("execution", testutil.Turn{Text: "done"})
	turnHost, err := aipapp.Compose(context.Background(), aipapp.Options{
		InteractionProvider: interactionModel, ExecutionProvider: engineModel,
		ExecutionTools: []string{}, ExecutionPlugins: []config.PluginEntry{{Name: "remote", Type: "http", URL: "http://127.0.0.1:1"}},
		Harness: composeHarness{}, StateRoot: root, CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: &toolsetIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{Workspace: t.TempDir(), UserInput: "Inspect project", Authority: authority.Selection{Profile: authority.Protected}})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunStatus != work.RunBlocked || receipt.Delivery != outcome.DeliveryNone || receipt.AcceptanceID != "" {
		t.Fatalf("startup denial appeared as completed work: %+v", receipt)
	}
	store := state.NewStore(root)
	owner, err := store.LoadOrCreateOwner(context.Background(), state.WorkOwner)
	if err != nil {
		t.Fatal(err)
	}
	governor, err := work.NewGovernorWithOwner(owner)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.LoadAttempt(governor, receipt.RunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if attempt.Status() != work.AttemptInterrupted || len(engineModel.Requests()) != 0 {
		t.Fatalf("setup was counted as implementation failure: %+v", attempt.Status())
	}
}

func availabilityPluginServer(t *testing.T, available *atomic.Bool) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !available.Load() {
			http.Error(w, "not ready", 503)
			return
		}
		var message struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		if json.NewDecoder(r.Body).Decode(&message) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		if message.ID == nil {
			w.WriteHeader(202)
			return
		}
		var result any = map[string]any{"tools": []any{}}
		if message.Method == "initialize" {
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "fixture", "version": "1"}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *message.ID, "result": result})
	}))
	t.Cleanup(server.Close)
	return server
}

func TestPluginSetupRecoveryPreservesRunAndImplementationBudget(t *testing.T) {
	var available atomic.Bool
	server := availabilityPluginServer(t, &available)
	source, root := t.TempDir(), t.TempDir()
	interactionModel := testutil.NewMock("interaction", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "decision", Name: "aip_submit_turn", Arguments: `{"disposition":"run","message":"Inspect project.","task_contract":{"goal":"Inspect project","observable_results":["A report"]}}`}}})
	engineModel := testutil.NewMock("execution", testutil.ErrorTurn(errors.New("implementation failed")), testutil.Turn{Text: "report prepared"})
	turnHost, err := aipapp.Compose(context.Background(), aipapp.Options{InteractionProvider: interactionModel, ExecutionProvider: engineModel, ExecutionTools: []string{},
		ExecutionPlugins: []config.PluginEntry{{Name: "fixture", Type: "http", URL: server.URL}}, Harness: composeHarness{}, StateRoot: root, CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: &toolsetIDs{}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{Workspace: source, UserInput: "Inspect project", Authority: authority.Selection{Profile: authority.Custom, Custom: &authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.SendToNetwork, authority.ExternalEffect, authority.UseCredential}, ReadRoots: []string{source}, DisclosureRoots: []string{source},
	}}})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first setup: %+v, %v", first, err)
	}
	second, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil || second.RunID != first.RunID || second.RunStatus != work.RunBlocked || len(engineModel.Requests()) != 0 {
		t.Fatalf("second setup: %+v, %v", second, err)
	}
	available.Store(true)
	third, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil || third.RunStatus != work.RunBlocked || len(engineModel.Requests()) != 1 {
		t.Fatalf("first implementation: %+v, %v", third, err)
	}
	fourth, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil || fourth.RunID != first.RunID || fourth.RunStatus != work.RunCompleted || len(engineModel.Requests()) != 2 {
		t.Fatalf("setup consumed repair budget: %+v, %v", fourth, err)
	}
	if fourth.Verification == outcome.Verified {
		t.Fatal("worker report substituted for independent verification")
	}
}

func TestPluginInterruptionReusesDiagnosisForUnchangedFailures(t *testing.T) {
	var available atomic.Bool
	available.Store(true)
	server := availabilityPluginServer(t, &available)
	source := t.TempDir()
	interactionModel := testutil.NewMock("interaction", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "decision", Name: "aip_submit_turn", Arguments: `{"disposition":"run","message":"Inspect project.","task_contract":{"goal":"Inspect project","observable_results":["A report"]}}`}}})
	engineModel := testutil.NewMock("execution",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-1", Name: "write_file", Arguments: `{"path":"attempt-1.txt","content":"first attempt"}`}}},
		testutil.ErrorTurn(errors.New("same implementation failure")),
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-2", Name: "write_file", Arguments: `{"path":"attempt-2.txt","content":"second attempt"}`}}},
		testutil.ErrorTurn(errors.New("same implementation failure")),
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "diagnosis", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"local","explanation":"The failure has one bounded cause.","next_step":"Correct the bounded cause."}`}}},
		testutil.Turn{Text: "report prepared"},
	)
	turnHost, err := aipapp.Compose(context.Background(), aipapp.Options{InteractionProvider: interactionModel, ExecutionProvider: engineModel, ExecutionTools: []string{"write_file"},
		ExecutionPlugins: []config.PluginEntry{{Name: "fixture", Type: "http", URL: server.URL}}, Harness: composeHarness{}, StateRoot: t.TempDir(), CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: &toolsetIDs{}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{Workspace: source, UserInput: "Inspect project", Authority: authority.Selection{Profile: authority.Custom, Custom: &authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.SendToNetwork, authority.WriteOrDelete, authority.ExternalEffect, authority.UseCredential}, ReadRoots: []string{source}, DisclosureRoots: []string{source},
	}}})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first failure: %+v, %v", first, err)
	}
	second, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil || second.RunStatus != work.RunBlocked {
		t.Fatalf("second failure: %+v, %v", second, err)
	}
	available.Store(false)
	for i := 0; i < 2; i++ {
		paused, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
		if err != nil || paused.RunID != first.RunID || paused.RunStatus != work.RunBlocked || engineModel.CallCount() != 5 {
			t.Fatalf("setup repeated diagnosis: %+v, %v, calls=%d", paused, err, engineModel.CallCount())
		}
	}
	available.Store(true)
	resumed, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil || resumed.RunID != first.RunID || resumed.RunStatus != work.RunCompleted || engineModel.CallCount() != 6 {
		t.Fatalf("diagnosed repair did not resume: %+v, %v, calls=%d", resumed, err, engineModel.CallCount())
	}
}
