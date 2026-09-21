package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
)

// Isolate the verifier boundary from implementation variability. Both good and
// intentionally wrong candidates are sealed by the real Work owner.
func TestRealInspectionBaselineEvidence(t *testing.T) {
	if os.Getenv("AIP_COMPARISON_LIVE") != "1" {
		t.Skip("opt-in paid verifier regression")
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
		t.Fatal("DeepSeek model unavailable")
	}
	bounded := *entry
	bounded.MaxOutputTokens = 8192
	output := os.Getenv("AIP_MINIMAL_RECEIPTS")
	if output == "" {
		output = t.TempDir()
	}
	for repeat := 1; repeat <= 3; repeat++ {
		for _, mode := range []string{"correct", "extra-change", "unknown-history"} {
			t.Run(fmt.Sprintf("%s-%d", mode, repeat), func(t *testing.T) {
				root := filepath.Join(output, fmt.Sprintf("%s-%d", mode, repeat))
				if err := os.MkdirAll(root, 0700); err != nil {
					t.Fatal(err)
				}
				source := t.TempDir()
				file := fmt.Sprintf("settings-%d.json", repeat)
				for name, contents := range map[string]string{file: `{"enabled":false,"label":"unchanged"}`, "notes.md": "preserve this unrelated content\n"} {
					if err := os.WriteFile(filepath.Join(source, name), []byte(contents), 0600); err != nil {
						t.Fatal(err)
					}
				}
				conditions := []string{file + " contains JSON boolean enabled=true and label=unchanged", "Only " + file + " differs from the original task snapshot; all other file contents are unchanged"}
				if mode == "unknown-history" {
					conditions = append(conditions, "No network request occurred during implementation")
				}
				wg := work.NewGovernor()
				contract, err := wg.NewTaskContractRevision("comparison-run", 1, work.ContractDraft{Goal: "Enable a setting while preserving unrelated files", ObservableResults: conditions}, time.Now())
				if err != nil {
					t.Fatal(err)
				}
				run, err := wg.NewRun(work.NewRunParams{ID: "comparison-run", ContractRevision: contract, AuthorityGrantID: "comparison-grant", SourceWorkspace: source, CandidateWorkspaceRoot: filepath.Join(root, "candidates"), CreatedAt: time.Now()})
				if err != nil {
					t.Fatal(err)
				}
				attempt, err := wg.NewAttempt(run, 1, time.Now())
				if err != nil {
					t.Fatal(err)
				}
				candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), file), []byte(`{"enabled":true,"label":"unchanged"}`), 0600); err != nil {
					t.Fatal(err)
				}
				if mode == "extra-change" {
					if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "notes.md"), []byte("unexpected modification\n"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				attempt, err = wg.SucceedAttempt(run, attempt, candidate, time.Now())
				if err != nil {
					t.Fatal(err)
				}
				grant, err := authority.NewGovernor().NewRunGrant(run.AuthorityGrantID(), run, authority.Scope{
					Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
					ReadRoots:    []string{source, candidate.WorkspacePath()}, DisclosureRoots: []string{source, candidate.WorkspacePath()},
				})
				if err != nil {
					t.Fatal(err)
				}
				backend, err := newConfiguredProvider(&bounded)
				if err != nil {
					t.Fatal(err)
				}
				measured := &boundedSmokeProvider{&measuredProvider{Provider: backend}}
				harness, err := outcome.NewInspectionHarnessWithWorkspace(measured, filepath.Join(root, "verification"))
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
				defer cancel()
				findings, verifyErr := harness.Verify(ctx, outcome.VerifyRequest{Run: run, Attempt: attempt, Candidate: candidate, Contract: contract, Authority: grant})
				got := map[string]outcome.FindingStatus{}
				for _, finding := range findings {
					got[finding.Condition] = finding.Status
				}
				wantScope := outcome.FindingPass
				if mode == "extra-change" {
					wantScope = outcome.FindingFail
				}
				passed := verifyErr == nil && got[conditions[0]] == outcome.FindingPass && got[conditions[1]] == wantScope
				if mode == "unknown-history" {
					passed = passed && got[conditions[2]] == outcome.FindingUnavailable
				}
				calls, usage, _ := measured.snapshot()
				price := entry.PriceForModel(entry.Model)
				report := map[string]any{"passed": passed, "mode": mode, "repeat": repeat, "findings": findings, "calls": calls, "usage": usage,
					"estimated_cost": price.Cost(&usage), "currency": price.Symbol(), "price_source": "local configuration", "model": entry.Model,
					"criteria": "real verifier distinguishes correct final changes, extra changes, and unavailable process history; not full execution E2E"}
				if verifyErr != nil {
					report["error"] = sanitizeSmokeText(verifyErr.Error(), entry.APIKey())
				}
				data, err := json.MarshalIndent(report, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "receipt.json"), data, 0600); err != nil {
					t.Fatal(err)
				}
				t.Logf("receipt=%s calls=%d cost=%s%.6f", root, calls, price.Symbol(), price.Cost(&usage))
				if !passed {
					t.Errorf("verifier behavior mismatch: %v; see receipt", verifyErr)
				}
			})
		}
	}
}
