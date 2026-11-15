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

const runningCorrection = "我改主意了：不要按负责人分组，改成按优先级分组，用 P1、P2、P3 作为分组标题。每条保留负责人、事项和状态，四条不能遗漏；notes.md 不要改，全程离线。前面的负责人分组要求作废，直接按这个新要求继续。"
const priorityReport = "# P1\n- Lin intake failed pending\n- Mei dashboard empty pending\n# P2\n- Mei export restored done\n# P3\n- Lin document fields pending\n"

func TestRunningCorrectionAlsoReachesIndependentRepairDiagnosis(t *testing.T) {
	correctedRepairRequest(t)
}

func TestConfirmedRunningCorrectionSupersedesEarlierAcceptance(t *testing.T) {
	correctedRepairRequest(t, true)
}

func correctedRepairRequest(t *testing.T, confirmation ...bool) provider.Request {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	source, root := copyFixture(t), t.TempDir()
	originalConfig, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	stateRoot := filepath.Join(root, "state")
	store := state.NewStore(stateRoot)
	wg, _, og := persistentGovernors(t, ctx, store)
	const original = "Enable export and use draft as the export directory. Preserve the other settings."
	const correction = "Correction: use output as the export directory, not draft. The earlier draft requirement is withdrawn. Preserve other settings and continue offline."
	confirmed := len(confirmation) != 0 && confirmation[0]
	disposition, runRequest := interaction.Run, "initial"
	if confirmed {
		disposition, runRequest = interaction.Clarify, "confirm"
	}
	admission, _ := json.Marshal(interaction.Result{Disposition: disposition, Message: "I will enable export.", Contract: &work.ContractDraft{
		Goal: "Enable export with directory draft", ObservableResults: []string{"export is enabled", "export directory is draft"}, Constraints: []string{"preserve unrelated settings"},
	}})
	parent := testutil.NewMock("interaction", interactionTurn(string(admission)))
	turns := append([]testutil.Turn{{ToolCalls: []provider.ToolCall{{ID: "obsolete", Name: "write_file", Arguments: `{"path":"obsolete.txt","content":"must not run"}`}}}}, repairCheckpointTurns()[:4]...)
	turns = append(turns,
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "diagnosis", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"local","explanation":"Restore valid JSON using the corrected output directory.","next_step":"Repair the settings against the current request."}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "updated"})
	worker := testutil.NewMock("work-and-review", turns...)
	var h *host.TurnHost
	var queued work.RunRecord
	model := &workInputModel{model: worker, before: func(call int) {
		if call != 1 {
			return
		}
		match, found, err := store.FindRunRequest(ctx, wg, "corrected-repair", runRequest)
		if err != nil || !found {
			t.Fatalf("active work missing: %v %v", found, err)
		}
		queued = match.Run
		if err := h.QueueInput(ctx, "corrected-repair", queued.ID(), "correction", correction); err != nil {
			t.Fatal(err)
		}
	}}
	h, err = app.Compose(ctx, app.Options{InteractionProvider: parent, ExecutionProvider: model,
		Harness: newAppConfigHarness(t, source), StateRoot: stateRoot, CandidateRoot: filepath.Join(root, "candidates")})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := h.HandleTurn(ctx, host.TurnRequest{ConversationID: "corrected-repair", RequestID: "initial", UserInput: original,
		Workspace: source, Authority: authority.Selection{Profile: authority.Auto}})
	if confirmed {
		if err != nil || receipt.Disposition != interaction.Clarify || worker.CallCount() != 0 {
			t.Fatalf("confirmation started work early: %+v %v", receipt, err)
		}
		receipt, err = h.HandleTurn(ctx, host.TurnRequest{ConversationID: "corrected-repair", RequestID: "confirm", UserInput: "Yes",
			InReplyToTurnID: receipt.TurnID, ConfirmUnderstandingID: receipt.UnderstandingID, Workspace: source, Authority: authority.Selection{Profile: authority.Auto}})
	}
	if err != nil || receipt.RunStatus != work.RunCompleted || receipt.Delivery != outcome.Delivered {
		t.Fatalf("corrected work did not finish: %+v %v", receipt, err)
	}
	if confirmed && receipt.Verification != outcome.Verified {
		t.Fatalf("withdrawn goal still affected acceptance: verification=%s limits=%+v", receipt.Verification, receipt.View.Limits)
	}
	if worker.CallCount() != 8 || parent.CallCount() != 1 {
		t.Fatalf("unexpected model calls: work=%d interaction=%d", worker.CallCount(), parent.CallCount())
	}
	input := worker.Requests()[5].Messages[1].Content
	if !strings.Contains(input, correction) {
		t.Fatalf("independent diagnosis lost the consumed user correction: %s", input)
	}
	if strings.Contains(input, "definitely right") || strings.Contains(input, "must not run") {
		t.Fatal("worker narrative or cancelled proposal leaked into isolated diagnosis")
	}
	run, err := store.LoadRun(wg, receipt.RunID)
	if err != nil || run.ID() != queued.ID() || run.AuthorityGrantID() != queued.AuthorityGrantID() || len(run.AttemptIDs()) != 1 {
		t.Fatalf("correction changed work identity or permissions: %+v %v", run, err)
	}
	delivery, err := store.LoadDelivery(og, wg, receipt.RunID, receipt.DeliveryID)
	if err != nil || len(delivery.ApplicationItems()) != 1 {
		t.Fatalf("delivery backup unavailable: %v", err)
	}
	backup, err := os.ReadFile(delivery.ApplicationItems()[0].BackupPath)
	if err != nil || string(backup) != string(originalConfig) {
		t.Fatal("original configuration backup lost")
	}
	return worker.Requests()[5]
}

func TestRunningCorrectionControlsWorkAndIndependentAcceptance(t *testing.T) {
	for _, stale := range []bool{false, true} {
		t.Run(map[bool]string{false: "latest-goal", true: "obsolete-goal"}[stale], func(t *testing.T) {
			admission, _ := json.Marshal(interaction.Result{Disposition: interaction.Run, Message: "按负责人整理报告。",
				Contract: &work.ContractDraft{Goal: organizeHandover, ObservableResults: []string{organizeHandover}}})
			parent := testutil.NewMock("interaction", interactionTurn(string(admission)))
			text, status := priorityReport, "pass"
			if stale {
				text, status = "# Lin\n- P1 intake failed pending\n- P3 document fields pending\n# Mei\n- P2 export restored done\n- P1 dashboard empty pending\n", "fail"
			}
			worker := testutil.NewMock("work",
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "obsolete-inflight-write", Name: "write_file", Arguments: `{"path":"obsolete.txt","content":"must not execute"}`}}},
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "report", Name: "write_file", Arguments: `{"path":"report.md","content":` + quoted(text) + `}`}}},
				testutil.Turn{Text: "报告已经整理。"})
			assessment, _ := json.Marshal(map[string]any{"findings": []any{map[string]any{
				"id": "current-request", "condition": organizeHandover + "\n\n" + runningCorrection,
				"status": status, "scope": "artifact", "explanation": "Assess the latest grouping; the earlier grouping was explicitly withdrawn.",
				"unverified_parts": []string{}, "observation_ids": []string{"report", "notes"},
			}}})
			checker := testutil.NewMock("independent-check", testutil.Turn{ToolCalls: []provider.ToolCall{
				{ID: "report", Name: "read_file", Arguments: `{"path":"report.md"}`},
				{ID: "notes", Name: "read_file", Arguments: `{"path":"notes.md"}`},
			}}, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspection", Name: "aip_submit_inspection", Arguments: string(assessment)}}})
			runRunningCorrection(t, t.TempDir(), parent, worker, checker, stale, nil, runningCorrection, false)
			if parent.CallCount() != 1 || worker.CallCount() != 3 || checker.CallCount() != 2 {
				t.Fatal("correction added another model loop or confirmation")
			}
			if !requestContains(worker.Requests()[1], runningCorrection) {
				t.Fatal("the original user correction did not reach the working model")
			}
			var source struct {
				Current []string `json:"current_task_requests"`
				History []string `json:"user_requests"`
			}
			if err := json.Unmarshal([]byte(checker.Requests()[0].Messages[1].Content), &source); err != nil ||
				!reflect.DeepEqual(source.Current, []string{organizeHandover, runningCorrection}) || !reflect.DeepEqual(source.History, source.Current) {
				t.Fatalf("independent check did not receive chronological user instructions: %+v %v", source, err)
			}
		})
	}
}

func TestRealRunningCorrection(t *testing.T) {
	realRunningCorrection(t, runningCorrection, false)
}

func TestRealRunningDeliveryPreference(t *testing.T) {
	if os.Getenv("AIP_RUNNING_DELIVERY_REVIEW_LIVE") != "1" {
		t.Skip("opt-in real user delivery preference during work")
	}
	realRunningCorrection(t, runningCorrection+" 这次先不要应用到我的项目，准备好候选给我查看，我决定以后再应用。", true)
}

func realRunningCorrection(t *testing.T, correction string, candidateOnly bool) {
	t.Helper()
	if os.Getenv("AIP_RUNNING_CORRECTION_LIVE") != "1" {
		t.Skip("opt-in paid correction during an in-flight model request")
	}
	root := os.Getenv("AIP_RUNNING_CORRECTION_RECEIPTS")
	if root == "" {
		t.Fatal("a separate experimental directory is required")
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
	model.maxReportedTokens = 180000
	report := map[string]any{"model": entry.Model, "initial_prompt": organizeHandover, "correction_prompt": correction,
		"product_profile": os.Getenv("AIP_LIVE_PRODUCT_PROFILE") == "1", "automatic_retries": 0,
		"input_timing": "queue the user's correction after the first execution request is prepared, before its response is consumed; no response or tool failure injection"}
	started := time.Now()
	defer func() {
		calls, usage, _ := model.snapshot()
		price := config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"]
		report["passed"], report["calls"], report["usage"] = !t.Failed(), calls, usage
		report["estimated_cost_cny"], report["duration_ms"] = price.Cost(&usage), time.Since(started).Milliseconds()
		report["requests"], report["returned_tools"] = model.requestMeasurements(), model.publicToolCalls()
		report["provider_stops"] = model.stopReasons()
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
	}()
	runRunningCorrection(t, root, model, model, model, false, report, correction, candidateOnly)
}

func TestRunningDeliveryPreference(t *testing.T) {
	testRunningDeliveryPreference(t, true)
}

func TestRunningPreferenceCannotGrantAutomaticApplication(t *testing.T) {
	testRunningDeliveryPreference(t, false)
}

func testRunningDeliveryPreference(t *testing.T, review bool) {
	t.Helper()
	choice := "先只供我审阅，不写回原项目。"
	if !review {
		choice = "现在按通常方式应用到项目。"
	}
	correction := runningCorrection + " " + choice
	admission, _ := json.Marshal(interaction.Result{Disposition: interaction.Run, Message: "按负责人整理报告。",
		Contract: &work.ContractDraft{Goal: organizeHandover, ObservableResults: []string{organizeHandover}}})
	parent := testutil.NewMock("interaction", interactionTurn(string(admission)))
	worker := testutil.NewMock("work",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "obsolete-inflight-write", Name: "write_file", Arguments: `{"path":"obsolete.txt","content":"must not execute"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{
			{ID: "delivery-choice", Name: "aip_set_delivery_preference", Arguments: `{"candidate_only":` + map[bool]string{true: "true", false: "false"}[review] + `,"source_quote":` + quoted(choice) + `}`},
			{ID: "report", Name: "write_file", Arguments: `{"path":"report.md","content":` + quoted(priorityReport) + `}`},
		}}, testutil.Turn{Text: "候选报告已准备，尚未写回项目。"})
	assessment, _ := json.Marshal(map[string]any{"findings": []any{map[string]any{
		"id": "current-request", "condition": organizeHandover + "\n\n" + correction,
		"status": "pass", "scope": "artifact", "explanation": "The candidate follows the revised request; application is a Host decision.",
		"unverified_parts": []string{}, "observation_ids": []string{"report", "notes"},
	}}})
	checker := testutil.NewMock("independent-check", testutil.Turn{ToolCalls: []provider.ToolCall{
		{ID: "report", Name: "read_file", Arguments: `{"path":"report.md"}`},
		{ID: "notes", Name: "read_file", Arguments: `{"path":"notes.md"}`},
	}}, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspection", Name: "aip_submit_inspection", Arguments: string(assessment)}}})
	runRunningCorrection(t, t.TempDir(), parent, worker, checker, false, nil, correction, true, !review)
	if parent.CallCount() != 1 || worker.CallCount() != 3 || checker.CallCount() != 2 {
		t.Fatal("delivery preference added a classification call or another loop")
	}
	for i, request := range worker.Requests() {
		available := false
		for _, schema := range request.Tools {
			available = available || schema.Name == "aip_set_delivery_preference"
		}
		if available != (i > 0) {
			t.Fatal("a delivery interaction step was added to ordinary work before user input")
		}
	}
}

func runRunningCorrection(t *testing.T, root string, parent, worker, checker provider.Provider, stale bool, report map[string]any, correction string, candidateOnly bool, withoutAutomatic ...bool) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	store := state.NewStore(stateRoot)
	wg, _, og := persistentGovernors(t, ctx, store)
	var h *host.TurnHost
	var queuedRun work.RunRecord
	model := &workInputModel{model: worker, before: func(call int) {
		if call != 1 {
			return
		}
		match, found, err := store.FindRunRequest(ctx, wg, "correction", "initial")
		if err != nil || !found {
			t.Fatalf("active work unavailable: %v %v", found, err)
		}
		queuedRun = match.Run
		for repeat := 0; repeat < 2; repeat++ {
			if err := h.QueueInput(ctx, "correction", queuedRun.ID(), "correction-message", correction); err != nil {
				t.Fatal(err)
			}
		}
	}}
	options := app.Options{InteractionProvider: parent, ExecutionProvider: model, VerificationProvider: checker,
		StateRoot: stateRoot, CandidateRoot: filepath.Join(root, "candidates")}
	var err error
	h, err = app.Compose(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	selection := authority.Selection{Profile: authority.Auto}
	if len(withoutAutomatic) != 0 && withoutAutomatic[0] {
		scope, err := authority.CompileSelection(selection, source, nil)
		if err != nil {
			t.Fatal(err)
		}
		caps := scope.Capabilities[:0]
		for _, capability := range scope.Capabilities {
			if capability != authority.AutomaticDelivery {
				caps = append(caps, capability)
			}
		}
		scope.Capabilities = caps
		selection = authority.Selection{Profile: authority.Custom, Custom: &scope}
	}
	session, err := product.NewSession(product.SessionOptions{Host: h, ConversationID: "correction", Workspace: source, Authority: selection})
	if err != nil {
		t.Fatal(err)
	}
	request := product.Turn{RequestID: "initial", Text: organizeHandover}
	result, err := session.Submit(ctx, request)
	report["receipt"] = result
	if err != nil {
		report["error"] = err.Error()
		t.Fatal(err)
	}
	current, err := store.LoadRun(wg, result.RunID)
	if err != nil || current.ID() != queuedRun.ID() || current.AuthorityGrantID() != queuedRun.AuthorityGrantID() || len(current.AttemptIDs()) != 1 {
		t.Fatalf("correction replaced work or permissions: %+v %v", current, err)
	}
	history, err := session.History()
	if err != nil || len(history) != 2 || history[1].PendingInput || history[1].UserInput != correction {
		t.Fatalf("correction lost or consumed repeatedly: %+v %v", history, err)
	}
	if _, err := os.Stat(filepath.Join(result.View.Candidate, "obsolete.txt")); !os.IsNotExist(err) {
		t.Fatal("the stale in-flight tool response was executed")
	}
	if notes, err := os.ReadFile(filepath.Join(source, "notes.md")); err != nil || string(notes) != handoverNotes {
		t.Fatal("source notes changed")
	}
	actual, err := os.ReadFile(filepath.Join(source, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	if stale {
		if result.RunStatus != work.RunBlocked || result.Delivery == outcome.Delivered || string(actual) != "old report\n" {
			t.Fatal("independent rejection of the obsolete goal did not prevent application")
		}
	} else {
		wantDelivery := outcome.Delivered
		if candidateOnly {
			wantDelivery = outcome.DeliveryCandidate
			if string(actual) != "old report\n" {
				t.Fatal("a later review-only instruction was ignored: the source project was changed")
			}
			actual, err = os.ReadFile(filepath.Join(result.View.Candidate, "report.md"))
			if err != nil {
				t.Fatal(err)
			}
		}
		if result.RunStatus != work.RunCompleted || result.Delivery != wantDelivery || result.Verification == outcome.Unverified {
			t.Fatalf("latest goal was not applied: %+v", result)
		}
		for _, part := range []string{"# P1", "# P2", "# P3", "Lin", "Mei", "intake failed", "export restored", "dashboard empty", "document fields"} {
			if !strings.Contains(string(actual), part) {
				t.Fatalf("latest report lost %q", part)
			}
		}
		if !candidateOnly {
			assertRunningCorrectionBackup(t, store, wg, og, result)
		}
	}
	report["same_run_authority_attempt"], report["correction_consumed_once"], report["report"] = true, true, string(actual)
	restored, err := app.Compose(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := restored.HandleTurn(ctx, host.TurnRequest{ConversationID: "correction", RequestID: "initial", UserInput: organizeHandover, Workspace: source, Authority: selection})
	if err != nil || replay.DeliveryID != result.DeliveryID || replay.RunStatus != result.RunStatus {
		t.Fatalf("restored work lost the corrected outcome: %+v %v", replay, err)
	}
	report["restored_receipt"] = replay
	if candidateOnly {
		applied, err := restored.ApplyDelivery(ctx, "correction", result.RunID, result.DeliveryID)
		if err != nil || applied.Delivery != outcome.Delivered {
			t.Fatalf("explicit application after review unavailable: %+v %v", applied, err)
		}
		assertRunningCorrectionBackup(t, store, wg, og, applied)
		report["explicit_application"] = applied
	}
}

func assertRunningCorrectionBackup(t *testing.T, store *state.Store, wg *work.Governor, og *outcome.Governor, result host.Receipt) {
	t.Helper()
	delivery, err := store.LoadDelivery(og, wg, result.RunID, result.DeliveryID)
	if err != nil || len(delivery.ApplicationItems()) != 1 {
		t.Fatalf("application record unavailable: %v", err)
	}
	backup, err := os.ReadFile(delivery.ApplicationItems()[0].BackupPath)
	if err != nil || string(backup) != "old report\n" {
		t.Fatal("original backup lost")
	}
}
