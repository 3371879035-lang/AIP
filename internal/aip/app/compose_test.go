package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestDefaultDeliveryDoesNotCallIndependentModel(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "result.txt"), []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	interaction := testutil.NewMock("interaction", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "admit", Name: "aip_submit_turn", Arguments: `{"disposition":"run","message":"Prepare the requested result.","task_contract":{"goal":"update result.txt","observable_results":["result.txt contains after"]}}`}}})
	worker := testutil.NewMock("worker", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"result.txt","content":"after"}`}}}, testutil.Turn{Text: "Prepared the requested update."})
	stateRoot := t.TempDir()
	h, err := Compose(context.Background(), Options{InteractionProvider: interaction, ExecutionProvider: worker, StateRoot: stateRoot, CandidateRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := h.HandleTurn(context.Background(), host.TurnRequest{ConversationID: "default-delivery", RequestID: "first", UserInput: "Update result.txt to after.", Workspace: source, Authority: authority.Selection{Profile: authority.Auto}})
	if err != nil {
		t.Fatal(err)
	}
	if len(worker.Requests()) != 2 || receipt.Verification != outcome.Unverified || receipt.Delivery != outcome.Delivered {
		t.Fatalf("default work performed an unrequested inspection: requests=%d receipt=%+v", len(worker.Requests()), receipt)
	}
	if limits := strings.Join(receipt.View.Limits, " "); strings.Contains(limits, "Update result.txt") || !strings.Contains(limits, "未进行独立复核") {
		t.Errorf("unchecked work echoed the task instead of indicating that review was optional: %s", limits)
	}
	if data, err := os.ReadFile(filepath.Join(source, "result.txt")); err != nil || string(data) != "after" {
		t.Fatalf("default delivery: %q %v", data, err)
	}
	worker.Append(testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "observed-result", Name: "read_file", Arguments: `{"path":"result.txt"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspection", Name: "aip_submit_inspection", Arguments: `{"findings":[{"id":"result","condition":"Update result.txt to after.","status":"pass","scope":"artifact","explanation":"The sealed result.txt contains after.","unverified_parts":[],"observation_ids":["observed-result"],"lesson":"Check the final artifact, not the staging copy."}]}`}}})
	review := host.TurnRequest{ConversationID: "default-delivery", RequestID: "review", ContinueRunID: receipt.RunID, VerificationOnly: true}
	verified, err := h.HandleTurn(context.Background(), review)
	if err != nil || verified.Verification != outcome.Verified || verified.RunID != receipt.RunID || verified.AttemptID != receipt.AttemptID || verified.DeliveryID != receipt.DeliveryID || verified.Delivery != outcome.Delivered {
		t.Fatalf("on-demand review lost work or delivery: %+v %v", verified, err)
	}
	if receipt.View.Lesson != "" || verified.View.Lesson != "Check the final artifact, not the staging copy." {
		t.Fatal("a lesson should only be suggested by the requested, successful inspection")
	}
	if len(worker.Requests()) != 4 || interaction.CallCount() != 1 {
		t.Fatal("review reran work or interaction")
	}
	inspectionInput := worker.Requests()[2].Messages[1].Content
	if !strings.Contains(inspectionInput, "host-delivery-application") || !strings.Contains(inspectionInput, `"backup_status":"preserved"`) || strings.Contains(inspectionInput, "delivery-backups") {
		t.Fatal("review did not receive AIP-owned application/backup facts, or exposed private backup paths")
	}
	if _, err := h.HandleTurn(context.Background(), review); err != nil || len(worker.Requests()) != 4 {
		t.Fatal("review replay called the model", err)
	}
	review.VerificationOnly = false
	if _, err := h.HandleTurn(context.Background(), review); err == nil {
		t.Fatal("review identity was reused as implementation continuation")
	}
	review.VerificationOnly, review.ConversationID, review.RequestID = true, "other-conversation", "foreign-review"
	if _, err := h.HandleTurn(context.Background(), review); err == nil {
		t.Fatal("another conversation obtained review access")
	}
	backups, err := filepath.Glob(filepath.Join(stateRoot, "delivery-backups", receipt.DeliveryID, "*.bak"))
	if err != nil || len(backups) != 1 {
		t.Fatal("expected one original backup", err)
	}
	if err := os.WriteFile(backups[0], []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	worker.Append(testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "review", Name: "aip_submit_inspection", Arguments: `{"findings":[{"id":"unknown","condition":"Update result.txt to after.","status":"unavailable","scope":"artifact","explanation":"Review retained backup facts.","unverified_parts":["Update result.txt to after."],"observation_ids":[]}]}`}}})
	rechecked, err := h.HandleTurn(context.Background(), host.TurnRequest{ConversationID: "default-delivery", RequestID: "changed-backup-review", ContinueRunID: receipt.RunID, VerificationOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if rechecked.Verification != outcome.Unverified || rechecked.View.Lesson != "" || rechecked.View.Summary == receipt.View.Summary || rechecked.View.RequiredNext == receipt.View.RequiredNext || rechecked.DeliveryID != receipt.DeliveryID {
		t.Errorf("an inconclusive review looked like an unrequested one or changed delivery: %+v", rechecked.View)
	}
	restored, err := h.InspectRun("default-delivery", receipt.RunID)
	if err != nil || !reflect.DeepEqual(restored.View, rechecked.View) || worker.CallCount() != 5 {
		t.Fatalf("restore lost the latest review or called the model again: %+v %v", restored.View, err)
	}
	if !strings.Contains(worker.Requests()[4].Messages[1].Content, `"backup_status":"changed"`) {
		t.Fatal("backup claim trusted a path without checking its bytes")
	}
	// A counterexample without a valid citation is useful, but not a verdict.
	worker.Append(testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "review-concern", Name: "aip_submit_inspection", Arguments: `{"findings":[
		{"id":"suspect","condition":"Update result.txt","status":"fail","scope":"artifact","observation_ids":["old-read"],"unverified_parts":[],"explanation":"The output may be stale."},
		{"id":"other","condition":"Generate a chart","status":"fail","scope":"artifact","observation_ids":[],"unverified_parts":[],"explanation":"Missing chart."}
	]}`}}})
	review.ConversationID, review.RequestID = "default-delivery", "issue"
	issue, err := h.HandleTurn(context.Background(), review)
	if err != nil || issue.Verification != outcome.Unverified || issue.RunStatus != work.RunCompleted || issue.DeliveryID != receipt.DeliveryID {
		t.Fatalf("an unproven suspicion changed the verdict or delivery: %+v %v", issue, err)
	}
	text := strings.Join(issue.View.Limits, " ")
	if !strings.Contains(issue.View.Summary, "待核实") || !strings.Contains(text, "may be stale") || strings.Contains(text, "chart") {
		t.Errorf("current review issue was lost or an invented requirement was shown: %+v", issue.View)
	}
	worker.Append(testutil.Turn{Text: "I did not finish the review."})
	review.RequestID = "next-review"
	latest, err := h.HandleTurn(context.Background(), review)
	if err != nil || latest.Verification != outcome.Unverified || strings.Contains(strings.Join(latest.View.Limits, " "), "stale") {
		t.Fatalf("historical issue leaked into a different review: %+v %v", latest, err)
	}
}

func TestOptionsAcceptCapabilitiesNotWholeRuntime(t *testing.T) {
	typ := reflect.TypeOf(Options{})
	if _, ok := typ.FieldByName("Runtime"); ok {
		t.Fatal("Options still accepts a whole Runtime")
	}
	for _, name := range []string{"InteractionProvider", "ExecutionProvider"} {
		if _, ok := typ.FieldByName(name); !ok {
			t.Fatalf("Options is missing %s", name)
		}
	}
}

func TestComposeSuppliesProductionClockAndIDs(t *testing.T) {
	host, err := Compose(context.Background(), Options{
		InteractionProvider: testutil.NewMock("interaction"),
		ExecutionProvider:   testutil.NewMock("execution"),
		StateRoot:           t.TempDir(),
		CandidateRoot:       t.TempDir(),
	})
	if err != nil || host == nil {
		t.Fatalf("Compose = %v, %v", host, err)
	}
}

func TestRandomIDsAreKindedAndDistinct(t *testing.T) {
	ids := randomIDs{}
	first, err := ids.Next("turn")
	if err != nil {
		t.Fatal(err)
	}
	second, err := ids.Next("turn")
	if err != nil {
		t.Fatal(err)
	}
	if first == second || len(first) != len("turn-")+32 || first[:5] != "turn-" {
		t.Fatalf("unexpected IDs %q %q", first, second)
	}
}

func TestComposeCrashWindowRecoversCommittedRequestWithoutCallingModelOrCreatingRun(t *testing.T) {
	ctx := context.Background()
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	source := t.TempDir()
	store := state.NewStore(stateRoot)
	workOwner, err := store.LoadOrCreateOwner(ctx, state.WorkOwner)
	if err != nil {
		t.Fatal(err)
	}
	authorityOwner, err := store.LoadOrCreateOwner(ctx, state.AuthorityOwner)
	if err != nil {
		t.Fatal(err)
	}
	workGovernor, err := work.NewGovernorWithOwner(workOwner)
	if err != nil {
		t.Fatal(err)
	}
	authorityGovernor, err := authority.NewGovernorWithOwner(authorityOwner)
	if err != nil {
		t.Fatal(err)
	}
	createdAt := time.Unix(100, 0).UTC()
	contract, err := workGovernor.NewTaskContractRevision("run-original", 1, work.ContractDraft{
		Goal: "create a report", ObservableResults: []string{"the report exists"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	run, err := workGovernor.NewRun(work.NewRunParams{
		ID: "run-original", ConversationID: "conversation-1", RequestID: "request-1", TurnID: "turn-original",
		ContractRevision: contract, AuthorityGrantID: "authority-original",
		CandidateWorkspaceRoot: filepath.Join(candidateRoot, "run-original"), CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := workGovernor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := authority.CompileSelection(authority.Selection{Profile: authority.Protected}, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authorityGovernor.NewRunGrant("authority-original", run, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}

	interactionModel := testutil.NewMock("interaction-must-not-run")
	executionModel := testutil.NewMock("execution-must-not-run")
	func() {
		lease, err := agent.TryAcquireSessionLease(filepath.Join(candidateRoot, ".run-leases", run.ID()+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Release()
		live, err := Compose(ctx, Options{InteractionProvider: interactionModel, ExecutionProvider: executionModel, StateRoot: stateRoot, CandidateRoot: candidateRoot})
		if err != nil {
			t.Fatal(err)
		}
		view, err := live.InspectRun("conversation-1", run.ID())
		if err != nil || view.RunStatus != work.RunRunning {
			t.Fatalf("composition interrupted live work: %+v %v", view, err)
		}
	}()
	turnHost, err := Compose(ctx, Options{
		InteractionProvider: interactionModel, ExecutionProvider: executionModel,
		StateRoot: stateRoot, CandidateRoot: candidateRoot,
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{
		ConversationID: "conversation-1", RequestID: "request-1", UserInput: "Create a report.",
		Workspace: source, Authority: authority.Selection{Profile: authority.Protected},
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunID != "run-original" || receipt.TurnID != "turn-original" || interactionModel.CallCount() != 0 || executionModel.CallCount() != 0 {
		t.Fatalf("recovered receipt = %+v; calls interaction=%d execution=%d", receipt, interactionModel.CallCount(), executionModel.CallCount())
	}
	if receipt.RunStatus != work.RunBlocked {
		t.Fatalf("composition left interrupted work %q; ordinary continuation requires blocked", receipt.RunStatus)
	}
	ids, err := store.ListRunIDs(ctx)
	if err != nil || !reflect.DeepEqual(ids, []string{"run-original"}) {
		t.Fatalf("Run IDs = %v, %v", ids, err)
	}
}

type cancelEvidenceIDs struct{ cancel context.CancelFunc }

func (ids cancelEvidenceIDs) Next(kind string) (string, error) {
	if kind == "evidence" {
		ids.cancel()
	}
	return randomIDs{}.Next(kind)
}

func TestComposeResumesSealedWorkWithoutUnrequestedReview(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source, stateRoot, candidateRoot := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "result.txt"), []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	interactionModel := testutil.NewMock("interaction", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "admit", Name: "aip_submit_turn", Arguments: `{"disposition":"run","message":"Update the requested result.","task_contract":{"goal":"update result.txt","observable_results":["result.txt contains after"]}}`}}})
	worker := testutil.NewMock("worker", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"result.txt","content":"after"}`}}}, testutil.Turn{Text: "Prepared."})
	first, err := Compose(ctx, Options{InteractionProvider: interactionModel, ExecutionProvider: worker, StateRoot: stateRoot, CandidateRoot: candidateRoot, IDs: cancelEvidenceIDs{cancel}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = first.HandleTurn(ctx, host.TurnRequest{ConversationID: "sealed-recovery", RequestID: "initial", UserInput: "Update result.txt to after.", Workspace: source, Authority: authority.Selection{Profile: authority.Auto}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected evidence-publication interruption: %v", err)
	}
	store := state.NewStore(stateRoot)
	runIDs, err := store.ListRunIDs(context.Background())
	if err != nil || len(runIDs) != 1 {
		t.Fatalf("interrupted Run identity: %v %v", runIDs, err)
	}
	if data, err := os.ReadFile(filepath.Join(source, "result.txt")); err != nil || string(data) != "before" {
		t.Fatalf("interrupted work was applied: %q %v", data, err)
	}
	noInteraction, noWorker := testutil.NewMock("must-not-repeat-interaction"), testutil.NewMock("must-not-repeat-work-or-review")
	restarted, err := Compose(context.Background(), Options{InteractionProvider: noInteraction, ExecutionProvider: noWorker, StateRoot: stateRoot, CandidateRoot: candidateRoot})
	if err != nil {
		t.Fatal(err)
	}
	paused, err := restarted.InspectRun("sealed-recovery", runIDs[0])
	if err != nil || paused.RunStatus != work.RunBlocked || noWorker.CallCount() != 0 || noInteraction.CallCount() != 0 {
		t.Fatalf("startup did not pause without model work: %+v %v", paused, err)
	}
	continued, err := restarted.HandleTurn(context.Background(), host.TurnRequest{ConversationID: "sealed-recovery", RequestID: "continue", ContinueRunID: runIDs[0]})
	if err != nil || continued.RunID != runIDs[0] || continued.AttemptID != paused.AttemptID || continued.RunStatus != work.RunCompleted || continued.Delivery != outcome.Delivered || continued.Verification != outcome.Unverified {
		t.Fatalf("sealed continuation: %+v %v", continued, err)
	}
	if noWorker.CallCount() != 0 || noInteraction.CallCount() != 0 {
		t.Fatalf("ordinary continuation added model work: interaction=%d worker=%d", noInteraction.CallCount(), noWorker.CallCount())
	}
	if data, err := os.ReadFile(filepath.Join(source, "result.txt")); err != nil || string(data) != "after" {
		t.Fatalf("saved candidate was not delivered: %q %v", data, err)
	}
}
