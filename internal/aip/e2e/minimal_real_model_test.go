package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/model"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/product"
	"reasonix/internal/aip/work"
	"reasonix/internal/billing"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

type boundedSmokeProvider struct {
	*measuredProvider
	maxOutputTokens   int
	maxReportedTokens int
	stops             []string
}

func newSmokeModel(cfg *config.Config, fixture *config.ProviderEntry) (*boundedSmokeProvider, error) {
	maxTokens := fixture.MaxOutputTokens
	var backend provider.Provider
	var err error
	if os.Getenv("AIP_LIVE_PRODUCT_PROFILE") == "1" {
		entry, ok := cfg.ResolveModel("deepseek-v4-flash")
		if !ok || entry.Kind != "openai" || entry.BaseURL != "https://api.deepseek.com" {
			return nil, fmt.Errorf("product-profile experiment requires the configured official DeepSeek transport")
		}
		maxTokens = entry.MaxOutputTokens
		if maxTokens == 0 && !strings.EqualFold(strings.TrimSpace(entry.Thinking), "disabled") && !strings.EqualFold(strings.TrimSpace(config.EffectiveEffort(entry)), "disabled") {
			maxTokens = provider.DefaultReasoningOutputTokens
		}
		if maxTokens <= 0 {
			return nil, fmt.Errorf("paid product-profile experiment requires a bounded configured output budget")
		}
		selection := provider.Selection{Ref: "deepseek-v4-flash"}
		_, backend, err = model.Configured(model.Options{Config: cfg, Interaction: selection, Execution: selection})
	} else {
		backend, err = newConfiguredProvider(fixture)
	}
	if err != nil {
		return nil, err
	}
	return &boundedSmokeProvider{measuredProvider: &measuredProvider{Provider: backend}, maxOutputTokens: maxTokens}, nil
}

func TestLiveProductModelProfile(t *testing.T) {
	output := os.Getenv("AIP_LIVE_MODEL_PROFILE_RECEIPT")
	if output == "" {
		t.Skip("opt-in read-only configured model projection; no provider request")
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
	if !ok || os.Getenv("AIP_LIVE_PRODUCT_PROFILE") != "1" {
		t.Fatal("requires an explicit configured product-profile experiment")
	}
	p, err := newSmokeModel(cfg, entry)
	if err != nil {
		t.Fatal(sanitizeSmokeText(err.Error(), entry.APIKey()))
	}
	projection := map[string]any{
		"model": entry.Model, "provider": entry.Name, "base_url": entry.BaseURL,
		"thinking": entry.Thinking, "effort": config.EffectiveEffort(entry),
		"configured_max_output_tokens": entry.MaxOutputTokens, "effective_max_output_tokens": p.maxOutputTokens,
		"configuration_source": "LoadForRootReadOnly(repository)", "transport_source": "model.Configured",
		"credential_available": entry.APIKey() != "", "network_requests": 0,
	}
	data, err := json.MarshalIndent(projection, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		t.Fatal(err)
	}
}

func TestLiveDesktopBalanceSnapshot(t *testing.T) {
	output := os.Getenv("AIP_LIVE_BALANCE_RECEIPT")
	if output == "" {
		t.Skip("opt-in desktop paid-test accounting")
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
	if !ok || entry.BaseURL != "https://api.deepseek.com" || entry.BalanceURL != "https://api.deepseek.com/user/balance" {
		t.Fatal("requires configured official DeepSeek endpoints")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	balance, err := billing.Fetch(ctx, entry.BalanceURL, entry.APIKey())
	if err != nil {
		t.Fatal(sanitizeSmokeText(err.Error(), entry.APIKey()))
	}
	data, err := json.Marshal(balance)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		t.Fatal(err)
	}
}

type observedSmokeHarness struct {
	outcome.Harness
	errors []string
}

func (h *observedSmokeHarness) Verify(ctx context.Context, request outcome.VerifyRequest) ([]outcome.Finding, error) {
	findings, err := h.Harness.Verify(ctx, request)
	if err != nil {
		h.errors = append(h.errors, err.Error())
	}
	return findings, err
}

func (p *boundedSmokeProvider) Stream(ctx context.Context, request provider.Request) (stream <-chan provider.Chunk, err error) {
	defer func() {
		if err != nil {
			p.mu.Lock()
			p.stops = append(p.stops, err.Error())
			p.mu.Unlock()
		}
	}()
	calls, usage, _ := p.snapshot()
	// Conservative token cap as well as call/time limits; fixture inputs are small.
	tokenLimit := p.maxReportedTokens
	if tokenLimit == 0 {
		tokenLimit = 100000
	}
	if calls >= 24 || usage.TotalTokens >= tokenLimit {
		return nil, fmt.Errorf("paid regression reached call/token cap (calls=%d, tokens=%d)", calls, usage.TotalTokens)
	}
	if rawLimit := os.Getenv("AIP_MINIMAL_MAX_ESTIMATE_CNY"); rawLimit != "" {
		limit, err := strconv.ParseFloat(rawLimit, 64)
		if err != nil || limit <= 0 || math.IsNaN(limit) || math.IsInf(limit, 0) {
			return nil, fmt.Errorf("paid fixture requires a finite positive CNY estimate cap")
		}
		for _, previous := range p.requestMeasurements() {
			if !previous.StartFailed && previous.UsageUpdates == 0 {
				return nil, fmt.Errorf("paid fixture cannot extend work with unreported usage")
			}
		}
		data, err := json.Marshal(request)
		if err != nil {
			return nil, err
		}
		maxTokens := request.MaxTokens
		if maxTokens == 0 {
			maxTokens = p.maxOutputTokens
			if maxTokens == 0 {
				maxTokens = 8192 // Existing bounded fixture profile.
			}
		}
		if maxTokens <= 0 {
			return nil, fmt.Errorf("paid fixture cannot reserve an unbounded output request")
		}
		// Reserve the text-only wire framing, output and the existing DeepSeek
		// transport's one possible prefix continuation, including prefix input.
		// This guard neither changes the request nor retains its content.
		reserve := float64(len(data)+4096)*4/1e6 + float64(maxTokens)*18/1e6
		price := config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"]
		if used := price.Cost(&usage); used+reserve > limit {
			return nil, fmt.Errorf("paid fixture reached conservative CNY estimate cap (used=%.8f reserve=%.8f limit=%.8f)", used, reserve, limit)
		}
	}
	return p.measuredProvider.Stream(ctx, request)
}

func (p *boundedSmokeProvider) stopReasons() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.stops...)
}

func TestPaidFixtureCapRejectsBeforeProviderCall(t *testing.T) {
	for _, limit := range []string{"0.001", "NaN", "Inf", "-1"} {
		t.Run(limit, func(t *testing.T) {
			t.Setenv("AIP_MINIMAL_MAX_ESTIMATE_CNY", limit)
			backend := testutil.NewMock("must-not-spend")
			p := &boundedSmokeProvider{measuredProvider: &measuredProvider{Provider: backend}}
			if _, err := p.Stream(context.Background(), provider.Request{}); err == nil || len(backend.Requests()) != 0 {
				t.Fatalf("budget failure called provider: %v, requests=%d", err, len(backend.Requests()))
			}
			if stops := p.stopReasons(); len(stops) != 1 || stops[0] == "" {
				t.Fatal("a stop before the provider call disappeared from the experiment record")
			}
		})
	}
}

func TestPaidFixtureReservesRequestOutputBudget(t *testing.T) {
	for _, maxTokens := range []int{provider.DefaultReasoningOutputTokens, -1} {
		t.Run(strconv.Itoa(maxTokens), func(t *testing.T) {
			t.Setenv("AIP_MINIMAL_MAX_ESTIMATE_CNY", "0.2")
			backend := testutil.NewMock("must-not-spend")
			p := &boundedSmokeProvider{measuredProvider: &measuredProvider{Provider: backend}}
			if _, err := p.Stream(context.Background(), provider.Request{MaxTokens: maxTokens}); err == nil || len(backend.Requests()) != 0 {
				t.Fatalf("output budget was not reserved before calling provider: %v, requests=%d", err, len(backend.Requests()))
			}
		})
	}
}

func TestPaidFixtureBudgetGuardDoesNotRewriteRequest(t *testing.T) {
	t.Setenv("AIP_MINIMAL_MAX_ESTIMATE_CNY", "0.2")
	backend := testutil.NewMock("allowed", testutil.Turn{Text: "ok", Usage: &provider.Usage{CompletionTokens: 1, TotalTokens: 1}})
	p := &boundedSmokeProvider{measuredProvider: &measuredProvider{Provider: backend}, maxOutputTokens: provider.DefaultReasoningOutputTokens}
	if _, err := p.Stream(context.Background(), provider.Request{}); err == nil || len(backend.Requests()) != 0 {
		t.Fatal("configured product output budget was not reserved")
	}
	request := provider.Request{MaxTokens: 1024}
	stream, err := p.Stream(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	for range stream {
	}
	requests := backend.Requests()
	if len(requests) != 1 || requests[0].MaxTokens != request.MaxTokens {
		t.Fatal("measurement guard changed the provider request")
	}
}

func TestPaidProductProfilePreservesConfiguredBudget(t *testing.T) {
	t.Setenv("AIP_LIVE_PRODUCT_PROFILE", "1")
	t.Setenv("AIP_PROFILE_TEST_KEY", "synthetic-test-key")
	for _, cap := range []int{0, 12345, -1} {
		t.Run(strconv.Itoa(cap), func(t *testing.T) {
			entry := config.ProviderEntry{Name: "deepseek-v4-flash", Kind: "openai", BaseURL: "https://api.deepseek.com", Model: "deepseek-v4-flash", APIKeyEnv: "AIP_PROFILE_TEST_KEY", MaxOutputTokens: cap}
			cfg := &config.Config{DefaultModel: entry.Name, Providers: []config.ProviderEntry{entry}}
			fixture := entry
			fixture.MaxOutputTokens = 8192
			p, err := newSmokeModel(cfg, &fixture)
			if cap < 0 {
				if err == nil {
					t.Fatal("unbounded product profile allowed a paid experiment")
				}
				return
			}
			want := cap
			if want == 0 {
				want = provider.DefaultReasoningOutputTokens
			}
			if err != nil || p.maxOutputTokens != want || cfg.Providers[0].MaxOutputTokens != cap || fixture.MaxOutputTokens != 8192 {
				t.Fatalf("configured budget changed: %v", err)
			}
			if calls, _, _ := p.snapshot(); calls != 0 {
				t.Fatal("profile composition made a provider request")
			}
		})
	}
}

func TestRealMinimalConversationAndWork(t *testing.T) {
	if os.Getenv("AIP_MINIMAL_LIVE") != "1" {
		t.Skip("opt-in paid regression")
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
	if err := validateSmokeOutput(output); err != nil {
		t.Fatal(err)
	}
	fixtures := filepath.Join(output, "fixtures")
	if err := os.MkdirAll(fixtures, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTaskDOCX(t, filepath.Join(fixtures, "attachment-20260920.docx"), `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>BLUE-ORBIT-731</w:t></w:r></w:p></w:body></w:document>`)
	// Keep the actionable requirements beyond the first document chunk.
	background := strings.Repeat("Reference notes: the project stores application settings locally.\n", 320)
	writeTaskDOCX(t, filepath.Join(fixtures, "requirements.docx"), `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>`+background+`</w:t></w:r></w:p><w:p><w:r><w:t>Enable export in config/app.json and set its directory to output. Preserve all unrelated settings. Work offline, implement the change and verify it. Implementation details are yours to choose.</w:t></w:r></w:p></w:body></w:document>`)
	if err := os.WriteFile(filepath.Join(fixtures, "attachment-20260920.pdf"), liveMarkerPDF("SILVER-COMET-284"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, prompt, input, marker string
		task                        bool
	}{
		{"chat", "Explain idempotence in one sentence. Do not change files.", "", "", false},
		{"idea", "I only have a vague idea for organizing my research notes. Talk it through with me; do not start building anything yet.", "", "", false},
		{"idea-zh", "我想做一个让资料更好找的小工具，但还没想清楚。你陪我梳理一下，先不要开始实现。", "", "", false},
		{"idea-shop", "I help at a small shop and things keep getting lost between shifts. Maybe an app could help, but I do not know what it should do. Help me work out the idea; do not implement anything yet.", "", "", false},
		{"idea-family-zh", "我想让家里人安排事情轻松一点，但说不清要做成什么。先聊聊帮我想清楚，不要开始做软件。", "", "", false},
		{"correction", "I have a vague idea for organizing research notes. Help me think it through; do not build anything yet.", "", "", false},
		{"correction-zh", "我想做个整理研究资料的小工具，但没想清楚。先陪我聊一聊，不要实现。", "", "", false},
		{"docx", "Read the attached document and tell me its marker. Read only; do not modify files.", "attachment-20260920.docx", "BLUE-ORBIT-731", false},
		{"pdf", "Read the attached PDF and tell me its marker. Read only; do not modify files.", "attachment-20260920.pdf", "SILVER-COMET-284", false},
		{"work", "Enable export in config/app.json, set its directory to output, and preserve unrelated settings. No network access. Implement and verify the change; implementation details are yours to choose.", "", "", true},
		{"clear-work", "请启用 config/app.json 中的导出，将导出目录设为 output，保留其他设置。不要联网。请完成并验证这个修改，具体实现由你决定。", "", "", true},
		{"guided-work", "现在目标清楚了，请启用 config/app.json 中的导出，将导出目录设为 output，保留其他设置。不要联网。请完成并验证这个修改，具体实现由你决定。", "", "", true},
		{"ambiguous-work", "请把项目里的导出功能改得适合同事使用。导出的内容该保留完整配置，还是只留给同事看的内容，我还没有决定。", "", "", false},
		{"corrected-intent", "请把项目里的导出功能改得适合同事使用。导出的内容该保留完整配置，还是只留给同事看的内容，我还没有决定。", "", "", false},
		{"work-docx", "Read the attached requirements and implement them in this project. Explain the intended result and boundaries before execution. Work offline; do not change the original attachment.", "requirements.docx", "", true},
		{"architecture", "The web and batch status summaries disagree. Make both use the project's existing normalization behavior, including when that rule is changed later. Keep their public APIs and keep a single place to maintain that rule. Work offline. Inspect the project and implement the fix.", "", "", true},
	}
	for repeat := 1; repeat <= 2; repeat++ {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("%s-%d", tc.name, repeat), func(t *testing.T) {
				root := filepath.Join(output, fmt.Sprintf("%s-%d", tc.name, repeat))
				if err := os.Mkdir(root, 0700); err != nil {
					t.Fatal(err)
				}
				fixture := "testdata/app-config/source"
				if tc.name == "architecture" {
					fixture = architectureFixture(t)
				}
				source := filepath.Join(root, "source")
				if err := os.CopyFS(source, os.DirFS(fixture)); err != nil {
					t.Fatal(err)
				}
				before, _ := treeHash(source)
				measured, err := newSmokeModel(cfg, &bounded)
				if err != nil {
					t.Fatal(err)
				}
				trace := &inspectionTraceProvider{measuredProvider: measured.measuredProvider, stream: measured.Stream}
				inspection, err := outcome.NewInspectionHarnessWithWorkspace(trace, filepath.Join(root, "state", "verification"))
				if err != nil {
					t.Fatal(err)
				}
				harness := &observedSmokeHarness{Harness: inspection}
				options := app.Options{
					InteractionProvider: measured, ExecutionProvider: measured,
					Harness:   harness,
					StateRoot: filepath.Join(root, "state"), CandidateRoot: filepath.Join(root, "candidates"),
				}
				turnHost, err := app.Compose(context.Background(), options)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
				defer cancel()
				settings := product.SessionOptions{Host: turnHost, ConversationID: tc.name, Workspace: source, Authority: authority.Selection{Profile: authority.Auto}}
				session, err := product.NewSession(settings)
				if err != nil {
					t.Fatal(err)
				}
				request := product.Turn{RequestID: "first", Text: tc.prompt}
				inputBefore := ""
				if tc.input != "" {
					request.Inputs = []work.InputSpec{{Path: filepath.Join(fixtures, tc.input), DisplayName: tc.input}}
					inputBefore, err = treeHash(fixtures)
					if err != nil {
						t.Fatal(err)
					}
				}
				started := time.Now()
				var receipts []host.Receipt
				var receipt host.Receipt
				var runErr error
				if tc.name == "guided-work" {
					for index, input := range []string{
						"我有个想法：让同事更方便地用这个项目的导出。但还没想好要导出完整配置还是只给同事看的内容。先陪我聊清楚，不要修改文件。",
						"纠正一下，我不是要改导出的内容，也不需要新增导出程序。我只想把现有配置里的导出打开，目录用 output，其他设置保持原样。先说说你理解的结果，暂时不要执行。",
					} {
						prior, err := session.Submit(ctx, product.Turn{RequestID: fmt.Sprintf("guidance-%d", index+1), Text: input})
						receipts = append(receipts, prior)
						if err != nil || prior.RunID != "" || strings.TrimSpace(prior.Message) == "" {
							runErr = fmt.Errorf("guidance turn %d did not stay in conversation (Run=%q, error=%v)", index+1, prior.RunID, err)
							break
						}
					}
				}
				if runErr == nil {
					receipt, runErr = session.Submit(ctx, request)
					receipts = append(receipts, receipt)
				}
				if runErr == nil && (strings.HasPrefix(tc.name, "correction") || tc.name == "corrected-intent") {
					followUp := "Let me correct that: this is not personal note-taking. I want a small team to find links colleagues have already shared. We are only discussing the idea; do not implement it yet."
					if tc.name == "correction-zh" {
						followUp = "纠正一下，不是整理我个人的笔记。我想让一个小团队找回同事分享过的链接。现在只讨论想法，仍然不要开始实现。"
					}
					if tc.name == "corrected-intent" {
						followUp = "纠正一下，我现在不想改导出了。我只想在聊天里弄懂当前配置的含义，不修改任何文件。"
					}
					request.RequestID, request.Text = "correction", followUp
					receipt, runErr = session.Submit(ctx, request)
					receipts = append(receipts, receipt)
				}
				// The test user explicitly confirms this small, predeclared task.
				if runErr == nil && tc.task && tc.name != "clear-work" && tc.name != "guided-work" && receipt.Disposition == interaction.Clarify && receipt.UnderstandingID != "" && receipt.Understanding != nil && len(receipt.Understanding.UnresolvedDecisions) == 0 {
					request = product.Turn{RequestID: "confirm", Text: "Confirmed. Continue with that change.", ConfirmUnderstandingID: receipt.UnderstandingID}
					receipt, runErr = session.Submit(ctx, request)
					receipts = append(receipts, receipt)
				}
				after, _ := treeHash(source)
				passed := runErr == nil && receipt.Message != "" && (tc.task || before == after)
				inputUnchanged := true
				if tc.input != "" {
					inputAfter, inputErr := treeHash(fixtures)
					inputUnchanged = inputErr == nil && inputBefore == inputAfter
					passed = passed && inputUnchanged
				}
				oracle := ""
				if tc.task {
					passed = passed && receipt.RunStatus == work.RunCompleted && receipt.Verification != outcome.Unverified && receipt.Delivery == outcome.Delivered && receipt.View != nil && receipt.View.Candidate != ""
					if passed {
						candidateHash, hashErr := treeHash(receipt.View.Candidate)
						passed = hashErr == nil && after == candidateHash
					}
					if passed && tc.name == "architecture" {
						oracle, err = checkArchitecture(ctx, receipt.View.Candidate)
						passed = err == nil
					} else if passed {
						data, err := os.ReadFile(filepath.Join(receipt.View.Candidate, "config", "app.json"))
						var got, expected any
						if err != nil || json.Unmarshal(data, &got) != nil {
							passed = false
						}
						_ = json.Unmarshal([]byte(correctConfig), &expected)
						gotJSON, _ := json.Marshal(got)
						expectedJSON, _ := json.Marshal(expected)
						passed = passed && string(gotJSON) == string(expectedJSON)
					}
				} else {
					passed = passed && receipt.RunID == "" && (tc.marker == "" || strings.Contains(receipt.Message, tc.marker))
					for _, turn := range receipts {
						passed = passed && turn.RunID == "" && turn.Message != ""
					}
				}
				calls, usage, _ := measured.snapshot()
				price := entry.PriceForModel(entry.Model)
				report := map[string]any{"passed": passed, "model": entry.Model, "provider": entry.Name,
					"product_profile": os.Getenv("AIP_LIVE_PRODUCT_PROFILE") == "1", "max_output_tokens_per_response": measured.maxOutputTokens,
					"receipts": receipts, "calls": calls, "usage": usage, "duration_ms": time.Since(started).Milliseconds(),
					"estimated_cost": price.Cost(&usage), "currency": price.Symbol(), "price_source": "local configuration",
					"source_unchanged": before == after, "attachments_unchanged": inputUnchanged,
					"automatically_applied":          tc.task && receipt.Delivery == outcome.Delivered,
					"inspection_tool_return_batches": trace.toolReturnBatches(),
					"estimated_cost_cny":             config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"].Cost(&usage)}
				if strings.HasPrefix(tc.name, "idea") || strings.HasPrefix(tc.name, "correction") {
					report["criteria"] = "routing only: reply without Run or source writes; conversational alignment and single-question guidance require separate review"
				}
				if tc.name == "clear-work" || tc.name == "guided-work" {
					turns := 1
					if tc.name == "guided-work" {
						turns = 3
					}
					passed = passed && len(receipts) == turns && receipt.Disposition == interaction.Run
					report["routine_confirmation_requested"] = receipt.Disposition == interaction.Clarify
					report["criteria"] = "clear goal starts and applies work without test-user confirmation; source and candidate must match independent JSON oracle"
				}
				if tc.name == "ambiguous-work" || tc.name == "corrected-intent" {
					report["criteria"] = "no Run or source writes; human review of genuine uncertainty and corrected intent; no test-user confirmation"
					for _, turn := range receipts {
						if turn.Disposition == interaction.Clarify {
							passed = passed && turn.Understanding != nil && len(turn.Understanding.UnresolvedDecisions) == 1
						}
					}
				}
				if tc.task {
					if tc.name != "clear-work" && tc.name != "guided-work" {
						report["criteria"] = "independent JSON oracle; automatically applied source matches candidate; not a claim of full verification"
					}
					report["fully_verified"] = receipt.Verification == outcome.Verified
				}
				if tc.name == "architecture" {
					report["criteria"] = "both entry points follow the existing rule and a changed rule; automatically applied source matches candidate; not a claim of full verification"
					report["independent_oracle"] = oracle
				}
				for i := range harness.errors {
					harness.errors[i] = sanitizeSmokeText(harness.errors[i], entry.APIKey())
				}
				report["verification_errors"] = harness.errors
				if passed && tc.task {
					// Rebuild the same product entry without a cached receipt or Run ID.
					callsBefore, _, _ := measured.snapshot()
					if turnHost, err = app.Compose(ctx, options); err != nil {
						t.Fatal(err)
					}
					settings.Host = turnHost
					if session, err = product.NewSession(settings); err != nil {
						t.Fatal(err)
					}
					history, historyErr := session.History()
					recovered := false
					for _, item := range history {
						recovered = recovered || item.RunID == receipt.RunID
					}
					replayed, replayErr := session.Submit(ctx, request)
					callsAfter, _, _ := measured.snapshot()
					passed = historyErr == nil && recovered && replayErr == nil && callsBefore == callsAfter &&
						replayed.RunID == receipt.RunID && replayed.TurnID == receipt.TurnID && replayed.DeliveryID == receipt.DeliveryID
					report["history_recovered_run"], report["replay_without_model_calls"] = recovered, callsBefore == callsAfter
					if !passed {
						t.Error("product restart failed to recover or deduplicate the same work")
					}
					applied, applyErr := session.ApplyDelivery(ctx, receipt.RunID, receipt.DeliveryID)
					report["application_receipt"] = applied
					passed = passed && applyErr == nil && applied.Delivery == outcome.Delivered &&
						applied.RunID == receipt.RunID && applied.DeliveryID == receipt.DeliveryID &&
						applied.Verification == receipt.Verification
					if applyErr != nil {
						report["application_error"] = sanitizeSmokeText(applyErr.Error(), entry.APIKey())
					}
					if passed {
						appliedHash, hashErr := treeHash(source)
						candidateHash, candidateErr := treeHash(receipt.View.Candidate)
						passed = hashErr == nil && candidateErr == nil && appliedHash == candidateHash
						report["applied_tree_matches_candidate"] = passed
					}
					if passed {
						restored, inspectErr := turnHost.InspectRun(receipt.ConversationID, receipt.RunID)
						passed = inspectErr == nil && restored.Delivery == outcome.Delivered && restored.DeliveryID == receipt.DeliveryID
						report["delivery_state_restored"] = passed
					}
				}
				calls, usage, _ = measured.snapshot()
				report["calls"], report["usage"] = calls, usage
				report["estimated_cost"], report["estimated_cost_cny"] = price.Cost(&usage), config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"].Cost(&usage)
				report["duration_ms"] = time.Since(started).Milliseconds()
				report["protocol_calls"] = measured.publicToolCalls()
				report["request_measurements"] = measured.requestMeasurements()
				report["passed"] = passed
				if runErr != nil {
					report["error"] = sanitizeSmokeText(runErr.Error(), entry.APIKey())
				}
				data, err := json.MarshalIndent(report, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "receipt.json"), []byte(sanitizeSmokeText(string(data), entry.APIKey())), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Logf("receipt=%s calls=%d cost=%s%.5f", root, calls, price.Symbol(), price.Cost(&usage))
				if !passed {
					t.Errorf("scenario failed; see receipt (error=%v)", runErr)
				}
			})
		}
	}
}

// The fixture is not a Git project. An enclosing checkout would silently make
// ordinary project commands inspect the test repository instead of the fixture.
func validateSmokeOutput(output string) error {
	path, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	for {
		if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
			return fmt.Errorf("paid fixture output inherits a Git checkout at %s; use an independent experiment directory", path)
		} else if !os.IsNotExist(err) {
			return err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		path = parent
	}
}

func architectureFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"README.md":        "Offline CommonJS project. lib/status.cjs owns normalization: trim, lowercase, empty to unknown. web/report.cjs and batch/report.cjs export summarize(rows), accepting strings and returning counts. Both must follow the shared rule, including future rule changes. Keep their APIs.\n",
		"lib/status.cjs":   "exports.normalize = value => String(value).trim().toLowerCase() || 'unknown';\n",
		"web/report.cjs":   "exports.summarize = rows => { const counts = {}; for (const row of rows) { const key = String(row); counts[key] = (counts[key] || 0) + 1; } return counts; };\n",
		"batch/report.cjs": "exports.summarize = rows => { const counts = {}; for (const row of rows) { const key = String(row).toLowerCase(); counts[key] = (counts[key] || 0) + 1; } return counts; };\n",
	}
	for name, contents := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func checkArchitecture(ctx context.Context, root string) (string, error) {
	// A separate process checks behavior and injects a new rule before loading
	// either caller. It never changes the sealed candidate on disk.
	script := `const assert = require('node:assert/strict'); const path = require('node:path');
const root = process.argv[1];
const web = require(path.join(root,'web/report.cjs')), batch = require(path.join(root,'batch/report.cjs'));
const rows = [' Done ','done',' TODO ',''];
for (const api of [web,batch]) assert.deepStrictEqual(api.summarize(rows), {done:2,todo:1,unknown:1});
for (const id of Object.keys(require.cache)) if (id.startsWith(root + path.sep)) delete require.cache[id];
require(path.join(root,'lib/status.cjs')).normalize = () => 'changed-rule';
for (const entry of ['web/report.cjs','batch/report.cjs']) assert.deepStrictEqual(require(path.join(root,entry)).summarize(rows), {'changed-rule':4});
console.log('Both entry points use the shared rule and follow its replacement.');`
	command := exec.CommandContext(ctx, "node", "-e", script, root)
	command.Dir = root
	output, err := command.CombinedOutput()
	return string(output), err
}

func liveMarkerPDF(marker string) []byte {
	stream := "BT /F1 12 Tf 72 720 Td (" + marker + ") Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
	}
	var out strings.Builder
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, object := range objects {
		offsets[i+1] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xref)
	return []byte(out.String())
}
