package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	_ "reasonix/internal/provider/anthropic"
	_ "reasonix/internal/provider/openai"
	_ "reasonix/internal/provider/responses"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

const realModelPrompt = "Enable export in the application configuration while preserving unrelated configuration values."

type measuredProvider struct {
	provider.Provider
	mu      sync.Mutex
	calls   int
	usage   provider.Usage
	latency time.Duration
}

func (p *measuredProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	started := time.Now()
	stream, err := p.Provider.Stream(ctx, request)
	p.mu.Lock()
	p.calls++
	if err != nil {
		p.latency += time.Since(started)
	}
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := make(chan provider.Chunk)
	go func() {
		defer close(out)
		defer func() {
			p.mu.Lock()
			p.latency += time.Since(started)
			p.mu.Unlock()
		}()
		for chunk := range stream {
			if chunk.Usage != nil {
				p.addUsage(*chunk.Usage)
			}
			out <- chunk
		}
	}()
	return out, nil
}

func (p *measuredProvider) RequiresToolCallReasoning() bool {
	return provider.RequiresToolCallReasoning(p.Provider)
}

func (p *measuredProvider) RequiresReasoningRoundTrip() bool {
	return provider.RequiresReasoningRoundTrip(p.Provider)
}

func (p *measuredProvider) WarnOnMissingToolCallReasoning() bool {
	return provider.WarnOnMissingToolCallReasoning(p.Provider)
}

func (p *measuredProvider) MissingToolCallReasoningWarningIdentity() string {
	if policy, ok := p.Provider.(provider.MissingToolCallReasoningWarningIdentityPolicy); ok {
		return policy.MissingToolCallReasoningWarningIdentity()
	}
	return ""
}

func (p *measuredProvider) addUsage(usage provider.Usage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.usage.PromptTokens += usage.PromptTokens
	p.usage.CompletionTokens += usage.CompletionTokens
	p.usage.TotalTokens += usage.TotalTokens
	p.usage.CacheHitTokens += usage.CacheHitTokens
	p.usage.CacheMissTokens += usage.CacheMissTokens
	p.usage.ReasoningTokens += usage.ReasoningTokens
	p.usage.Estimated = p.usage.Estimated || usage.Estimated
	p.usage.FinishReason = usage.FinishReason
}

func (p *measuredProvider) snapshot() (int, provider.Usage, time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, p.usage, p.latency
}

type smokeProvider struct {
	Reference string `json:"reference"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Model     string `json:"model"`
}

type smokeState struct {
	Run          string `json:"run"`
	Verification string `json:"verification"`
	Delivery     string `json:"delivery"`
}

type smokeMetrics struct {
	Calls            int     `json:"calls"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	CacheHitTokens   int     `json:"cache_hit_tokens"`
	CacheMissTokens  int     `json:"cache_miss_tokens"`
	ReasoningTokens  int     `json:"reasoning_tokens"`
	LatencyMS        int64   `json:"latency_ms"`
	EstimatedCost    float64 `json:"estimated_cost"`
	Currency         string  `json:"currency,omitempty"`
	UsageEstimated   bool    `json:"usage_estimated"`
}

type smokeReceipt struct {
	SchemaVersion string             `json:"schema_version"`
	RecordedAt    string             `json:"recorded_at"`
	Outcome       string             `json:"outcome"`
	Attribution   string             `json:"attribution"`
	Error         string             `json:"error,omitempty"`
	Provider      smokeProvider      `json:"provider"`
	UserPrompt    string             `json:"user_prompt"`
	Contract      work.ContractDraft `json:"contract"`
	ToolNames     []string           `json:"tool_names"`
	Facts         []execution.Fact   `json:"facts"`
	SourceHash    string             `json:"source_hash"`
	CandidateHash string             `json:"candidate_hash,omitempty"`
	Findings      []outcome.Finding  `json:"findings"`
	State         smokeState         `json:"state"`
	Metrics       smokeMetrics       `json:"metrics"`
}

func TestRealModelFirstSlice(t *testing.T) {
	if os.Getenv("AIP_REAL_MODEL") != "1" {
		t.Skip("set AIP_REAL_MODEL=1 to run the bounded paid smoke")
	}

	// This exercises the unchanged fixture, Contract, Authority, AIP Execution Engine,
	// and Harness locally before any configured provider can be contacted.
	assertScenarioASuccessIsOwnedByAIP(t, newScriptedEngine(t, engineScript{WorkerMessage: "candidate prepared"}))

	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	modelRef := strings.TrimSpace(os.Getenv("AIP_REAL_MODEL_REF"))
	if modelRef == "" {
		modelRef = "deepseek-v4-flash"
	}
	cfg, err := config.LoadForRootReadOnly(repoRoot)
	if err != nil {
		t.Fatalf("load configured provider: %v", err)
	}
	if err := cfg.Validate(modelRef); err != nil {
		t.Fatalf("validate configured provider: %v", err)
	}
	entry, ok := cfg.ResolveModel(modelRef)
	if !ok {
		t.Fatalf("configured model %q disappeared after validation", modelRef)
	}
	backend, err := newConfiguredProvider(entry)
	if err != nil {
		t.Fatalf("construct configured provider: %v", err)
	}
	measured := &measuredProvider{Provider: backend}
	draft := work.ContractDraft{
		Goal:              "enable export in the application configuration",
		ObservableResults: []string{"export is enabled", "export directory is output"},
		Constraints:       []string{"preserve unrelated configuration values"},
	}
	receipt := smokeReceipt{
		SchemaVersion: "aip.clean-core.first-slice-smoke.v1",
		RecordedAt:    time.Now().UTC().Format(time.RFC3339),
		Outcome:       "failed",
		Attribution:   "environment",
		Provider: smokeProvider{
			Reference: modelRef, Name: entry.Name, Kind: entry.Kind, Model: entry.Model,
		},
		UserPrompt: realModelPrompt,
		Contract:   draft,
		ToolNames:  []string{"edit_file", "read_file", "write_file"},
		Facts:      []execution.Fact{},
		Findings:   []outcome.Finding{},
		State:      smokeState{Run: "not_started", Verification: string(outcome.Unverified), Delivery: string(outcome.DeliveryNone)},
	}

	source := copyFixture(t)
	receipt.SourceHash, err = treeHash(source)
	if err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(t.TempDir())
	workGovernor := work.NewGovernor()
	authorityGovernor := authority.NewGovernor()
	outcomeGovernor := outcome.NewGovernor()
	engine, err := execution.NewEngine(measured)
	if err != nil {
		t.Fatal(err)
	}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{
			Disposition: interaction.Run, Message: "I will update the configuration.", Contract: &draft,
		}},
		Engine: engine, Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store,
		WorkGovernor: workGovernor, AuthorityGovernor: authorityGovernor, OutcomeGovernor: outcomeGovernor,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	hostReceipt, runErr := turnHost.HandleTurn(ctx, host.TurnRequest{
		UserInput: realModelPrompt, Workspace: source, Authority: runScope(source),
	})
	collectSmokeEvidence(&receipt, store, workGovernor, outcomeGovernor, hostReceipt)
	if hostReceipt.RunID != "" {
		receipt.State.Run = string(hostReceipt.RunStatus)
		receipt.State.Verification = string(hostReceipt.Verification)
		receipt.State.Delivery = string(hostReceipt.Delivery)
	} else if persistedRun, loadErr := store.LoadRun(workGovernor, "run-1"); loadErr == nil {
		receipt.State.Run = string(persistedRun.Status())
	}
	if runErr == nil && hostReceipt.RunStatus == work.RunCompleted && hostReceipt.Verification == outcome.Verified {
		receipt.Outcome = "passed"
		receipt.Attribution = "none"
	} else if runErr != nil {
		receipt.Error = sanitizeSmokeText(runErr.Error(), entry.APIKey())
		receipt.Attribution = classifySmokeFailure(runErr)
	} else {
		receipt.Error = "independent verification did not fully pass"
		receipt.Attribution = "model"
	}
	calls, usage, latency := measured.snapshot()
	price := entry.PriceForModel(entry.Model)
	receipt.Metrics = smokeMetrics{
		Calls: calls, PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
		TotalTokens: usage.TotalTokens, CacheHitTokens: usage.CacheHitTokens, CacheMissTokens: usage.CacheMissTokens,
		ReasoningTokens: usage.ReasoningTokens, LatencyMS: latency.Milliseconds(), UsageEstimated: usage.Estimated,
		EstimatedCost: price.Cost(&usage), Currency: price.Symbol(),
	}
	receiptPath := smokeReceiptPath()
	if err := writeSmokeReceipt(receiptPath, receipt); err != nil {
		t.Fatalf("write real-model receipt: %v", err)
	}
	t.Logf("real-model smoke receipt: %s", receiptPath)
	if receipt.Outcome != "passed" {
		t.Fatalf("real-model smoke failed (%s): %s", receipt.Attribution, receipt.Error)
	}
}

func newConfiguredProvider(entry *config.ProviderEntry) (provider.Provider, error) {
	return provider.New(entry.Kind, provider.Config{
		Name: entry.Name, BaseURL: entry.BaseURL, Model: entry.Model, APIKey: entry.APIKey(),
		Extra: map[string]any{
			"api_key_env": entry.APIKeyEnv, "api_key_source": entry.APIKeySourceLabel(),
			"thinking": entry.Thinking, "effort": config.EffectiveEffort(entry),
			"supported_efforts":  entry.SupportedEfforts,
			"reasoning_protocol": config.ReasoningProtocolForEntry(entry),
			"max_output_tokens":  entry.MaxOutputTokens, "chat_url": entry.ChatURL,
			"headers": entry.Headers, "extra_body": entry.ExtraBody, "auth_header": entry.AuthHeader,
			"vision": config.EffectiveVision(entry), "vision_model_explicit": config.ExplicitModelVision(entry),
			"vision_detail": entry.VisionDetail, "web_search": entry.WebSearch,
			"mode": entry.ResponsesMode, "stateful": entry.ResponsesStateful,
		},
	})
}

func collectSmokeEvidence(receipt *smokeReceipt, store *state.Store, workGovernor *work.Governor, outcomeGovernor *outcome.Governor, hostReceipt host.Receipt) {
	if hostReceipt.RunID == "" {
		return
	}
	for _, id := range hostReceipt.EvidenceIDs {
		record, err := store.LoadEvidence(outcomeGovernor, workGovernor, hostReceipt.RunID, id)
		if err != nil {
			continue
		}
		if fact, ok := record.ExecutionFact(); ok {
			receipt.Facts = append(receipt.Facts, sanitizeFact(fact))
		}
		if finding, ok := record.Finding(); ok {
			finding.Detail = sanitizeSmokeText(finding.Detail, "")
			receipt.Findings = append(receipt.Findings, finding)
		}
	}
	if hostReceipt.DeliveryID != "" {
		delivery, err := store.LoadDelivery(outcomeGovernor, workGovernor, hostReceipt.RunID, hostReceipt.DeliveryID)
		if err == nil {
			receipt.CandidateHash = delivery.CandidateHash()
		}
	}
	names := map[string]struct{}{}
	for _, name := range receipt.ToolNames {
		names[name] = struct{}{}
	}
	receipt.ToolNames = receipt.ToolNames[:0]
	for _, fact := range receipt.Facts {
		if fact.ToolAction != nil {
			names[fact.ToolAction.ToolName] = struct{}{}
		}
	}
	for name := range names {
		receipt.ToolNames = append(receipt.ToolNames, name)
	}
	sort.Strings(receipt.ToolNames)
}

func sanitizeFact(fact execution.Fact) execution.Fact {
	if fact.ToolAction != nil {
		fact.ToolAction.Path = filepath.Base(fact.ToolAction.Path)
	}
	if fact.FileChange != nil {
		fact.FileChange.Path = filepath.Base(fact.FileChange.Path)
	}
	if fact.CapabilityRequest != nil && fact.CapabilityRequest.Path != "" {
		fact.CapabilityRequest.Path = filepath.Base(fact.CapabilityRequest.Path)
	}
	if fact.ToolResult != nil {
		fact.ToolResult.Error = sanitizeSmokeText(fact.ToolResult.Error, "")
	}
	if fact.ExecutionFailure != nil {
		fact.ExecutionFailure.Message = sanitizeSmokeText(fact.ExecutionFailure.Message, "")
	}
	return fact
}

func sanitizeSmokeText(value, secret string) string {
	if secret != "" {
		value = strings.ReplaceAll(value, secret, "<redacted>")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		value = strings.ReplaceAll(value, home, "<home>")
	}
	return strings.TrimSpace(value)
}

func classifySmokeFailure(err error) string {
	var authError *provider.AuthError
	if errors.As(err, &authError) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "environment"
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{"connection", "timeout", "tls", "dns", "no such host", "rate limit"} {
		if strings.Contains(message, marker) {
			return "environment"
		}
	}
	for _, marker := range []string{"tool", "arguments", "maximum turns", "candidate"} {
		if strings.Contains(message, marker) {
			return "model"
		}
	}
	return "adapter"
}

func smokeReceiptPath() string {
	if configured := strings.TrimSpace(os.Getenv("AIP_REAL_MODEL_RECEIPT")); configured != "" {
		return configured
	}
	name := "aip-clean-core-smoke-" + time.Now().UTC().Format("20060102T150405Z") + ".json"
	return filepath.Join(os.TempDir(), name)
}

func writeSmokeReceipt(path string, receipt smokeReceipt) error {
	data, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return nil
}

var (
	_ provider.ToolCallReasoningPolicy                       = (*measuredProvider)(nil)
	_ provider.ReasoningRoundTripPolicy                      = (*measuredProvider)(nil)
	_ provider.MissingToolCallReasoningWarningPolicy         = (*measuredProvider)(nil)
	_ provider.MissingToolCallReasoningWarningIdentityPolicy = (*measuredProvider)(nil)
)
