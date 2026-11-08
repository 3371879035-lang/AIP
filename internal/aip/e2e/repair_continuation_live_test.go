package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

// The initial failures are controlled, not model-generated. All later worker
// decisions, diagnosis and independent inspection use the real provider.
type repairContinuationProvider struct {
	*boundedSmokeProvider
	initial  *testutil.MockProvider
	requests []provider.Request
}

func (p *repairContinuationProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	p.requests = append(p.requests, request)
	if len(p.initial.Requests()) < 4 {
		return p.initial.Stream(ctx, request)
	}
	return p.boundedSmokeProvider.Stream(ctx, request)
}

func TestRealRepairContinuation(t *testing.T) {
	if os.Getenv("AIP_REPAIR_CONTINUATION_LIVE") != "1" {
		t.Skip("opt-in controlled failures followed by real repair, diagnosis and inspection")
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
	price := config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"]
	output := os.Getenv("AIP_REPAIR_CONTINUATION_RECEIPTS")
	if output == "" {
		t.Fatal("AIP_REPAIR_CONTINUATION_RECEIPTS is required")
	}
	output, err = filepath.Abs(output)
	if err != nil {
		t.Fatal(err)
	}
	for repeat := 1; repeat <= 2; repeat++ {
		t.Run(fmt.Sprint(repeat), func(t *testing.T) {
			root := filepath.Join(output, fmt.Sprint(repeat))
			if err := os.MkdirAll(output, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			measured, err := newSmokeModel(cfg, &bounded)
			if err != nil {
				t.Fatal(err)
			}
			observed := &checkpointDiagnosisProvider{boundedSmokeProvider: measured}
			diagnoser, err := diagnosis.NewProviderDiagnoser(observed)
			if err != nil {
				t.Fatal(err)
			}
			seed := repairCheckpointTurns()[:4]
			seed[3].ToolCalls[0].Arguments = `{"path":"another-missing-check"}`
			for i := range seed {
				seed[i].Reasoning = "Controlled failure fixture, not model-generated reasoning."
			}
			worker := &repairContinuationProvider{boundedSmokeProvider: measured, initial: testutil.NewMock("controlled-failures", seed...)}
			engine, err := execution.NewEngine(worker)
			if err != nil {
				t.Fatal(err)
			}
			inspection, err := outcome.NewInspectionHarnessWithWorkspace(measured, filepath.Join(root, "verification"))
			if err != nil {
				t.Fatal(err)
			}
			harness := &observedSmokeHarness{Harness: inspection}
			var dependencies host.Dependencies
			h, source, store, wg, og, _, _ := newRepairHost(t, nil, nil, func(d *host.Dependencies) {
				d.Engine, d.Diagnoser, d.Harness = engine, diagnoser, harness
				manager, err := outcome.NewApplyManager(root, d.Store)
				if err != nil {
					t.Fatal(err)
				}
				d.ApplyManager = manager
				dependencies = *d
			})
			original, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
			if err != nil {
				t.Fatal(err)
			}
			before, err := treeHash(source)
			if err != nil {
				t.Fatal(err)
			}
			report := map[string]any{
				"experiment": "controlled two failures; real worker continuation, isolated diagnosis and independent inspection",
				"model":      entry.Model, "initial_scripted_worker_requests": 4,
				"product_profile": os.Getenv("AIP_LIVE_PRODUCT_PROFILE") == "1", "max_output_tokens_per_response": measured.maxOutputTokens,
				"natural_failure": false, "interaction": "fixed confirmed task fixture",
				"different_failure_symptoms": true,
				"recovery_limit":             "ephemeral signing keys and source; receipts are analysis evidence, not later authenticated restoration",
			}
			started := time.Now()
			defer func() {
				calls, usage, _ := measured.snapshot()
				report["passed"], report["calls"], report["usage"] = !t.Failed(), calls, usage
				report["estimated_cost_cny"] = price.Cost(&usage)
				report["price_source"] = "repository CNY price table estimate, not invoice"
				report["duration_ms"], report["diagnosis_requests"] = time.Since(started).Milliseconds(), observed.requests
				report["provider_error"], report["verification_errors"] = observed.failure, harness.errors
				report["real_worker_requests"] = len(worker.requests) - len(worker.initial.Requests())
				data, err := json.MarshalIndent(report, "", "  ")
				if err == nil {
					err = os.WriteFile(filepath.Join(root, "receipt.json"), []byte(sanitizeSmokeText(string(data), entry.APIKey())), 0600)
				}
				if err != nil {
					t.Error(err)
				}
				t.Logf("receipt=%s calls=%d estimated_CNY=%.8f", root, calls, price.Cost(&usage))
			}()
			var diagnosisPositions []int
			observed.before = func() {
				diagnosisPositions = append(diagnosisPositions, len(worker.requests))
				report["worker_requests_at_diagnosis"] = diagnosisPositions
			}
			ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
			defer cancel()
			request := host.TurnRequest{ConversationID: "repair-auto", RequestID: "initial", UserInput: realModelPrompt, Workspace: source, Authority: authority.Selection{Profile: authority.Auto}}
			receipt, runErr := h.HandleTurn(ctx, request)
			report["receipt"] = receipt
			after, hashErr := treeHash(source)
			report["source_unchanged"] = hashErr == nil && before == after
			if runErr != nil {
				report["error"] = runErr.Error()
				t.Error("work request failed; see preserved receipt")
			}
			if hashErr != nil {
				t.Error("cannot inspect the source after work")
			}
			evidence, err := store.LoadAttemptEvidence(og, wg, receipt.RunID, 1)
			if err != nil {
				t.Fatal(err)
			}
			report["evidence"] = evidence
			var finding *outcome.RepairDiagnosis
			for _, record := range evidence {
				if d, ok := record.RepairDiagnosis(); ok && finding == nil {
					finding = &d
				}
				if f, ok := record.ExecutionFact(); ok && f.FileChange != nil && strings.HasSuffix(f.FileChange.Path, "blind-patch.txt") {
					t.Error("queued blind write executed before reconsideration")
				}
			}
			if finding == nil || len(observed.requests) == 0 || len(worker.requests) <= 4 || diagnosisPositions[0] != 4 {
				t.Fatal("independent diagnosis and real worker continuation were not both exercised")
			}
			report["diagnosis"] = finding
			input := observed.requests[0].Messages
			if len(input) != 2 || !strings.Contains(input[1].Content, "second broken version") || strings.Contains(input[1].Content, "definitely right") {
				t.Error("diagnosis did not use isolated public facts")
			}
			if !requestContains(worker.requests[4], finding.NextStep) {
				t.Error("real worker did not receive independent findings")
			}
			if receipt.View == nil || receipt.View.Candidate == "" {
				t.Fatal("real repair did not retain a candidate")
			}
			data, err := os.ReadFile(filepath.Join(receipt.View.Candidate, "config", "app.json"))
			var actual, expected any
			if err != nil || json.Unmarshal(data, &actual) != nil || json.Unmarshal([]byte(correctConfig), &expected) != nil {
				t.Fatal("candidate is not valid configuration JSON")
			}
			got, _ := json.Marshal(actual)
			want, _ := json.Marshal(expected)
			report["independent_json_oracle"] = string(got) == string(want)
			if string(got) != string(want) {
				t.Error("candidate violated the independently expected goal or unrelated settings")
			}
			if err := os.WriteFile(filepath.Join(root, "candidate-config.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			if finding.Metrics.SameFailureCount != 1 || receipt.RunStatus != work.RunCompleted || receipt.AttemptID != "attempt-0001" {
				t.Fatal("real repair did not finish the same Attempt")
			}
			candidateHash, err := treeHash(receipt.View.Candidate)
			if err != nil || receipt.Delivery != outcome.Delivered || after != candidateHash {
				t.Fatalf("diagnosed repair did not automatically apply the complete candidate: %v", err)
			}
			applied, err := store.LoadDelivery(og, wg, receipt.RunID, receipt.DeliveryID)
			if err != nil || len(applied.ApplicationItems()) != 1 {
				t.Fatalf("repair delivery record unavailable: %v", err)
			}
			backupPath := applied.ApplicationItems()[0].BackupPath
			backup, err := os.ReadFile(backupPath)
			if err != nil || string(backup) != string(original) {
				t.Fatalf("backup contains an intermediate broken version, not the original: %v", err)
			}
			report["automatically_applied"], report["source_matches_candidate"], report["original_backup_byte_identical"], report["backup_path"] = true, true, true, backupPath
			restarted, err := host.New(dependencies)
			if err != nil {
				t.Fatal(err)
			}
			calls, _, _ := measured.snapshot()
			replay, err := restarted.HandleTurn(ctx, request)
			afterCalls, _, _ := measured.snapshot()
			replayHash, hashErr := treeHash(source)
			if err != nil || hashErr != nil || replay.DeliveryID != receipt.DeliveryID || replay.Delivery != outcome.Delivered || calls != afterCalls || replayHash != after {
				t.Fatalf("replay repeated work, diagnosis or application: %v %v", err, hashErr)
			}
			report["replay_without_model_calls"], report["applied_source_unchanged_on_replay"] = true, true
		})
	}
}
