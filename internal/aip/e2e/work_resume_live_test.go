package e2e_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"reasonix/internal/aip/app"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
)

func TestRealWorkResumeFromReceipt(t *testing.T) {
	path := os.Getenv("AIP_WORK_RESUME_RECEIPT")
	if path == "" {
		t.Skip("opt-in continuation of a generated paid-test workspace")
	}
	oracle := os.Getenv("AIP_WORK_RESUME_ORACLE")
	if oracle != "" && oracle != "app-config" && oracle != "shared-normalization" {
		t.Fatal("unknown test oracle")
	}
	var expectedConfig any
	if oracle != "shared-normalization" {
		expected := []byte(correctConfig)
		if file := os.Getenv("AIP_WORK_RESUME_EXPECTED_CONFIG_FILE"); file != "" {
			var err error
			expected, err = os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := json.Unmarshal(expected, &expectedConfig); err != nil {
			t.Fatalf("invalid independent configuration oracle: %v", err)
		}
	}
	root := filepath.Dir(path)
	if err := validateSmokeOutput(root); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var prior struct{ Receipts []host.Receipt }
	if err := json.Unmarshal(data, &prior); err != nil || len(prior.Receipts) == 0 {
		t.Fatal("missing original receipt")
	}
	original := prior.Receipts[len(prior.Receipts)-1]
	if original.RunStatus != work.RunBlocked {
		t.Fatal("continuation requires an existing blocked Run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	store := state.NewStore(filepath.Join(root, "state"))
	wg, _, _ := persistentGovernors(t, ctx, store)
	before, err := store.LoadRun(wg, original.RunID)
	if err != nil {
		t.Fatal(err)
	}
	sourceHash, err := treeHash(before.SourceWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	requestID := "work-resume-" + time.Now().UTC().Format("20060102T150405")
	if err := os.CopyFS(filepath.Join(root, requestID+"-state-backup"), os.DirFS(filepath.Join(root, "state"))); err != nil {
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
	entry, ok := cfg.ResolveModel("deepseek-v4-flash")
	if !ok {
		t.Fatal("configured model unavailable")
	}
	bounded := *entry
	bounded.MaxOutputTokens = 8192
	measured, err := newSmokeModel(cfg, &bounded)
	if err != nil {
		t.Fatal(sanitizeSmokeText(err.Error(), entry.APIKey()))
	}
	inspection, err := outcome.NewInspectionHarnessWithWorkspace(measured, filepath.Join(root, "state", "verification"))
	if err != nil {
		t.Fatal(err)
	}
	harness := &observedSmokeHarness{Harness: inspection}
	digest := sha256.Sum256(data)
	report := map[string]any{"original_receipt": path, "original_receipt_sha256": hex.EncodeToString(digest[:]), "request_id": requestID, "model": entry.Model}
	defer func() {
		calls, usage, _ := measured.snapshot()
		report["passed"], report["calls"], report["usage"] = !t.Failed(), calls, usage
		report["estimated_cost_cny"] = config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"].Cost(&usage)
		report["verification_errors"], report["requests"] = harness.errors, measured.requestMeasurements()
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err == nil {
			err = os.WriteFile(filepath.Join(root, requestID+".json"), []byte(sanitizeSmokeText(string(encoded), entry.APIKey())), 0600)
		}
		if err != nil {
			t.Error(err)
		}
	}()
	options := app.Options{InteractionProvider: measured, ExecutionProvider: measured, Harness: harness, StateRoot: filepath.Join(root, "state"), CandidateRoot: filepath.Join(root, "candidates")}
	h, err := app.Compose(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	request := host.TurnRequest{ConversationID: original.ConversationID, RequestID: requestID, ContinueRunID: original.RunID}
	final, err := h.HandleTurn(ctx, request)
	report["receipt"] = final
	if err != nil {
		t.Fatal(sanitizeSmokeText(err.Error(), entry.APIKey()))
	}
	after, err := store.LoadRun(wg, original.RunID)
	if err != nil || after.AuthorityGrantID() != before.AuthorityGrantID() || after.ContractRevisionID() != before.ContractRevisionID() || final.RunID != original.RunID {
		t.Fatal("continuation changed the task identity or permissions")
	}
	if final.RunStatus != work.RunCompleted || final.Verification == outcome.Unverified || final.View == nil {
		t.Fatalf("continuation incomplete: status=%s verification=%s", final.RunStatus, final.Verification)
	}
	if final.Delivery == outcome.DeliveryCandidate {
		if hash, err := treeHash(before.SourceWorkspace()); err != nil || hash != sourceHash {
			t.Fatal("candidate-only continuation changed the source")
		}
	} else if final.Delivery == outcome.Delivered {
		source, sourceErr := treeHash(before.SourceWorkspace())
		candidate, candidateErr := treeHash(final.View.Candidate)
		if sourceErr != nil || candidateErr != nil || source != candidate {
			t.Fatal("automatic continuation delivery differs from its candidate")
		}
		report["automatically_applied"] = true
	} else {
		t.Fatalf("continuation has no deliverable result: %s", final.Delivery)
	}
	if oracle == "shared-normalization" {
		result, oracleErr := checkArchitecture(ctx, final.View.Candidate)
		report["independent_oracle"] = result
		if oracleErr != nil {
			t.Fatalf("shared-rule oracle failed: %v, %s", oracleErr, result)
		}
	} else {
		actual, err := os.ReadFile(filepath.Join(final.View.Candidate, "config", "app.json"))
		var got any
		if err != nil || json.Unmarshal(actual, &got) != nil || !reflect.DeepEqual(got, expectedConfig) {
			t.Fatal("candidate does not match the independent configuration oracle")
		}
	}
	calls, _, _ := measured.snapshot()
	h, err = app.Compose(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := h.HandleTurn(ctx, request)
	postCalls, _, _ := measured.snapshot()
	if err != nil || replayed.TurnID != final.TurnID || postCalls != calls {
		t.Fatal("restart replay repeated work")
	}
	report["replay_without_model_calls"] = true
	applied, err := h.ApplyDelivery(ctx, final.ConversationID, final.RunID, final.DeliveryID)
	report["application_receipt"] = applied
	if err != nil || applied.Delivery != outcome.Delivered || applied.Verification != final.Verification {
		t.Fatalf("delivery failed: %+v, %v", applied, err)
	}
	if actual, err := treeHash(before.SourceWorkspace()); err != nil {
		t.Fatal(err)
	} else if candidate, err := treeHash(final.View.Candidate); err != nil || actual != candidate {
		t.Fatal("applied source differs from the candidate")
	}
	if unchanged, err := os.ReadFile(path); err != nil || string(unchanged) != string(data) {
		t.Fatal("original failed receipt was rewritten")
	}
	report["original_receipt_unchanged"] = true
}
