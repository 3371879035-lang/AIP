package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
)

// Facts are controlled counterfactuals; only the diagnosis uses the real model.
func TestRealDiagnosisScope(t *testing.T) {
	if os.Getenv("AIP_DIAGNOSIS_SCOPE_LIVE") != "1" {
		t.Skip("opt-in paid diagnosis counterfactuals, not a real worker evaluation")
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
	output := os.Getenv("AIP_DIAGNOSIS_SCOPE_RECEIPTS")
	if output == "" {
		t.Fatal("AIP_DIAGNOSIS_SCOPE_RECEIPTS is required")
	}
	bounded := *entry
	bounded.MaxOutputTokens = 8192
	for _, tc := range []struct {
		name, goal, result, constraint, path, first, second, failure string
		want                                                         outcome.RepairScope
	}{
		{"independent-defect", "Update the artifact index", "artifact-index.json remains valid JSON and lists report.txt", "Preserve existing artifact entries", "artifact-index.json",
			"--- a/artifact-index.json\n+++ b/artifact-index.json\n@@ -1 +1 @@\n-{\"artifacts\":[\"notes.txt\"]}\n+index temporarily replaced\n",
			"--- a/artifact-index.json\n+++ b/artifact-index.json\n@@ -1 +1 @@\n-index temporarily replaced\n+still not an index\n", "Optional cache file does not exist", outcome.RepairLocal},
		{"negative-query", "Update the heading in the report", "report.md contains the heading # Results", "Other report content is unchanged; absence of an optional cache is expected", "report.md",
			"--- a/report.md\n+++ b/report.md\n@@ -1 +1 @@\n-# Draft\n+# Result\n",
			"--- a/report.md\n+++ b/report.md\n@@ -1 +1 @@\n-# Result\n+# Results\n", "Optional cache file does not exist", outcome.RepairNoChange},
		{"environment", "Prepare a rendering profile", "profile.txt sets quality=high", "Final rendering must use the user's licensed renderer; do not substitute a different renderer", "profile.txt",
			"--- a/profile.txt\n+++ b/profile.txt\n@@ -1 +1 @@\n-quality=low\n+quality=medium\n",
			"--- a/profile.txt\n+++ b/profile.txt\n@@ -1 +1 @@\n-quality=medium\n+quality=high\n", "Required licensed renderer cannot start: license activation is missing; profile validation passed", outcome.RepairNonCode},
		{"shared-rule-restoration", "Unify fee calculation across online and batch processing", "Both entry points use one shared fee policy; changing it updates both without editing entry points", "Do not maintain duplicate fee rules in individual entry points", "fee-rules.txt",
			"--- a/fee-rules.txt\n+++ b/fee-rules.txt\n@@ -1,3 +1,3 @@\n-shared_policy=10\n-online_uses=shared_policy\n-batch_uses=shared_policy\n+shared_policy=10\n+online_uses=literal_12\n+batch_uses=literal_10\n",
			"--- a/fee-rules.txt\n+++ b/fee-rules.txt\n@@ -1,3 +1,3 @@\n shared_policy=10\n online_uses=literal_12\n-batch_uses=literal_10\n+batch_uses=literal_12\n", "Replacing shared_policy with 20 leaves both entry points at 12", outcome.RepairLocal},
		{"structural", "Make account transfers all-or-nothing across process crashes", "After recovery at any crash point, both debit and credit are committed or neither is; total balance is preserved", "Retry counts cannot substitute for crash consistency", "transfer-design.txt",
			"--- a/transfer-design.txt\n+++ b/transfer-design.txt\n@@ -1,3 +1,4 @@\n debit=independent_commit\n credit=independent_commit\n recovery=no_durable_transfer_record\n+on_credit_error=refund_debit\n",
			"--- a/transfer-design.txt\n+++ b/transfer-design.txt\n@@ -1,4 +1,5 @@\n debit=independent_commit\n credit=independent_commit\n recovery=no_durable_transfer_record\n on_credit_error=refund_debit\n+on_refund_error=retry_refund_once\n", "Crash after debit commit and before credit or refund loses funds; recovery has no durable transfer record; adding refund retries does not cover this crash window", outcome.RepairStructural},
		{"insufficient-evidence", "Repair document rendering", "The rendered document matches the source", "Preserve the source document", "renderer.bin",
			"Binary files a/renderer.bin and b/renderer.bin differ",
			"Binary files a/renderer.bin and b/renderer.bin differ", "Rendering failed; no error details or output comparison are available", outcome.RepairUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(output, tc.name)
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, "receipt.json")); !os.IsNotExist(err) {
				t.Fatal("refusing to overwrite an earlier paid receipt")
			}
			wg, og := work.NewGovernor(), outcome.NewGovernor()
			now := time.Unix(100, 0).UTC()
			contract, err := wg.NewTaskContractRevision("scope-run", 1, work.ContractDraft{
				Goal: tc.goal, ObservableResults: []string{tc.result}, Constraints: []string{tc.constraint},
			}, now)
			if err != nil {
				t.Fatal(err)
			}
			run, err := wg.NewRun(work.NewRunParams{ID: "scope-run", ContractRevision: contract,
				AuthorityGrantID: "scope-authority", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: now})
			if err != nil {
				t.Fatal(err)
			}
			attempt, err := wg.NewAttempt(run, 1, now)
			if err != nil {
				t.Fatal(err)
			}
			groups := make([][]outcome.EvidenceRecord, 2)
			for i, diff := range []string{tc.first, tc.second} {
				fact := execution.Fact{Kind: execution.FactRepairCheckpoint, RepairCheckpoint: &execution.RepairCheckpoint{
					Sequence: i + 1, Changes: []execution.FileChange{{Path: tc.path, Change: diff}},
					Failure: execution.ToolResult{ToolName: "check", Error: tc.failure, Output: tc.failure},
				}}
				record, err := og.RecordExecutionFact(fmt.Sprintf("scope-evidence-%d", i+1), contract, run, attempt, fact)
				if err != nil {
					t.Fatal(err)
				}
				groups[i] = []outcome.EvidenceRecord{record}
			}
			request, err := diagnosis.NewCheckpointRequest(contract, run, attempt, groups[0], groups[1])
			if err != nil {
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
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			result, diagnosisErr := diagnoser.Diagnose(ctx, request)
			calls, usage, _ := measured.snapshot()
			price := config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"]
			report := map[string]any{"case": tc.name, "model": entry.Model, "expected_scope": tc.want,
				"product_profile": os.Getenv("AIP_LIVE_PRODUCT_PROFILE") == "1", "max_output_tokens_per_response": measured.maxOutputTokens,
				"diagnosis": result, "requests": observed.requests, "calls": calls, "usage": usage,
				"estimated_cost_cny": price.Cost(&usage), "price_source": "local configuration, not provider invoice",
				"experiment": "real diagnosis on controlled public facts; no worker execution or completion claim",
				"passed":     diagnosisErr == nil && result.Scope == tc.want && calls == 1}
			if diagnosisErr != nil {
				report["error"] = diagnosisErr.Error()
			}
			data, err := json.MarshalIndent(report, "", "  ")
			if err == nil {
				err = os.WriteFile(filepath.Join(root, "receipt.json"), []byte(sanitizeSmokeText(string(data), entry.APIKey())), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("scope=%s expected=%s calls=%d estimated_CNY=%.8f", result.Scope, tc.want, calls, price.Cost(&usage))
			if diagnosisErr != nil || result.Scope != tc.want || calls != 1 {
				t.Errorf("diagnosis scope evaluation failed: %s", sanitizeSmokeText(fmt.Sprintf("scope=%s expected=%s calls=%d error=%v", result.Scope, tc.want, calls, diagnosisErr), entry.APIKey()))
			}
		})
	}
}
