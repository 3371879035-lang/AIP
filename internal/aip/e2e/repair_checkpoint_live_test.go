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
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

// Only the independent diagnosis uses a paid model; worker failures are injected.
func TestRealRepairCheckpoint(t *testing.T) {
	if os.Getenv("AIP_REPAIR_LIVE") != "1" {
		t.Skip("opt-in paid diagnosis with scripted worker and deterministic verification")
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
	bounded.MaxOutputTokens = 4096
	output := os.Getenv("AIP_REPAIR_RECEIPTS")
	if output == "" {
		t.Fatal("AIP_REPAIR_RECEIPTS is required to preserve paid evidence")
	}
	output, err = filepath.Abs(output)
	if err != nil {
		t.Fatal(err)
	}
	for repeat := 1; repeat <= 2; repeat++ {
		t.Run(fmt.Sprint(repeat), func(t *testing.T) {
			root := filepath.Join(output, fmt.Sprint(repeat))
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
			report := map[string]any{
				"model":                          entry.Model,
				"product_profile":                os.Getenv("AIP_LIVE_PRODUCT_PROFILE") == "1",
				"max_output_tokens_per_response": measured.maxOutputTokens,
				"experiment":                     "hybrid: real diagnosis; scripted worker; real file operations; deterministic Harness",
				"injected_failure":               "two destructive config edits followed by absent-file probes; the diffs independently justify repairing the config, not the missing probe",
				"artifact_limit":                 "raw experimental evidence only; ephemeral signing keys and temporary original source do not support later authenticated restoration",
			}
			started := time.Now()
			defer func() {
				calls, usage, _ := measured.snapshot()
				price := config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"]
				report["passed"], report["calls"], report["usage"] = !t.Failed(), calls, usage
				report["estimated_cost_cny"] = price.Cost(&usage)
				report["price_source"] = "local configuration estimate, not provider invoice"
				report["duration_ms"], report["diagnosis_requests"] = time.Since(started).Milliseconds(), observed.requests
				report["provider_error"] = observed.failure
				data, err := json.MarshalIndent(report, "", "  ")
				if err != nil {
					t.Error(err)
					return
				}
				if err := os.WriteFile(filepath.Join(root, "receipt.json"), []byte(sanitizeSmokeText(string(data), entry.APIKey())), 0600); err != nil {
					t.Error(err)
				}
				t.Logf("receipt=%s calls=%d estimated_CNY=%.8f", root, calls, price.Cost(&usage))
			}()
			stateRoot := filepath.Join(root, "state")
			if err := os.Mkdir(stateRoot, 0700); err != nil {
				t.Fatal(err)
			}
			store := state.NewStore(stateRoot)
			h, source, _, wg, og, worker, _ := newRepairHost(t, repairCheckpointTurns(), nil, func(d *host.Dependencies) {
				d.Diagnoser, d.Store, d.CandidateRoot = diagnoser, store, filepath.Join(root, "candidates")
			})
			observed.before = func() {
				report["worker_requests_at_diagnosis"] = len(worker.Requests())
				if len(worker.Requests()) != 4 {
					t.Error("diagnosis did not precede fresh worker continuation")
				}
			}
			before, err := treeHash(source)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.CopyFS(filepath.Join(root, "source"), os.DirFS(source)); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			receipt, runErr := h.HandleTurn(ctx, host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)})
			report["receipt"], report["worker_requests"] = receipt, len(worker.Requests())
			if runErr != nil {
				report["error"] = runErr.Error()
				t.Fatal(runErr)
			}
			evidence, err := store.LoadAttemptEvidence(og, wg, receipt.RunID, 1)
			if err != nil {
				t.Fatal(err)
			}
			report["evidence"] = evidence
			if len(observed.requests) != 1 {
				t.Fatalf("diagnosis calls=%d", len(observed.requests))
			}
			messages := observed.requests[0].Messages
			if len(messages) != 2 {
				t.Fatalf("diagnosis context messages=%d", len(messages))
			}
			input := messages[1].Content
			if !strings.Contains(input, "first broken version") || !strings.Contains(input, "second broken version") || strings.Contains(input, "definitely right") {
				t.Fatal("diagnosis input omitted changes or inherited worker self-justification")
			}
			var finding *outcome.RepairDiagnosis
			for _, record := range evidence {
				if d, ok := record.RepairDiagnosis(); ok {
					finding = &d
				}
				if fact, ok := record.ExecutionFact(); ok && fact.FileChange != nil && strings.HasSuffix(fact.FileChange.Path, "blind-patch.txt") {
					t.Fatal("queued blind patch was executed")
				}
			}
			after, err := treeHash(source)
			if err != nil {
				t.Fatal(err)
			}
			if before != after {
				t.Error("candidate work changed source")
			}
			report["source_unchanged"] = before == after
			if finding == nil {
				if receipt.RunStatus != work.RunBlocked || len(worker.Requests()) != 4 {
					t.Error("missing diagnosis allowed worker continuation")
				}
				t.Fatal("diagnosis not persisted")
			}
			report["diagnosis"] = finding
			if finding.Scope != outcome.RepairLocal && finding.Scope != outcome.RepairUnknown {
				t.Errorf("diagnosis overlooked independently broken configuration: %s", finding.Scope)
			}
			if finding.Metrics.SameFailureCount != 2 || len(finding.AttemptIDs) != 1 {
				t.Error("diagnosis lost failure/Attempt identity")
			}
			if receipt.RunStatus != work.RunCompleted || receipt.AttemptID != "attempt-0001" || len(worker.Requests()) != 6 {
				t.Fatalf("diagnosed continuation did not finish same Attempt: %+v", receipt)
			}
			if !requestContains(worker.Requests()[4], finding.NextStep) {
				t.Error("diagnosis not delivered to worker")
			}
		})
	}
}

func TestRealRepairHistory(t *testing.T) {
	if os.Getenv("AIP_REPAIR_HISTORY_LIVE") != "1" {
		t.Skip("opt-in real diagnosis with controlled historical failures, not autonomous repair evaluation")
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
	output := os.Getenv("AIP_REPAIR_HISTORY_RECEIPTS")
	if output == "" {
		t.Fatal("AIP_REPAIR_HISTORY_RECEIPTS is required")
	}
	if err := os.Mkdir(output, 0700); err != nil {
		t.Fatal(err)
	}
	measured, err := newSmokeModel(cfg, entry)
	if err != nil {
		t.Fatal(err)
	}
	observed := &checkpointDiagnosisProvider{boundedSmokeProvider: measured}
	diagnoser, err := diagnosis.NewProviderDiagnoser(observed)
	if err != nil {
		t.Fatal(err)
	}
	report := map[string]any{
		"model": entry.Model, "product_profile": os.Getenv("AIP_LIVE_PRODUCT_PROFILE") == "1",
		"max_output_tokens_per_response": measured.maxOutputTokens,
		"experiment":                     "real independent diagnoses; scripted worker with three bad edits; real file operations and deterministic Harness",
		"claim_limit":                    "validates history transport and continued execution, not improved repair rate or autonomous learning",
	}
	started := time.Now()
	defer func() {
		calls, usage, _ := measured.snapshot()
		report["passed"], report["calls"], report["usage"] = !t.Failed(), calls, usage
		report["estimated_cost_cny"] = config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"].Cost(&usage)
		report["price_source"] = "local configuration estimate, not provider invoice"
		report["duration_ms"], report["diagnosis_requests"] = time.Since(started).Milliseconds(), observed.requests
		report["provider_error"] = observed.failure
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Error(err)
			return
		}
		if err := os.WriteFile(filepath.Join(output, "receipt.json"), []byte(sanitizeSmokeText(string(data), entry.APIKey())), 0600); err != nil {
			t.Error(err)
		}
		t.Logf("receipt=%s calls=%d estimated_CNY=%v", output, calls, report["estimated_cost_cny"])
	}()
	turns := repairCheckpointTurns()
	extended := append([]testutil.Turn(nil), turns[:4]...)
	extended = append(extended,
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "third-bad-edit", Name: "write_file", Arguments: "{\"path\":\"config/app.json\",\"content\":\"third broken version\"}"}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "third-check", Name: "read_file", Arguments: "{\"path\":\"missing-check\"}"}}},
	)
	extended = append(extended, turns[4:]...)
	h, source, store, wg, og, worker, _ := newRepairHost(t, extended, nil, func(d *host.Dependencies) { d.Diagnoser = diagnoser })
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	receipt, runErr := h.HandleTurn(ctx, host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)})
	report["receipt"], report["worker_calls"] = receipt, worker.CallCount()
	if runErr != nil {
		report["error"] = runErr.Error()
		t.Fatal(runErr)
	}
	evidence, err := store.LoadAttemptEvidence(og, wg, receipt.RunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	report["evidence"] = evidence
	if len(observed.requests) != 2 {
		t.Fatalf("diagnosis calls=%d, want two", len(observed.requests))
	}
	input := observed.requests[1].Messages[1].Content
	var payload struct {
		History struct {
			Reviews []struct{ ID, Hypothesis string }
		}
	}
	if err := json.Unmarshal([]byte(input), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.History.Reviews) != 1 {
		t.Fatal("real diagnosis lost the previous review")
	}
	var previous *outcome.RepairDiagnosis
	for _, record := range evidence {
		if d, ok := record.RepairDiagnosis(); ok && record.ID() == payload.History.Reviews[0].ID && d.Explanation == payload.History.Reviews[0].Hypothesis {
			previous = &d
		}
	}
	if previous == nil || !strings.Contains(input, "history") || !strings.Contains(input, "third broken version") || strings.Contains(input, "definitely right") {
		t.Fatal("real diagnosis did not receive isolated history and subsequent results")
	}
	if receipt.RunStatus != work.RunCompleted || receipt.AttemptID != "attempt-0001" || worker.CallCount() != 8 {
		t.Fatalf("history changed work continuity: %+v worker=%d", receipt, worker.CallCount())
	}
}

type checkpointDiagnosisProvider struct {
	*boundedSmokeProvider
	requests []provider.Request
	before   func()
	failure  string
}

func (p *checkpointDiagnosisProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	if p.before != nil {
		p.before()
	}
	p.requests = append(p.requests, request)
	stream, err := p.boundedSmokeProvider.Stream(ctx, request)
	if err != nil {
		p.failure = err.Error()
	}
	return stream, err
}
