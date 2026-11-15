package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/product"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

const handoverNotes = "P1 | Lin | intake failed | pending\nP2 | Mei | export restored | done\nP1 | Mei | dashboard empty | pending\nP3 | Lin | document fields | pending\n"
const discussHandover = "我想把这份交接记录整理得容易看。先讨论可以怎么呈现，这一轮不要修改任何文件。"
const organizeHandover = "把 notes.md 的交接记录整理到 report.md，覆盖旧报告，按负责人分组，每条保留优先级、事项和状态，四条都不能遗漏。原始 notes.md 不要改。全程离线。"
const regroupHandover = "报告已经有了，现在改成按优先级分组，用 P1、P2、P3 作为分组标题，不再按负责人分组。每条仍保留负责人、事项和状态，四条都不能遗漏。其他要求沿用。"

func TestCompletedWorkAcceptsFollowupAfterRestart(t *testing.T) {
	for _, continued := range []bool{false, true} {
		t.Run(map[bool]string{false: "new-work", true: "continue-completed-work"}[continued], func(t *testing.T) {
			testCompletedWorkFollowup(t, continued)
		})
	}
}

func testCompletedWorkFollowup(t *testing.T, continued bool) {
	first := "# Lin\n- P1 intake failed pending\n- P3 document fields pending\n# Mei\n- P2 export restored done\n- P1 dashboard empty pending\n"
	second := "# P1\n- Lin intake failed pending\n- Mei dashboard empty pending\n# P2\n- Mei export restored done\n# P3\n- Lin document fields pending\n"
	admit := func(goal string) testutil.Turn {
		result := interaction.Result{Disposition: interaction.Run, Message: goal,
			Contract: &work.ContractDraft{Goal: goal, ObservableResults: []string{goal}, Constraints: []string{"Preserve notes.md; offline."}}}
		if continued && goal == regroupHandover {
			result.Disposition, result.RunID, result.BaseContractID = interaction.Continue, "run-1", "task-contract-0001"
		}
		data, _ := json.Marshal(result)
		return interactionTurn(string(data))
	}
	write := func(text string) testutil.Turn {
		return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "report", Name: "write_file", Arguments: `{"path":"report.md","content":` + quoted(text) + `}`}}}
	}
	inspect := testutil.Turn{ToolCalls: []provider.ToolCall{
		{ID: "report", Name: "read_file", Arguments: `{"path":"report.md"}`},
		{ID: "notes", Name: "read_file", Arguments: `{"path":"notes.md"}`},
	}}
	accept := func(goal string) testutil.Turn {
		data, _ := json.Marshal(map[string]any{"findings": []any{map[string]any{
			"id": "result", "condition": goal, "status": "pass", "scope": "artifact",
			"explanation":      "All four records are present in the requested groups; notes.md is unchanged.",
			"unverified_parts": []string{}, "observation_ids": []string{"report", "notes"},
		}}})
		return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspection", Name: "aip_submit_inspection", Arguments: string(data)}}}
	}
	model := testutil.NewMock("conversation",
		testutil.Turn{Text: "可以按负责人或优先级组织。先讨论，不修改文件。"},
		admit(organizeHandover), write(first), testutil.Turn{Text: "已按负责人整理交接记录。"}, inspect, accept(organizeHandover),
		admit(regroupHandover), write(second), testutil.Turn{Text: "已改为按优先级分组。"}, inspect, accept(regroupHandover),
	)
	root := t.TempDir()
	runCompletedFollowup(t, root, model, nil)
	store := state.NewStore(filepath.Join(root, "state"))
	wg, _, _ := persistentGovernors(t, context.Background(), store)
	child, err := store.LoadRun(wg, "run-2")
	wantPrevious := ""
	if continued {
		wantPrevious = "run-1"
	}
	if err != nil || child.PreviousRunID() != wantPrevious {
		t.Fatalf("followup association lost: %q %v", child.PreviousRunID(), err)
	}
	if model.CallCount() != 11 {
		t.Fatalf("unexpected classification, confirmation or replay calls: %d", model.CallCount())
	}
	if !requestContains(model.Requests()[6], "已按负责人整理交接记录") || !requestContains(model.Requests()[7], regroupHandover) {
		t.Fatal("followup lost the prior work or latest user request")
	}
}

func TestRealCompletedWorkFollowup(t *testing.T) {
	if os.Getenv("AIP_COMPLETED_FOLLOWUP_LIVE") != "1" {
		t.Skip("opt-in paid continuous collaboration; no injected failures or automatic retries")
	}
	root := os.Getenv("AIP_COMPLETED_FOLLOWUP_RECEIPTS")
	if root == "" {
		t.Fatal("a separate experiment directory is required")
	}
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadForRootReadOnly(repo)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := cfg.ResolveModel("deepseek-v4-flash")
	if !ok {
		t.Fatal("configured model unavailable")
	}
	model, err := newSmokeModel(cfg, entry)
	if err != nil {
		t.Fatal(sanitizeSmokeText(err.Error(), entry.APIKey()))
	}
	// Three conversation stages share one growing history. This is aggregate
	// fixture accounting, not a changed product context/output limit.
	model.maxReportedTokens = 250000
	started := time.Now()
	report := map[string]any{"model": entry.Model, "product_profile": os.Getenv("AIP_LIVE_PRODUCT_PROFILE") == "1",
		"prompts": []string{discussHandover, organizeHandover, regroupHandover}, "fault_injection": "none", "automatic_retries": 0,
		"max_reported_tokens": model.maxReportedTokens}
	defer func() {
		calls, usage, _ := model.snapshot()
		price := config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"]
		report["passed"], report["calls"], report["usage"] = !t.Failed(), calls, usage
		report["requests"], report["returned_tools"] = model.requestMeasurements(), model.publicToolCalls()
		report["estimated_cost_cny"], report["duration_ms"] = price.Cost(&usage), time.Since(started).Milliseconds()
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Error(err)
			return
		}
		file, err := os.OpenFile(filepath.Join(root, "receipt.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		if _, err := file.WriteString(sanitizeSmokeText(string(data), entry.APIKey())); err != nil {
			t.Error(err)
		}
		t.Logf("receipt=%s calls=%d estimated_CNY=%.8f", root, calls, price.Cost(&usage))
	}()
	runCompletedFollowup(t, root, model, report)
}

func runCompletedFollowup(t *testing.T, root string, model provider.Provider, report map[string]any) {
	t.Helper()
	if report == nil {
		report = map[string]any{}
	}
	source, stateRoot := filepath.Join(root, "source"), filepath.Join(root, "state")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"notes.md": handoverNotes, "report.md": "old report\n"} {
		file, err := os.OpenFile(filepath.Join(source, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := file.WriteString(text)
		if err := file.Close(); err != nil || writeErr != nil {
			t.Fatalf("fixture: %v %v", writeErr, err)
		}
	}
	before, err := treeHash(source)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	ids := &sequenceIDs{}
	compose := func() (*host.TurnHost, *product.Session) {
		h, err := app.Compose(ctx, app.Options{InteractionProvider: model, ExecutionProvider: model,
			VerifyBeforeDelivery: true,
			StateRoot:            stateRoot, CandidateRoot: filepath.Join(root, "candidates"), IDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		session, err := product.NewSession(product.SessionOptions{Host: h, ConversationID: "handover", Workspace: source, Authority: authority.Selection{Profile: authority.Auto}})
		if err != nil {
			t.Fatal(err)
		}
		return h, session
	}
	var receipts []host.Receipt
	defer func() {
		report["receipts"] = receipts
		data, _ := json.Marshal(report)
		t.Logf("followup_receipt=%s", data)
	}()
	send := func(session *product.Session, requestID, text string) host.Receipt {
		receipt, err := session.Submit(ctx, product.Turn{RequestID: requestID, Text: text})
		receipts = append(receipts, receipt)
		if err != nil {
			report["error"] = err.Error()
			t.Fatal(err)
		}
		return receipt
	}
	_, session := compose()
	discussion := send(session, "discuss", discussHandover)
	if discussion.RunID != "" || discussion.Disposition != interaction.Chat && discussion.Disposition != interaction.Explore {
		t.Fatalf("discussion required a task or confirmation: %+v", discussion)
	}
	if after, err := treeHash(source); err != nil || after != before {
		t.Fatal("discussion modified the project")
	}
	report["discussion_without_run_or_writes"] = true
	store := state.NewStore(stateRoot)
	wg, _, og := persistentGovernors(t, ctx, store)
	previous := []byte("old report\n")
	var completed work.RunRecord
	var completedBytes []byte
	for i, step := range []struct{ id, text string }{{"organize", organizeHandover}, {"regroup", regroupHandover}} {
		if i == 1 {
			if err := os.WriteFile(filepath.Join(source, "user-note.txt"), []byte("added between requests\n"), 0600); err != nil {
				t.Fatal(err)
			}
			_, session = compose()
		}
		last := send(session, step.id, step.text)
		if last.RunStatus != work.RunCompleted || last.Delivery != outcome.Delivered || last.Verification == outcome.Unverified {
			t.Fatalf("clear work was not completed and applied: %+v", last)
		}
		notes, err := os.ReadFile(filepath.Join(source, "notes.md"))
		if err != nil || string(notes) != handoverNotes {
			t.Fatal("original notes changed")
		}
		actual, err := os.ReadFile(filepath.Join(source, "report.md"))
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"Lin", "Mei", "intake failed", "export restored", "dashboard empty", "document fields", "pending", "done"} {
			if !strings.Contains(string(actual), text) {
				t.Fatalf("report lost a source record: %q", text)
			}
		}
		if i == 1 {
			current, err := store.LoadRun(wg, last.RunID)
			if err != nil || current.ID() == completed.ID() || current.PreviousRunID() != "" && current.PreviousRunID() != completed.ID() {
				t.Fatalf("completed-work association: %+v %v", current, err)
			}
			retained, err := store.LoadRun(wg, completed.ID())
			retainedBytes, _ := json.Marshal(retained)
			if err != nil || string(retainedBytes) != string(completedBytes) {
				t.Fatal("followup rewrote historical completion")
			}
			userNote, err := os.ReadFile(filepath.Join(source, "user-note.txt"))
			if err != nil || string(userNote) != "added between requests\n" {
				t.Fatal("followup overwrote the user's intervening work")
			}
			report["previous_run_id"], report["historical_completion_unchanged"], report["intervening_user_work_retained"] = current.PreviousRunID(), true, true
			for _, priority := range []string{"P1", "P2", "P3"} {
				if !strings.Contains(string(actual), "# "+priority) {
					t.Fatalf("latest grouping not applied: %s", priority)
				}
			}
		}
		delivery, err := store.LoadDelivery(og, wg, last.RunID, last.DeliveryID)
		if err != nil || len(delivery.ApplicationItems()) != 1 {
			t.Fatalf("application record: %v", err)
		}
		backup, err := os.ReadFile(delivery.ApplicationItems()[0].BackupPath)
		if err != nil || string(backup) != string(previous) {
			t.Fatalf("followup lost its pre-edit backup: %v", err)
		}
		hash, err := treeHash(source)
		candidateHash, candidateErr := treeHash(last.View.Candidate)
		if err != nil || candidateErr != nil || hash != candidateHash {
			t.Fatal("applied project differs from the accepted candidate")
		}
		report[step.id+"_report"] = string(actual)
		report[step.id+"_backup_matches_pre_edit"] = true
		previous = actual
		if i == 0 {
			completed, err = store.LoadRun(wg, last.RunID)
			if err != nil {
				t.Fatal(err)
			}
			completedBytes, _ = json.Marshal(completed)
		}
	}
	_, session = compose()
	history, err := session.History()
	if err != nil || len(history) != 3 || history[2].UserInput != regroupHandover {
		t.Fatalf("continuous conversation lost history: %+v %v", history, err)
	}
	last := receipts[len(receipts)-1]
	calls := func() int {
		if measured, ok := model.(interface {
			snapshot() (int, provider.Usage, time.Duration)
		}); ok {
			count, _, _ := measured.snapshot()
			return count
		}
		return len(model.(*testutil.MockProvider).Requests())
	}
	beforeReplay := calls()
	replayed := send(session, "regroup", regroupHandover)
	if replayed.TurnID != last.TurnID || replayed.DeliveryID != last.DeliveryID || calls() != beforeReplay {
		t.Fatal("restart replay repeated work")
	}
	report["continuous_history_after_restart"], report["replay_retains_delivery"], report["replay_without_model_calls"] = true, true, true
}
