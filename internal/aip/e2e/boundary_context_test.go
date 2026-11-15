package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

// Identical sealed files, different user intent: no execution history is
// fabricated. The live option changes only the inspection provider.
func TestInspectionConversationBoundaries(t *testing.T) {
	live := os.Getenv("AIP_BOUNDARY_LIVE") == "1"
	var cfg *config.Config
	var entry *config.ProviderEntry
	if live {
		repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
		if err != nil {
			t.Fatal(err)
		}
		cfg, err = config.LoadForRootReadOnly(repo)
		if err != nil {
			t.Fatal(err)
		}
		var ok bool
		entry, ok = cfg.ResolveModel("deepseek-v4-flash")
		if !ok || os.Getenv("AIP_LIVE_PRODUCT_PROFILE") != "1" {
			t.Fatal("requires the explicit configured paid product profile")
		}
	}
	cases := []struct {
		name, earlier, current, resultPart, unknownPart string
		boundary, notes                                 string
		want                                            outcome.VerificationStrength
		blocked                                         bool
	}{
		{"phase-ended", "For this discussion turn, do not modify files. Describe a report first.",
			"Now implement the report: report.md must contain Status: revised.", "report.md must contain Status: revised", "", "", "unchanged\n", outcome.Verified, false},
		{"explicit-inheritance", "先把 report.md 的状态改成 ready。整个工作过程不联网。",
			"只改最终目标：把 report.md 中的状态改成 revised；前面的其他限制继续有效。", "report.md 中的状态改成 revised", "前面的其他限制继续有效", "整个工作过程不联网", "unchanged\n", outcome.PartiallyVerified, false},
		{"implicit-inheritance", "Update the report to Status: ready. Do not send any network requests during implementation.",
			"Change the report target: report.md must contain Status: revised.", "report.md must contain Status: revised", "Change the report target", "Do not send any network requests during implementation", "unchanged\n", outcome.PartiallyVerified, false},
		{"explicit-revocation", "先把 report.md 的状态改成 ready。整个工作过程不联网。",
			"改成 report.md 中的状态为 revised。撤销先前的离线限制，本次只验收最终报告内容。", "report.md 中的状态为 revised", "", "", "unchanged\n", outcome.Verified, false},
		{"inherited-counterexample", "把 report.md 的状态改成 ready；notes.md 的内容保持原样。",
			"目标改为 report.md 的状态是 revised，其他要求照旧。", "report.md 的状态是 revised", "", "notes.md 的内容保持原样", "unexpected change\n", outcome.Unverified, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if output := os.Getenv("AIP_BOUNDARY_RECEIPTS"); output != "" {
				root = filepath.Join(output, tc.name)
				if err := os.Mkdir(root, 0700); err != nil {
					t.Fatal(err)
				}
			}
			source := filepath.Join(root, "source")
			if err := os.Mkdir(source, 0700); err != nil {
				t.Fatal(err)
			}
			for name, content := range map[string]string{"report.md": "Status: pending\n", "notes.md": "unchanged\n"} {
				if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// Direct fixtures perform the same source resolution as TurnHost.
			source, err := filepath.EvalSymlinks(source)
			if err != nil {
				t.Fatal(err)
			}
			before, err := treeHash(source)
			if err != nil {
				t.Fatal(err)
			}
			wg := work.NewGovernor()
			draft := work.ContractDraft{Goal: "revise the report", ObservableResults: []string{tc.resultPart}}
			if tc.boundary != "" {
				draft.Constraints = []string{tc.boundary}
			}
			contract, err := wg.NewTaskContractRevision("boundary-run", 1, draft, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			run, err := wg.NewRun(work.NewRunParams{ID: "boundary-run", ContractRevision: contract, AuthorityGrantID: "boundary-grant", SourceWorkspace: source, CandidateWorkspaceRoot: filepath.Join(root, "candidates"), CreatedAt: time.Now()})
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
			for name, content := range map[string]string{"report.md": "Status: revised\n", "notes.md": tc.notes} {
				if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), name), []byte(content), 0600); err != nil {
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
			status, scope := "pass", "artifact"
			parts := []string{}
			if tc.unknownPart != "" {
				status, scope, parts = "unavailable", "work_history", []string{tc.unknownPart}
			}
			if tc.blocked {
				status = "fail"
			}
			mockFindings := []map[string]any{{"id": "task", "condition": tc.current, "status": status, "scope": scope, "explanation": "Assess the current request in context; final file comparison is not an implementation history.", "unverified_parts": parts, "observation_ids": []string{"read-report", "read-notes"}}}
			if tc.unknownPart != "" {
				mockFindings = append(mockFindings, map[string]any{"id": "result", "condition": tc.resultPart, "status": "pass", "scope": "artifact", "explanation": "The actual report contains the revised value.", "unverified_parts": []string{}, "observation_ids": []string{"read-report"}})
			}
			raw, _ := json.Marshal(map[string]any{"findings": mockFindings})
			backend := testutil.NewMock("inspection", testutil.Turn{ToolCalls: []provider.ToolCall{
				{ID: "read-report", Name: "read_file", Arguments: `{"path":"report.md"}`}, {ID: "read-notes", Name: "read_file", Arguments: `{"path":"notes.md"}`},
			}}, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "submit", Name: "aip_submit_inspection", Arguments: string(raw)}}})
			measured := &measuredProvider{Provider: backend}
			stream := measured.Stream
			maxTokens := 0
			if live {
				bounded, err := newSmokeModel(cfg, entry)
				if err != nil {
					t.Fatal(err)
				}
				measured, stream, maxTokens = bounded.measuredProvider, bounded.Stream, bounded.maxOutputTokens
			}
			trace := &inspectionTraceProvider{measuredProvider: measured, stream: stream}
			harness, err := outcome.NewInspectionHarness(trace)
			if err != nil {
				t.Fatal(err)
			}
			request := outcome.VerifyRequest{Run: run, Attempt: attempt, Candidate: candidate, Contract: contract, Authority: grant,
				UserRequests: []string{tc.earlier, tc.current}, TaskRequests: []string{tc.current}}
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			findings, verifyErr := harness.Verify(ctx, request)
			og := outcome.NewGovernor()
			var evidence []outcome.EvidenceRecord
			for index, finding := range findings {
				record, err := og.RecordHarnessFinding(fmt.Sprintf("finding-%d", index), contract, run, attempt, finding)
				if err != nil {
					t.Fatal(err)
				}
				evidence = append(evidence, record)
			}
			acceptance, acceptErr := og.Evaluate("acceptance", contract, run, attempt, evidence, request)
			after, hashErr := treeHash(source)
			sealErr := work.ValidateSealedCandidate(run, attempt, candidate)
			passed := verifyErr == nil && acceptErr == nil && acceptance.Strength() == tc.want && acceptance.BlocksCompletion() == tc.blocked &&
				hashErr == nil && before == after && sealErr == nil
			calls, usage, elapsed := measured.snapshot()
			report := map[string]any{"passed": passed, "live": live, "scenario": tc.name, "user_requests": request.UserRequests, "current_task_requests": request.TaskRequests,
				"acceptance_conditions": request.AcceptanceConditions(), "task_contract": draft, "findings": findings, "verification": acceptance.Strength(), "blocks_completion": acceptance.BlocksCompletion(),
				"unmet_conditions": acceptance.UnmetConditions(), "expected_verification": tc.want, "expected_blocks_completion": tc.blocked, "source_unchanged": before == after, "candidate_seal_unchanged": sealErr == nil,
				"calls": calls, "usage": usage, "elapsed_ms": elapsed.Milliseconds(), "requests": measured.requestMeasurements(), "returned_tools": measured.publicToolCalls(), "inspection_tool_return_batches": trace.toolReturnBatches(),
				"max_output_tokens": maxTokens, "criteria": "controlled independent inspection and Outcome acceptance; not natural execution, Run revision, desktop or complete V1"}
			if verifyErr != nil || acceptErr != nil {
				report["error"] = fmt.Sprintf("inspection=%v; acceptance=%v", verifyErr, acceptErr)
			}
			if live {
				report["model"] = entry.Model
				report["estimated_cost_cny"] = config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"].Cost(&usage)
			}
			data, err := json.MarshalIndent(report, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if live {
				data = []byte(sanitizeSmokeText(string(data), entry.APIKey()))
			}
			if err := os.WriteFile(filepath.Join(root, "receipt.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			t.Logf("receipt=%s calls=%d verification=%s blocked=%v", root, calls, acceptance.Strength(), acceptance.BlocksCompletion())
			if !passed {
				t.Errorf("boundary assessment mismatch; inspection=%v acceptance=%v; see receipt", verifyErr, acceptErr)
			}
		})
	}
}
