package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

func TestRealTaskRevisionAfterRestart(t *testing.T) {
	if os.Getenv("AIP_REVISION_LIVE") != "1" {
		t.Skip("opt-in paid goal-revision smoke; initial interruption is injected")
	}
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadForRootReadOnly(repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate("deepseek-v4-flash"); err != nil {
		t.Fatal(err)
	}
	entry, ok := cfg.ResolveModel("deepseek-v4-flash")
	if !ok {
		t.Fatal("configured model unavailable")
	}
	bounded := *entry
	bounded.MaxOutputTokens = 8192
	output := os.Getenv("AIP_REVISION_RECEIPTS")
	if output == "" {
		output = t.TempDir()
	}
	output, err = filepath.Abs(output)
	if err != nil {
		t.Fatal(err)
	}
	for repeat := 1; repeat <= 2; repeat++ {
		for _, tc := range []struct{ name, initial, correction string }{
			{"en", "Enable export in config/app.json and set its directory to output. Preserve unrelated settings. Work offline; implement and verify the change.", "Actually, I changed my mind: leave export disabled and set its directory to archive instead. Keep the other settings as they were. This replaces what I asked for earlier."},
			{"zh", "请启用 config/app.json 中的导出功能，把导出目录设为 output。其他配置不要改，全程离线，完成后验证。", "我改主意了，先别启用导出，保持关闭，目录改成 archive。其他配置保持原样，前面那个要求作废。"},
		} {
			t.Run(fmt.Sprintf("%s-%d", tc.name, repeat), func(t *testing.T) {
				root := filepath.Join(output, fmt.Sprintf("%s-%d", tc.name, repeat))
				if err := os.MkdirAll(root, 0o700); err != nil {
					t.Fatal(err)
				}
				source := filepath.Join(root, "source")
				if err := os.CopyFS(source, os.DirFS("testdata/app-config/source")); err != nil {
					t.Fatal(err)
				}
				before, err := treeHash(source)
				if err != nil {
					t.Fatal(err)
				}
				originalBytes, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
				if err != nil {
					t.Fatal(err)
				}
				measured, err := newSmokeModel(cfg, &bounded)
				if err != nil {
					t.Fatal(err)
				}
				report := map[string]any{"model": entry.Model, "initial_prompt": tc.initial, "correction_prompt": tc.correction,
					"product_profile": os.Getenv("AIP_LIVE_PRODUCT_PROFILE") == "1", "max_output_tokens_per_response": measured.maxOutputTokens,
					"fault_injection": "first execution provider returns simulated connection loss; interaction and subsequent execution/verification use the real provider",
					"criteria":        "clear initial work and explicit correction without routine confirmation; same Run/Authority after restart; revision 2; two Attempts; old contract retained; new-goal JSON oracle; independent verification; automatic application with original backup; replay without execution or reapplication"}
				var receipts []host.Receipt
				observed := &observedSmokeHarness{}
				started := time.Now()
				defer func() {
					calls, usage, _ := measured.snapshot()
					price := config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"]
					report["passed"], report["receipts"], report["calls"], report["usage"] = !t.Failed(), receipts, calls, usage
					report["verification_errors"] = observed.errors
					report["requests"], report["returned_tools"] = measured.requestMeasurements(), measured.publicToolCalls()
					report["estimated_cost_cny"], report["price_source"] = price.Cost(&usage), "local configuration estimate, not provider invoice"
					report["duration_ms"] = time.Since(started).Milliseconds()
					data, err := json.MarshalIndent(report, "", "  ")
					if err != nil {
						t.Error(err)
						return
					}
					if err := os.WriteFile(filepath.Join(root, "receipt.json"), []byte(sanitizeSmokeText(string(data), entry.APIKey())), 0o600); err != nil {
						t.Error(err)
					}
					t.Logf("receipt=%s calls=%d estimated_CNY=%.8f", root, calls, price.Cost(&usage))
				}()
				ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
				defer cancel()
				inspection, err := outcome.NewInspectionHarnessWithWorkspace(measured, filepath.Join(root, "state", "verification"))
				if err != nil {
					t.Fatal(err)
				}
				observed.Harness = inspection
				harness := &revisionHarness{Harness: observed}
				compose := func(worker provider.Provider) *host.TurnHost {
					h, err := app.Compose(ctx, app.Options{InteractionProvider: measured, ExecutionProvider: worker, Harness: harness,
						StateRoot: filepath.Join(root, "state"), CandidateRoot: filepath.Join(root, "candidates")})
					if err != nil {
						t.Fatal(err)
					}
					return h
				}
				selection := authority.Selection{Profile: authority.Auto}
				send := func(h *host.TurnHost, request host.TurnRequest) host.Receipt {
					request.ConversationID, request.Workspace, request.Authority = tc.name, source, selection
					r, err := h.HandleTurn(ctx, request)
					receipts = append(receipts, r)
					if err != nil {
						report["error"] = err.Error()
						t.Fatal(sanitizeSmokeText(err.Error(), entry.APIKey()))
					}
					return r
				}
				h := compose(testutil.NewMock("injected-execution-interruption", testutil.ErrorTurn(errors.New("simulated connection loss"))))
				first := send(h, host.TurnRequest{RequestID: "initial", UserInput: tc.initial})
				if first.Disposition != interaction.Run || first.RunID == "" || first.RunStatus != work.RunBlocked {
					t.Fatalf("initial Run did not reach the injected interruption: %+v", first)
				}
				if after, err := treeHash(source); err != nil || after != before {
					t.Fatalf("interrupted initial work changed the source: %v", err)
				}
				store := state.NewStore(filepath.Join(root, "state"))
				wg, _, og := persistentGovernors(t, ctx, store)
				original, err := store.LoadRun(wg, first.RunID)
				if err != nil {
					t.Fatal(err)
				}
				old, err := store.LoadCurrentTaskContract(wg, first.RunID)
				if err != nil {
					t.Fatal(err)
				}
				h = compose(measured)
				correction := host.TurnRequest{RequestID: "correction", UserInput: tc.correction}
				final := send(h, correction)
				if final.Disposition != interaction.Run || final.RunID != first.RunID || final.RunStatus != work.RunCompleted || final.View == nil || (final.View.Verification != outcome.Verified && final.View.Verification != outcome.PartiallyVerified) {
					t.Fatalf("revised work not independently verified: %+v", final)
				}
				current, err := store.LoadRun(wg, first.RunID)
				if err != nil || current.AuthorityGrantID() != original.AuthorityGrantID() || len(current.AttemptIDs()) != 2 {
					t.Fatalf("lost Run/Authority/Attempt continuity: %v", err)
				}
				revised, err := store.LoadCurrentTaskContract(wg, first.RunID)
				if err != nil || revised.Revision() != 2 || len(harness.goals) == 0 || harness.goals[len(harness.goals)-1] != revised.Draft().Goal {
					t.Fatalf("verification used the wrong goal: %v", err)
				}
				retained, err := store.LoadTaskContract(wg, first.RunID, 1)
				if err != nil || !reflect.DeepEqual(retained.Draft(), old.Draft()) {
					t.Fatalf("historical goal was overwritten: %v", err)
				}
				report["old_contract"], report["revised_contract"], report["verification_goals"] = old.Draft(), revised.Draft(), harness.goals
				data, err := os.ReadFile(filepath.Join(final.View.Candidate, "config", "app.json"))
				var got, want any
				if err != nil || json.Unmarshal(data, &got) != nil {
					t.Fatalf("candidate JSON unavailable: %v", err)
				}
				_ = json.Unmarshal([]byte(`{"name":"sample","export":{"enabled":false,"directory":"archive"},"retention_days":14}`), &want)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("independent new-goal oracle failed: %s", data)
				}
				if final.Delivery != outcome.Delivered {
					t.Fatalf("automatic correction still requires manual application: %+v", final)
				}
				appliedHash, err := treeHash(source)
				candidateHash, candidateErr := treeHash(final.View.Candidate)
				if err != nil || candidateErr != nil || appliedHash != candidateHash {
					t.Fatalf("applied tree differs from corrected candidate: %v %v", err, candidateErr)
				}
				delivery, err := store.LoadDelivery(og, wg, final.RunID, final.DeliveryID)
				if err != nil || len(delivery.ApplicationItems()) != 1 {
					t.Fatalf("delivery application missing: %v", err)
				}
				backup, err := os.ReadFile(delivery.ApplicationItems()[0].BackupPath)
				if err != nil || string(backup) != string(originalBytes) {
					t.Fatalf("automatic correction lost the original backup: %v", err)
				}
				report["automatically_applied"], report["original_backup_byte_identical"], report["source_matches_candidate"] = true, true, true
				calls, _, _ := measured.snapshot()
				replay := send(compose(measured), correction)
				afterCalls, _, _ := measured.snapshot()
				if replay.TurnID != final.TurnID || replay.DeliveryID != final.DeliveryID || replay.Delivery != outcome.Delivered || afterCalls != calls {
					t.Fatal("correction replay executed again")
				}
				after, err := treeHash(source)
				if err != nil || appliedHash != after {
					t.Fatalf("replay changed the applied project: %v", err)
				}
				report["replay_without_model_calls"], report["applied_source_unchanged_on_replay"], report["candidate_json"] = true, true, got
			})
		}
	}
}

// This is a separate recovery experiment; it never rewrites the failed receipt.
func TestRealVerificationResumeFromReceipt(t *testing.T) {
	path := os.Getenv("AIP_VERIFICATION_RESUME_RECEIPT")
	if path == "" {
		t.Skip("opt-in paid verification of a saved experimental candidate")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct{ Receipts []host.Receipt }
	if err := json.Unmarshal(data, &saved); err != nil || len(saved.Receipts) == 0 {
		t.Fatalf("read prior receipts: %v", err)
	}
	prior := saved.Receipts[len(saved.Receipts)-1]
	if prior.RunStatus != work.RunBlocked || prior.Verification != outcome.Unverified || prior.View == nil || prior.Delivery != outcome.DeliveryCandidate {
		t.Fatal("expected a blocked, unverified candidate")
	}
	root := filepath.Dir(path)
	stateRoot := filepath.Join(root, "state")
	if configured := strings.TrimSpace(os.Getenv("AIP_VERIFICATION_RESUME_STATE_ROOT")); configured != "" {
		stateRoot = configured
	}
	candidateRoot := filepath.Join(root, "candidates")
	if configured := strings.TrimSpace(os.Getenv("AIP_VERIFICATION_RESUME_CANDIDATE_ROOT")); configured != "" {
		candidateRoot = configured
	}
	expectedSourceRoot := strings.TrimSpace(os.Getenv("AIP_VERIFICATION_RESUME_SOURCE_ROOT"))
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	store := state.NewStore(stateRoot)
	wg, _, _ := persistentGovernors(t, ctx, store)
	before, err := store.LoadRun(wg, prior.RunID)
	if err != nil || before.Status() != work.RunBlocked || before.ContractRevisionID() != prior.ContractRevisionID {
		t.Fatalf("saved receipt is not current: %v", err)
	}
	sourceInfo, sourceErr := os.Stat(before.SourceWorkspace())
	if sourceErr != nil {
		t.Fatal("resume source is unavailable")
	}
	if expectedSourceRoot != "" {
		expectedInfo, expectedErr := os.Stat(expectedSourceRoot)
		if expectedErr != nil || !os.SameFile(sourceInfo, expectedInfo) {
			t.Fatal("resume only the explicitly named isolated experiment source")
		}
	}
	attempt, err := store.LoadAttempt(wg, prior.RunID, len(before.AttemptIDs()))
	if err != nil || attempt.Status() != work.AttemptSucceeded || attempt.ID() != prior.AttemptID {
		t.Fatalf("expected succeeded implementation awaiting verification: %v", err)
	}
	sourceHash, err := treeHash(before.SourceWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	candidateHash, err := treeHash(prior.View.Candidate)
	if err != nil {
		t.Fatal(err)
	}
	requestID := "verification-resume-" + time.Now().UTC().Format("20060102T150405")
	if err := os.CopyFS(filepath.Join(root, requestID+"-state-backup"), os.DirFS(stateRoot)); err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadForRootReadOnly(repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate("deepseek-v4-flash"); err != nil {
		t.Fatal(err)
	}
	entry, ok := cfg.ResolveModel("deepseek-v4-flash")
	if !ok {
		t.Fatal("configured model unavailable")
	}
	bounded := *entry
	bounded.MaxOutputTokens = 8192
	backend, err := newConfiguredProvider(&bounded)
	if err != nil {
		t.Fatal(sanitizeSmokeText(err.Error(), entry.APIKey()))
	}
	measured := &feedbackLiveProvider{measuredProvider: &measuredProvider{Provider: backend}, callLimit: 3, tokenLimit: 20000}
	inspection, err := outcome.NewInspectionHarnessWithWorkspace(measured, filepath.Join(stateRoot, "verification"))
	if err != nil {
		t.Fatal(err)
	}
	harness := &observedSmokeHarness{Harness: inspection}
	unused := testutil.NewMock("interaction-and-execution-must-not-run")
	report := map[string]any{"prior_receipt": path, "model": entry.Model, "request_id": requestID}
	defer func() {
		calls, usage, _ := measured.snapshot()
		cost := config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"].Cost(&usage)
		report["passed"], report["calls"], report["usage"], report["estimated_cost_cny"] = !t.Failed(), calls, usage, cost
		report["requests"], report["returned_tools"] = measured.requestMeasurements(), measured.publicToolCalls()
		report["non_verifier_requests"], report["verification_errors"] = len(unused.Requests()), harness.errors
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err == nil {
			err = os.WriteFile(filepath.Join(root, requestID+".json"), []byte(sanitizeSmokeText(string(encoded), entry.APIKey())), 0o600)
		}
		if err != nil {
			t.Error(err)
		}
		t.Logf("receipt=%s calls=%d estimated_CNY=%.8f", filepath.Join(root, requestID+".json"), calls, cost)
	}()
	compose := func() *host.TurnHost {
		h, err := app.Compose(ctx, app.Options{InteractionProvider: unused, ExecutionProvider: unused, Harness: harness,
			StateRoot: stateRoot, CandidateRoot: candidateRoot})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	request := host.TurnRequest{ConversationID: prior.ConversationID, RequestID: requestID, ContinueRunID: prior.RunID}
	final, err := compose().HandleTurn(ctx, request)
	report["receipt"] = final
	if err != nil {
		report["error"] = err.Error()
		t.Fatal(sanitizeSmokeText(err.Error(), entry.APIKey()))
	}
	after, err := store.LoadRun(wg, prior.RunID)
	if err != nil || !reflect.DeepEqual(before.AttemptIDs(), after.AttemptIDs()) || before.AuthorityGrantID() != after.AuthorityGrantID() || before.ContractRevisionID() != after.ContractRevisionID() || final.RunID != prior.RunID || final.ContractRevisionID != before.ContractRevisionID() || after.Status() != final.RunStatus || final.AttemptID != prior.AttemptID || len(unused.Requests()) != 0 {
		t.Fatalf("verification retry changed work ownership or reran implementation: %v", err)
	}
	if final.Delivery == outcome.Delivered {
		if got, err := treeHash(before.SourceWorkspace()); err != nil || got != candidateHash {
			t.Fatalf("automatic delivery did not apply the preserved candidate: %v", err)
		}
	} else if got, err := treeHash(before.SourceWorkspace()); err != nil || got != sourceHash {
		t.Fatalf("verification changed the source before delivery: %v", err)
	}
	if got, err := treeHash(prior.View.Candidate); err != nil || got != candidateHash {
		t.Fatalf("verification changed the candidate: %v", err)
	}
	report["candidate_integrity_preserved"] = true
	if final.RunStatus != work.RunCompleted || (final.Verification != outcome.Verified && final.Verification != outcome.PartiallyVerified) {
		t.Fatalf("verification recovery incomplete: status=%s verification=%s", final.RunStatus, final.Verification)
	}
	calls, _, _ := measured.snapshot()
	replayed, err := compose().HandleTurn(ctx, request)
	afterCalls, _, _ := measured.snapshot()
	if err != nil || replayed.TurnID != final.TurnID || calls != afterCalls || len(unused.Requests()) != 0 {
		t.Fatalf("replay repeated verification or work: %v", err)
	}
	if got, err := treeHash(before.SourceWorkspace()); err != nil || got != candidateHash {
		t.Fatalf("replay changed the delivered source: %v", err)
	}
	if got, err := treeHash(prior.View.Candidate); err != nil || got != candidateHash {
		t.Fatalf("replay changed the candidate: %v", err)
	}
	applied, err := compose().ApplyDelivery(ctx, final.ConversationID, final.RunID, final.DeliveryID)
	report["application_receipt"] = applied
	if err != nil || applied.Delivery != outcome.Delivered || applied.Verification != final.Verification || applied.AttemptID != prior.AttemptID {
		t.Fatalf("verification recovery delivery failed: %+v, %v", applied, err)
	}
	if got, err := treeHash(before.SourceWorkspace()); err != nil || got != candidateHash {
		t.Fatalf("applied project differs from the preserved candidate: %v", err)
	}
	restored, err := compose().InspectRun(final.ConversationID, final.RunID)
	postCalls, _, _ := measured.snapshot()
	if err != nil || restored.Delivery != outcome.Delivered || restored.DeliveryID != final.DeliveryID || postCalls != calls || len(unused.Requests()) != 0 {
		t.Fatalf("delivery restoration reran work or lost the result: %+v, %v", restored, err)
	}
	report["delivery_state_restored_without_model_calls"] = true
	unchanged, err := os.ReadFile(path)
	if err != nil || string(unchanged) != string(data) {
		t.Fatal("original failed receipt was changed")
	}
}
