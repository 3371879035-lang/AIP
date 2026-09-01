// Package adapter connects the native AIP runtime to Reasonix controllers.
package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	udiff "github.com/aymanbagabas/go-udiff"

	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/intent"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/tool"
)

type ReasonixOptions struct {
	Model      string
	MaxSteps   int
	SessionDir string
	Budget     *BudgetMeter
	Factory    ControllerFactory
	// Runtime is populated only for the production native AIP path. It preserves
	// one continuous parent session for L1 and execution while the Host supplies
	// an isolated execution registry for each bounded task span.
	Runtime          control.RuntimePort
	ModelCallTimeout time.Duration // Optional per-role override for bounded AIP calls.
}

const (
	defaultAIPReadOnlyCallTimeout = 2 * time.Minute
	// Method work can inspect several approved repository boundaries and return
	// a structured artifact. It remains bounded, but needs more time than a
	// lightweight verifier or alignment call.
	defaultAIPMethodWorkCallTimeout = 5 * time.Minute
	// Builder work may include a complete implementation plus the first local
	// verification pass. Keep it bounded, but do not confuse a complex, scoped
	// A3 implementation with a short read-only lookup.
	defaultAIPBuilderCallTimeout = 30 * time.Minute
)

func (o ReasonixOptions) runAIPReadOnlyTurn(ctx context.Context, ctrl *control.Controller, prompt string) error {
	return o.runAIPReadOnlyTurnWithTimeout(ctx, ctrl, prompt, defaultAIPReadOnlyCallTimeout)
}

func (o ReasonixOptions) runAIPReadOnlyTurnWithTimeout(ctx context.Context, ctrl *control.Controller, prompt string, fallback time.Duration) error {
	if fallback <= 0 {
		fallback = defaultAIPReadOnlyCallTimeout
	}
	err := o.runModelCall(ctx, fallback, func(callCtx context.Context) error {
		return ctrl.RunAIPReadOnlyTurn(callCtx, prompt)
	})
	if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		ctrl.Cancel()
	}
	return err
}

func (o ReasonixOptions) runAIPMethodWorkTurn(ctx context.Context, ctrl *control.Controller, prompt string) error {
	return o.runAIPReadOnlyTurnWithTimeout(ctx, ctrl, prompt, defaultAIPMethodWorkCallTimeout)
}

func (o ReasonixOptions) runModelCall(ctx context.Context, fallback time.Duration, run func(context.Context) error) error {
	timeout := o.ModelCallTimeout
	if timeout <= 0 {
		timeout = fallback
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- run(callCtx)
	}()
	select {
	case err := <-result:
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("model-call-timeout after %s: %w", timeout, callCtx.Err())
		}
		return err
	case <-callCtx.Done():
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("model-call-timeout after %s: %w", timeout, callCtx.Err())
		}
		return callCtx.Err()
	}
}

// ControllerFactory is supplied by boot so AIP workers reuse the already
// resolved provider and cache configuration. The adapter owns orchestration,
// while boot owns construction and tool-bound workspace instances.
type ControllerFactory interface {
	NewAIPController(context.Context, string, ReasonixOptions, control.AIPRole, control.AIPPolicySpec, event.Sink) (*control.Controller, error)
}

// ParentExecutionRegistryFactory is implemented by the native Reasonix
// factory. It creates an isolated workspace registry for the parent task
// session without exposing a concrete Controller to the AIP runtime.
type ParentExecutionRegistryFactory interface {
	NewAIPExecutionRegistry(context.Context, string, control.AIPPolicySpec) (*tool.Registry, error)
	NewAIPParentRegistry(context.Context, string, control.AIPRole, control.AIPPolicySpec) (*tool.Registry, error)
}

type ReasonixWorker struct {
	Options ReasonixOptions
}

type ReasonixChecker struct {
	Options ReasonixOptions
}

type ReasonixVerifier struct{ Options ReasonixOptions }
type ReasonixCritic struct{ Options ReasonixOptions }
type ReasonixSpecChecker struct{ Options ReasonixOptions }

type IdeaBriefCandidate struct {
	Brief      contract.IdeaBrief
	CostUSD    float64
	SessionID  string
	Transcript string
}

type BudgetMeter struct {
	mu          sync.Mutex
	limit       contract.Money
	spent       contract.Money
	maxCalls    int
	calls       int
	costKnown   bool
	stopReason  string
	callRecords []ModelCallRecord
	synthetic   bool
	provider    string
	identity    ModelCallIdentity
}

// BudgetStopError identifies a Host budget decision separately from a model,
// provider, or structured-output failure. Callers may safely choose a
// deterministic no-model fallback when this is the only reason a role cannot
// continue.
type BudgetStopError struct {
	Reason  string
	message string
}

func (e *BudgetStopError) Error() string {
	if e == nil {
		return ""
	}
	return e.message
}

func newBudgetStopError(reason, message string) error {
	return &BudgetStopError{Reason: strings.TrimSpace(reason), message: message}
}

// IsBudgetStopError reports whether an error chain represents a Host-imposed
// cost or call-count stop rather than a failure returned by the model.
func IsBudgetStopError(err error) bool {
	var stop *BudgetStopError
	return errors.As(err, &stop)
}

type ModelCallIdentity struct {
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	EndpointSHA256 string `json:"endpoint_sha256,omitempty"`
	IdentitySHA256 string `json:"identity_sha256"`
}

type ModelCallRecord struct {
	Sequence         int               `json:"sequence"`
	Role             string            `json:"role"`
	SessionID        string            `json:"session_id,omitempty"`
	StartedAt        string            `json:"started_at"`
	CompletedAt      string            `json:"completed_at,omitempty"`
	Cost             contract.Money    `json:"cost"`
	TranscriptSHA256 string            `json:"transcript_sha256,omitempty"`
	OutputRecorded   bool              `json:"output_recorded"`
	Identity         ModelCallIdentity `json:"identity"`
}

type ModelCallManifest struct {
	Version      string                `json:"version"`
	Budget       contract.BudgetStatus `json:"budget"`
	Calls        []ModelCallRecord     `json:"calls"`
	Provider     string                `json:"provider,omitempty"`
	Synthetic    bool                  `json:"synthetic"`
	HasRealCalls bool                  `json:"has_real_calls"`
	Honest       bool                  `json:"honest"`
	Identity     ModelCallIdentity     `json:"identity"`
	SameIdentity bool                  `json:"same_identity"`
}

func NewBudgetMeter(maxUSD float64) *BudgetMeter {
	if maxUSD <= 0 {
		maxUSD = 0.10
	}
	return NewNativeBudgetMeter(contract.Money{Amount: maxUSD, Currency: "USD"}, 8)
}

func NewNativeBudgetMeter(limit contract.Money, maxCalls int) *BudgetMeter {
	limit.Currency = normalizeCurrency(limit.Currency)
	if limit.Amount <= 0 {
		limit.Amount = 0.10
	}
	if limit.Currency == "" {
		limit.Currency = "CNY"
	}
	if maxCalls <= 0 {
		maxCalls = 8
	}
	return &BudgetMeter{
		limit: limit, spent: contract.Money{Currency: limit.Currency},
		maxCalls: maxCalls, costKnown: true,
	}
}

// Restore resumes the same Host-owned budget ledger after a paused Run is
// reopened. A missing call manifest is represented honestly by retaining the
// aggregate counters with costKnown=false; it is never repaired by inventing
// historical model calls.
func (b *BudgetMeter) Restore(status contract.BudgetStatus, manifest *ModelCallManifest) error {
	if b == nil {
		return errors.New("AIP budget meter is required for restore")
	}
	records := []ModelCallRecord(nil)
	provider := ""
	synthetic := false
	if manifest != nil {
		if manifest.Version != "aip.model-calls/v2" {
			return errors.New("unsupported AIP model call manifest version")
		}
		status = manifest.Budget
		records = append(records, manifest.Calls...)
		provider = strings.TrimSpace(manifest.Provider)
		synthetic = manifest.Synthetic
	}
	status.Limit.Currency = normalizeCurrency(status.Limit.Currency)
	status.Spent.Currency = normalizeCurrency(status.Spent.Currency)
	if status.Limit.Amount <= 0 || status.MaxCalls <= 0 || status.Calls < 0 || status.Calls > status.MaxCalls {
		return errors.New("invalid persisted AIP budget bounds")
	}
	if status.Limit.Currency == "" || status.Spent.Currency != status.Limit.Currency || status.Spent.Amount < 0 {
		return errors.New("invalid persisted AIP budget currency")
	}
	if len(records) > status.Calls {
		return errors.New("persisted AIP model calls exceed the budget counter")
	}
	for index, record := range records {
		if record.Sequence != index+1 {
			return errors.New("invalid persisted AIP model call sequence")
		}
		if b.identity.IdentitySHA256 != "" && record.Identity.IdentitySHA256 != "" && record.Identity.IdentitySHA256 != b.identity.IdentitySHA256 {
			return errors.New("persisted AIP model identity does not match the resumed runtime")
		}
	}
	if manifest != nil && manifest.Identity.IdentitySHA256 != "" && b.identity.IdentitySHA256 != "" && manifest.Identity.IdentitySHA256 != b.identity.IdentitySHA256 {
		return errors.New("persisted AIP model identity does not match the resumed runtime")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.limit = status.Limit
	b.spent = status.Spent
	b.maxCalls = status.MaxCalls
	b.calls = status.Calls
	b.costKnown = status.CostKnown && len(records) == status.Calls
	b.stopReason = strings.TrimSpace(status.StopReason)
	b.callRecords = records
	b.provider = provider
	b.synthetic = synthetic
	return nil
}

func (b *BudgetMeter) BeginCall() error {
	return b.BeginRoleCall("unspecified", "")
}

func (b *BudgetMeter) MarkSynthetic(provider string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.synthetic = true
	b.provider = strings.TrimSpace(provider)
}

// SetModelIdentity freezes the provider/model/endpoint configuration used by
// every role call in this run. The endpoint itself is not persisted; its hash
// is sufficient to prove that isolated role sessions used one configured
// endpoint without exposing a private gateway URL.
func (b *BudgetMeter) SetModelIdentity(provider, model, endpoint string) error {
	if b == nil {
		return nil
	}
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if provider == "" || model == "" {
		return errors.New("AIP model identity requires provider and model")
	}
	endpointHash := ""
	if endpoint != "" {
		endpointHash, _ = contract.SHA256(endpoint)
	}
	identityHash, err := contract.SHA256(provider + "\n" + model + "\n" + endpointHash)
	if err != nil {
		return err
	}
	identity := ModelCallIdentity{Provider: provider, Model: model, EndpointSHA256: endpointHash, IdentitySHA256: identityHash}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls != 0 {
		return errors.New("AIP model identity cannot change after calls begin")
	}
	if b.identity.IdentitySHA256 != "" && b.identity.IdentitySHA256 != identity.IdentitySHA256 {
		return errors.New("AIP model identity is already frozen")
	}
	b.identity = identity
	return nil
}

func (b *BudgetMeter) BeginRoleCall(role, sessionID string) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopReason != "" {
		return newBudgetStopError(b.stopReason, "AIP budget stopped: "+b.stopReason)
	}
	if b.calls >= b.maxCalls {
		b.stopReason = "model-call-limit"
		return newBudgetStopError(b.stopReason, "AIP model call limit exhausted")
	}
	if b.spent.Amount >= b.limit.Amount {
		b.stopReason = "budget-exhausted"
		return newBudgetStopError(b.stopReason, "AIP money budget exhausted")
	}
	b.calls++
	b.callRecords = append(b.callRecords, ModelCallRecord{
		Sequence: b.calls, Role: strings.TrimSpace(role), SessionID: strings.TrimSpace(sessionID),
		StartedAt: time.Now().UTC().Format(time.RFC3339Nano), Cost: contract.Money{Currency: b.limit.Currency},
		Identity: b.identity,
	})
	return nil
}

func (b *BudgetMeter) AddMoney(cost contract.Money) error {
	return b.addCallMoney("", cost)
}

// AddCallMoney assigns provider cost to the role call that owns sessionID.
// Parallel read-only work packages can finish out of order, so assigning cost
// to the most recently started call would corrupt per-role audit receipts.
func (b *BudgetMeter) AddCallMoney(sessionID string, cost contract.Money) error {
	return b.addCallMoney(strings.TrimSpace(sessionID), cost)
}

func (b *BudgetMeter) addCallMoney(sessionID string, cost contract.Money) error {
	if b == nil {
		return nil
	}
	cost.Currency = normalizeCurrency(cost.Currency)
	b.mu.Lock()
	defer b.mu.Unlock()
	recordIndex := len(b.callRecords) - 1
	if sessionID != "" {
		recordIndex = -1
		for index := len(b.callRecords) - 1; index >= 0; index-- {
			if b.callRecords[index].SessionID == sessionID {
				recordIndex = index
				break
			}
		}
		if recordIndex < 0 {
			return fmt.Errorf("AIP model call session %q is not registered", sessionID)
		}
	}
	if cost.Currency == "" {
		b.costKnown = false
		if recordIndex >= 0 {
			b.callRecords[recordIndex].Cost = contract.Money{}
		}
		return nil
	}
	if recordIndex >= 0 {
		// Preserve the provider's reported amount even when it cannot be added
		// to the host budget. A zero CNY record would falsely suggest a free
		// call and makes the accounting failure impossible to audit.
		b.callRecords[recordIndex].Cost = cost
	}
	if cost.Currency != b.limit.Currency {
		b.costKnown = false
		b.stopReason = "currency-mismatch"
		return fmt.Errorf("provider cost currency %s does not match budget currency %s", cost.Currency, b.limit.Currency)
	}
	if cost.Amount > 0 {
		b.spent.Amount += cost.Amount
	}
	if b.spent.Amount >= b.limit.Amount {
		b.stopReason = "budget-exhausted"
	}
	return nil
}

func (b *BudgetMeter) CompleteCall(sessionID, transcript string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.callRecords) - 1; i >= 0; i-- {
		record := &b.callRecords[i]
		if record.CompletedAt != "" || strings.TrimSpace(sessionID) != "" && record.SessionID != strings.TrimSpace(sessionID) {
			continue
		}
		record.CompletedAt = time.Now().UTC().Format(time.RFC3339Nano)
		record.OutputRecorded = strings.TrimSpace(transcript) != ""
		if record.OutputRecorded {
			record.TranscriptSHA256, _ = contract.SHA256(transcript)
		}
		return
	}
}

func (b *BudgetMeter) CallManifest() ModelCallManifest {
	if b == nil {
		return ModelCallManifest{Version: "aip.model-calls/v2", Honest: true}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	status := contract.BudgetStatus{
		Limit: b.limit, Spent: b.spent, Calls: b.calls, MaxCalls: b.maxCalls,
		CostKnown: b.costKnown, StopReason: b.stopReason,
	}
	records := append([]ModelCallRecord(nil), b.callRecords...)
	sameIdentity := b.identity.IdentitySHA256 != ""
	for _, record := range records {
		if record.Identity.IdentitySHA256 != b.identity.IdentitySHA256 {
			sameIdentity = false
			break
		}
	}
	return ModelCallManifest{
		Version: "aip.model-calls/v2", Budget: status, Calls: records,
		Provider: b.provider, Synthetic: b.synthetic,
		HasRealCalls: len(records) > 0 && !b.synthetic, Honest: status.Calls == len(records),
		Identity: b.identity, SameIdentity: sameIdentity,
	}
}

func (b *BudgetMeter) Add(cost float64) {
	if b == nil {
		return
	}
	_ = b.AddMoney(contract.Money{Amount: cost, Currency: b.limit.Currency})
}

func (b *BudgetMeter) Spent() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spent.Amount
}

func (b *BudgetMeter) CanStart() bool {
	return b.StartError() == nil
}

// StartError reports the real reason that the host will not start another
// model call. It is intentionally non-mutating so only BeginRoleCall owns the
// transition into a terminal budget state.
func (b *BudgetMeter) StartError() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopReason != "" {
		return newBudgetStopError(b.stopReason, "AIP budget stopped: "+b.stopReason)
	}
	if b.calls >= b.maxCalls {
		return newBudgetStopError("model-call-limit", "AIP model call limit exhausted")
	}
	if b.spent.Amount >= b.limit.Amount {
		return newBudgetStopError("budget-exhausted", "AIP money budget exhausted")
	}
	return nil
}

func (b *BudgetMeter) Status() contract.BudgetStatus {
	if b == nil {
		return contract.BudgetStatus{CostKnown: false}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return contract.BudgetStatus{
		Limit: b.limit, Spent: b.spent, Calls: b.calls, MaxCalls: b.maxCalls,
		CostKnown: b.costKnown, StopReason: b.stopReason,
	}
}

func (w *ReasonixWorker) Execute(ctx context.Context, request aipruntime.WorkerRequest) (aipruntime.WorkerResult, error) {
	if w.Options.Runtime == nil {
		return aipruntime.WorkerResult{}, errors.New("AIP parent task runtime is required; independent Builder sessions are disabled")
	}
	if w.Options.Budget != nil {
		if err := w.Options.Budget.StartError(); err != nil {
			return aipruntime.WorkerResult{}, fmt.Errorf("AIP cannot start worker call: %w", err)
		}
	}
	policy, err := workerPolicy(request)
	if err != nil {
		return aipruntime.WorkerResult{}, err
	}
	prompt, err := workerPrompt(request)
	if err != nil {
		return aipruntime.WorkerResult{}, err
	}
	return w.executeWithRuntime(ctx, request, policy, prompt)
}

// executeWithRuntime keeps L1 and implementation in one continuous AIP
// conversation. The task-scoped tool registry remains rooted in the
// isolated candidate workspace, so continuity never grants broader authority.
func (w *ReasonixWorker) executeWithRuntime(ctx context.Context, request aipruntime.WorkerRequest, policy control.AIPPolicySpec, prompt string) (aipruntime.WorkerResult, error) {
	factory, ok := w.Options.Factory.(ParentExecutionRegistryFactory)
	if !ok {
		return aipruntime.WorkerResult{}, errors.New("AIP parent task execution requires a native isolated registry factory")
	}
	registry, err := factory.NewAIPExecutionRegistry(ctx, request.WorkspaceRoot, policy)
	if err != nil {
		return aipruntime.WorkerResult{}, err
	}
	runtimePort := w.Options.Runtime
	sessionID := runtimePort.SessionID()
	if w.Options.Budget != nil {
		if err := w.Options.Budget.BeginRoleCall("agent-execution", sessionID); err != nil {
			return aipruntime.WorkerResult{}, err
		}
	}
	var result control.TaskSpanResult
	runErr := w.Options.runModelCall(ctx, defaultAIPBuilderCallTimeout, func(callCtx context.Context) error {
		var executeErr error
		result, executeErr = runtimePort.RunTaskSpan(callCtx, control.TaskSpanExecute, control.TaskSpanRequest{
			Prompt: prompt, WorkspaceRoot: request.WorkspaceRoot, Registry: registry, Policy: policy,
		})
		return executeErr
	})
	if w.Options.Budget != nil {
		w.Options.Budget.CompleteCall(sessionID, result.Transcript)
		if err := w.Options.Budget.AddMoney(result.Cost); err != nil && runErr == nil {
			runErr = err
		}
	}
	workerResult := aipruntime.WorkerResult{
		Text: result.Response, SessionID: result.SessionID, CallID: fmt.Sprintf("parent-agent-attempt-%d", request.Attempt),
		CostUSD: legacyUSDCost(result.Cost), Cost: result.Cost, Transcript: result.Transcript,
	}
	if runErr != nil {
		return workerResult, runErr
	}
	return workerResult, nil
}

func (c *ReasonixChecker) Review(ctx context.Context, input checker.Input) (contract.CheckReview, error) {
	if c.Options.Budget != nil {
		if err := c.Options.Budget.StartError(); err != nil {
			return contract.CheckReview{}, fmt.Errorf("AIP cannot start checker call: %w", err)
		}
	}
	sink := &captureSink{}
	root := input.Scope.ProjectRoot
	policy := checkerPolicy(input)
	ctrl, err := buildController(ctx, root, c.Options, control.AIPRoleChecker, policy, sink)
	if err != nil {
		return contract.CheckReview{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := c.Options.Budget.BeginRoleCall("checker", ctrl.SessionPath()); err != nil {
		return contract.CheckReview{}, err
	}
	defer func() { c.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	if err := c.Options.runAIPReadOnlyTurn(ctx, ctrl, checker.BuildPrompt(input)+checkerOutputContract); err != nil {
		_ = c.Options.Budget.AddMoney(sink.Money())
		return contract.CheckReview{
			ActualSessionID: ctrl.SessionPath(), RawResponse: sink.LastMessage(), Transcript: sink.JSONL(),
			Cost: sink.Money(),
		}, err
	}
	if err := c.Options.Budget.AddMoney(sink.Money()); err != nil {
		return contract.CheckReview{
			ActualSessionID: ctrl.SessionPath(), RawResponse: sink.LastMessage(), Transcript: sink.JSONL(), Cost: sink.Money(),
		}, err
	}
	rawResponse := sink.LastMessage()
	transcript := sink.JSONL()
	money := sink.Money()
	actualSessionID := ctrl.SessionPath()
	result, err := parseCheckResult(rawResponse, input.CheckerSessionID, input.CallID, input.Phase)
	if err != nil {
		original, originalErr := parseCheckResultLenient(rawResponse, input.CheckerSessionID, input.CallID, input.Phase)
		repaired, repairSession, repairTranscript, repairMoney, repairErr := c.repairResult(ctx, input, policy, rawResponse, err)
		transcript += repairTranscript
		money = addMoney(money, repairMoney)
		if repairErr == nil && originalErr == nil && !sameCheckerSemantics(original, repaired) {
			repairErr = errors.New("checker format repair changed a recognized verdict, finding, or evidence reference")
		}
		if repairErr != nil {
			result = contract.CheckResult{
				Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID,
				Phase: input.Phase, Verdict: "needs_human_review", StopReason: "checker-invalid-output",
				Findings: []contract.CheckFinding{{ID: "checker-output", Severity: "warning", Summary: repairErr.Error(), Reproducible: false}},
			}
		} else {
			result = repaired
			actualSessionID = repairSession
		}
	}
	return contract.CheckReview{
		Result: result, ActualSessionID: actualSessionID, RawResponse: rawResponse,
		Transcript: transcript, Cost: money,
	}, nil
}

func (c *ReasonixChecker) repairResult(ctx context.Context, input checker.Input, policy control.AIPPolicySpec, invalidOutput string, parseErr error) (contract.CheckResult, string, string, contract.Money, error) {
	if c.Options.Budget != nil {
		if err := c.Options.Budget.StartError(); err != nil {
			return contract.CheckResult{}, "", "", contract.Money{}, fmt.Errorf("AIP cannot start checker format repair: %w", err)
		}
	}
	sink := &captureSink{}
	ctrl, err := buildController(ctx, input.Scope.ProjectRoot, c.Options, control.AIPRoleChecker, policy, sink)
	if err != nil {
		return contract.CheckResult{}, "", "", contract.Money{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := c.Options.Budget.BeginRoleCall("checker-format-repair", ctrl.SessionPath()); err != nil {
		return contract.CheckResult{}, ctrl.SessionPath(), sink.JSONL(), sink.Money(), err
	}
	defer func() { c.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	prompt := checkerRepairPrompt(input, invalidOutput, parseErr.Error())
	if err := c.Options.runAIPReadOnlyTurn(ctx, ctrl, prompt); err != nil {
		_ = c.Options.Budget.AddMoney(sink.Money())
		return contract.CheckResult{}, ctrl.SessionPath(), sink.JSONL(), sink.Money(), err
	}
	if err := c.Options.Budget.AddMoney(sink.Money()); err != nil {
		return contract.CheckResult{}, ctrl.SessionPath(), sink.JSONL(), sink.Money(), err
	}
	result, err := parseCheckResult(sink.LastMessage(), input.CheckerSessionID, input.CallID, input.Phase)
	return result, ctrl.SessionPath(), sink.JSONL(), sink.Money(), err
}

func (v *ReasonixVerifier) Prepare(ctx context.Context, input aipruntime.VerifierInput) (aipruntime.VerifierResult, error) {
	if v.Options.Budget != nil {
		if err := v.Options.Budget.StartError(); err != nil {
			return aipruntime.VerifierResult{}, fmt.Errorf("AIP cannot start verifier call: %w", err)
		}
	}
	sink := &captureSink{}
	policy := control.AIPPolicySpec{ReadPaths: append(append([]string{}, input.Scope.ReadPaths...), input.Scope.WritePaths...), ReadOnly: true}
	ctrl, err := buildController(ctx, input.Scope.ProjectRoot, v.Options, control.AIPRoleVerifier, policy, sink)
	if err != nil {
		return aipruntime.VerifierResult{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := v.Options.Budget.BeginRoleCall("verifier", ctrl.SessionPath()); err != nil {
		return aipruntime.VerifierResult{}, err
	}
	defer func() { v.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	prompt, err := verifierPrompt(input)
	if err != nil {
		return aipruntime.VerifierResult{}, err
	}
	if err := v.Options.runAIPReadOnlyTurn(ctx, ctrl, prompt); err != nil {
		_ = v.Options.Budget.AddMoney(sink.Money())
		return aipruntime.VerifierResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	_ = v.Options.Budget.AddMoney(sink.Money())
	transcript := sink.JSONL()
	sessionID := ctrl.SessionPath()
	candidate, candidateText, candidateErr := parseVerifierCandidateMessages(sink.Messages())
	parsedCandidate := candidateErr == nil
	if candidateErr == nil {
		candidate, candidateErr = materializeVerifierPublicTestSource(input, candidate)
	}
	if candidateErr == nil {
		candidate = normalizeVerifierCandidate(input, candidate)
		candidateErr = validateVerifierCandidate(input, candidate)
		if candidateErr == nil {
			candidateErr = preflightVerifierPublicTestPatch(input, candidate)
		}
	}
	if candidateErr != nil {
		original := candidate
		allowPublicPatchReplacement := verifierRepairMayReplacePublicArtifact(parsedCandidate, candidateErr)
		repaired, repairSession, repairTranscript, repairErr := v.repairCandidate(ctx, input, policy, candidateText, candidateErr, allowPublicPatchReplacement)
		transcript += repairTranscript
		if repairErr != nil {
			return aipruntime.VerifierResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("verifier contract repair failed after %v: %w", candidateErr, repairErr)
		}
		if parsedCandidate {
			if err := validateVerifierRepairPreservesAuthority(original, repaired, allowPublicPatchReplacement); err != nil {
				return aipruntime.VerifierResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("verifier contract repair changed frozen authority: %w", err)
			}
		}
		if err := validateVerifierCandidate(input, repaired); err != nil {
			return aipruntime.VerifierResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("verifier contract repair remained invalid: %w", err)
		}
		if err := preflightVerifierPublicTestPatch(input, repaired); err != nil {
			return aipruntime.VerifierResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("verifier contract repair produced an unappliable public test patch: %w", err)
		}
		candidate = repaired
		sessionID = repairSession
	}
	commandID, err := verifierCandidateCommandID(input, candidate)
	if err != nil {
		return aipruntime.VerifierResult{SessionID: sessionID, Transcript: transcript}, err
	}
	return aipruntime.VerifierResult{Plan: contract.AcceptancePlan{
		IntentID: input.Intent.ID, Mode: candidate.Mode, CommandID: commandID,
		Cases: candidate.Cases, InteractionCases: candidate.InteractionCases,
		ObservationPlans:      candidate.ObservationPlans,
		PublicTestPatchSHA256: hashText(candidate.PublicTestPatch), Frozen: true,
	}, SessionID: sessionID, Transcript: transcript, PublicPatch: []byte(candidate.PublicTestPatch)}, nil
}

func verifierRepairMayReplacePublicArtifact(parsedCandidate bool, candidateErr error) bool {
	// A parse failure did not produce a candidate whose test artifact could be
	// frozen. The repair session may reconstruct that missing representation,
	// but only inside the already-approved test paths and confirmed intent.
	return !parsedCandidate || isVerifierPublicArtifactRepairError(candidateErr)
}

func (v *ReasonixVerifier) repairCandidate(ctx context.Context, input aipruntime.VerifierInput, policy control.AIPPolicySpec, invalidOutput string, parseErr error, allowPublicPatchReplacement bool) (verifierCandidate, string, string, error) {
	if v.Options.Budget != nil {
		if err := v.Options.Budget.StartError(); err != nil {
			return verifierCandidate{}, "", "", fmt.Errorf("AIP cannot start verifier format repair: %w", err)
		}
	}
	sink := &captureSink{}
	ctrl, err := buildController(ctx, input.Scope.ProjectRoot, v.Options, control.AIPRoleVerifier, policy, sink)
	if err != nil {
		return verifierCandidate{}, "", "", err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := v.Options.Budget.BeginRoleCall("verifier-format-repair", ctrl.SessionPath()); err != nil {
		return verifierCandidate{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	defer func() { v.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	prompt, err := verifierRepairPrompt(input, invalidOutput, parseErr.Error(), allowPublicPatchReplacement)
	if err != nil {
		return verifierCandidate{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	if err := v.Options.runAIPReadOnlyTurn(ctx, ctrl, prompt); err != nil {
		_ = v.Options.Budget.AddMoney(sink.Money())
		return verifierCandidate{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	_ = v.Options.Budget.AddMoney(sink.Money())
	candidate, _, err := parseVerifierCandidateMessages(sink.Messages())
	if err != nil {
		return verifierCandidate{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	candidate, err = materializeVerifierPublicTestSource(input, candidate)
	if err != nil {
		return verifierCandidate{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	return normalizeVerifierCandidate(input, candidate), ctrl.SessionPath(), sink.JSONL(), nil
}

func (c *ReasonixCritic) Review(ctx context.Context, input aipruntime.CriticInput) (aipruntime.CriticResult, error) {
	if c.Options.Budget != nil {
		if err := c.Options.Budget.StartError(); err != nil {
			return aipruntime.CriticResult{}, fmt.Errorf("AIP cannot start critic call: %w", err)
		}
	}
	sink := &captureSink{}
	policy := checkerPolicy(checker.Input{Scope: input.Scope})
	ctrl, err := buildController(ctx, input.Scope.ProjectRoot, c.Options, control.AIPRoleCritic, policy, sink)
	if err != nil {
		return aipruntime.CriticResult{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := c.Options.Budget.BeginRoleCall("critic", ctrl.SessionPath()); err != nil {
		return aipruntime.CriticResult{}, err
	}
	defer func() { c.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	if err := c.Options.runAIPReadOnlyTurn(ctx, ctrl, criticPrompt(input)); err != nil {
		_ = c.Options.Budget.AddMoney(sink.Money())
		return aipruntime.CriticResult{}, err
	}
	_ = c.Options.Budget.AddMoney(sink.Money())
	transcript := sink.JSONL()
	sessionID := ctrl.SessionPath()
	candidate, candidateErr := parseCriticCandidate(sink.LastMessage())
	parsedCandidate := candidateErr == nil
	if candidateErr == nil {
		candidate, candidateErr = materializeCriticHiddenTestSource(input, candidate)
	}
	if candidateErr == nil {
		candidateErr = validateCriticCandidate(input, candidate)
	}
	candidate, candidateErr = restoreCriticCandidateIfPossible(input, candidate, candidateErr, parsedCandidate)
	if candidateErr != nil {
		original := candidate
		repaired, repairSession, repairTranscript, repairErr := c.repairCandidate(ctx, input, policy, sink.LastMessage(), candidateErr)
		transcript += repairTranscript
		if repairErr == nil && parsedCandidate {
			repairErr = validateCriticContractRepairPreservesCounterexample(input, original, repaired)
		}
		if repairErr == nil {
			repaired, repairErr = materializeCriticHiddenTestSource(input, repaired)
		}
		if repairErr == nil {
			repairErr = validateCriticCandidate(input, repaired)
		}
		if repairErr != nil {
			if errors.Is(candidateErr, aipruntime.ErrAcceptanceCriticInconclusive) && errors.Is(repairErr, aipruntime.ErrAcceptanceCriticInconclusive) {
				return aipruntime.CriticResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("%w: initial and repaired Critic outputs lacked a counterexample or no-gap reason", aipruntime.ErrAcceptanceCriticInconclusive)
			}
			return aipruntime.CriticResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("critic contract repair failed after %v: %w", candidateErr, repairErr)
		}
		candidate = repaired
		sessionID = repairSession
	}
	findings := []string{}
	if candidate.NoGapReason != "" {
		findings = append(findings, candidate.NoGapReason)
	}
	// Reproducible remains false until the Harness applies and runs the hidden
	// overlay in its independent validation copy.
	return aipruntime.CriticResult{Cases: candidate.Cases, InteractionCases: candidate.InteractionCases, HiddenPatch: []byte(candidate.HiddenTestPatch), SessionID: sessionID, Transcript: transcript, Findings: findings, Reproducible: false}, nil
}

func (c *ReasonixCritic) RepairPatch(ctx context.Context, input aipruntime.CriticInput, invalid aipruntime.CriticResult, validationError string) (aipruntime.CriticResult, error) {
	if c.Options.Budget != nil {
		if err := c.Options.Budget.StartError(); err != nil {
			return aipruntime.CriticResult{}, fmt.Errorf("AIP cannot start critic patch repair: %w", err)
		}
	}
	sink := &captureSink{}
	policy := checkerPolicy(checker.Input{Scope: input.Scope})
	ctrl, err := buildController(ctx, input.Scope.ProjectRoot, c.Options, control.AIPRoleCritic, policy, sink)
	if err != nil {
		return aipruntime.CriticResult{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := c.Options.Budget.BeginRoleCall("critic-patch-repair", ctrl.SessionPath()); err != nil {
		return aipruntime.CriticResult{}, err
	}
	defer func() { c.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	if err := c.Options.runAIPReadOnlyTurn(ctx, ctrl, criticPatchRepairPrompt(input, invalid, validationError)); err != nil {
		_ = c.Options.Budget.AddMoney(sink.Money())
		return aipruntime.CriticResult{}, err
	}
	_ = c.Options.Budget.AddMoney(sink.Money())
	candidate, err := parseCriticCandidate(sink.LastMessage())
	if err != nil {
		return aipruntime.CriticResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	candidate, err = materializeCriticHiddenTestSource(input, candidate)
	if err != nil {
		return aipruntime.CriticResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	return aipruntime.CriticResult{
		Cases: candidate.Cases, InteractionCases: candidate.InteractionCases,
		HiddenPatch: []byte(candidate.HiddenTestPatch), SessionID: ctrl.SessionPath(), Transcript: sink.JSONL(),
	}, nil
}

func (c *ReasonixCritic) repairCandidate(ctx context.Context, input aipruntime.CriticInput, policy control.AIPPolicySpec, invalidOutput string, parseErr error) (criticCandidate, string, string, error) {
	if c.Options.Budget != nil {
		if err := c.Options.Budget.StartError(); err != nil {
			return criticCandidate{}, "", "", fmt.Errorf("AIP cannot start critic format repair: %w", err)
		}
	}
	sink := &captureSink{}
	ctrl, err := buildController(ctx, input.Scope.ProjectRoot, c.Options, control.AIPRoleCritic, policy, sink)
	if err != nil {
		return criticCandidate{}, "", "", err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := c.Options.Budget.BeginRoleCall("critic-format-repair", ctrl.SessionPath()); err != nil {
		return criticCandidate{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	defer func() { c.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	if err := c.Options.runAIPReadOnlyTurn(ctx, ctrl, criticRepairPrompt(input, invalidOutput, parseErr.Error())); err != nil {
		_ = c.Options.Budget.AddMoney(sink.Money())
		return criticCandidate{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	_ = c.Options.Budget.AddMoney(sink.Money())
	candidate, err := parseCriticCandidate(sink.LastMessage())
	return candidate, ctrl.SessionPath(), sink.JSONL(), err
}

func AlignIdeaBrief(ctx context.Context, request, workspaceRoot string, evidencePaths []string, options ReasonixOptions) (IdeaBriefCandidate, error) {
	return alignIdeaBrief(ctx, request, workspaceRoot, evidencePaths, nil, nil, options)
}

func AlignIdeaBriefWithReflection(ctx context.Context, request, workspaceRoot string, evidencePaths []string, advisory *reflection.Report, options ReasonixOptions) (IdeaBriefCandidate, error) {
	return alignIdeaBrief(ctx, request, workspaceRoot, evidencePaths, nil, advisory, options)
}

// AlignIdeaBriefWithAdditionalEvidenceLabels gives the Aligner explicit
// non-file evidence labels, such as a typed user correction. Labels appear in
// the structured response contract but never become read paths or tool grants.
func AlignIdeaBriefWithAdditionalEvidenceLabels(ctx context.Context, request, workspaceRoot string, evidencePaths, additionalLabels []string, options ReasonixOptions) (IdeaBriefCandidate, error) {
	return alignIdeaBrief(ctx, request, workspaceRoot, evidencePaths, additionalLabels, nil, options)
}

// RepairIdeaBriefFromSpecCheck gives the Aligner one bounded opportunity to
// correct a semantic-transfer defect found by the independent SpecChecker.
// The candidate remains advisory until a fresh SpecChecker session passes it.
func RepairIdeaBriefFromSpecCheck(ctx context.Context, request, workspaceRoot string, evidencePaths []string, frame semantic.MeaningFrame, check semantic.SpecCheckResult, options ReasonixOptions) (IdeaBriefCandidate, error) {
	if options.Budget != nil {
		if err := options.Budget.StartError(); err != nil {
			return IdeaBriefCandidate{}, fmt.Errorf("AIP cannot start semantic repair call: %w", err)
		}
	}
	policy := alignmentPolicy(evidencePaths)
	prompt, err := semanticRepairPrompt(request, evidencePaths, frame, check)
	if err != nil {
		return IdeaBriefCandidate{}, err
	}
	if options.Runtime != nil {
		result, runErr := options.readOnlyResult(ctx, workspaceRoot, control.AIPRoleAligner, "aligner-semantic-repair", prompt, evidencePaths...)
		candidate := IdeaBriefCandidate{CostUSD: legacyUSDCost(contract.Money{}), SessionID: result.SessionID, Transcript: result.Transcript}
		if runErr != nil {
			return candidate, runErr
		}
		brief, parseErr := parseIdeaBrief(result.Output, request)
		if parseErr != nil {
			return candidate, parseErr
		}
		brief, parseErr = normalizeIdeaBriefEvidence(brief, evidencePaths)
		if parseErr != nil {
			return candidate, parseErr
		}
		candidate.Brief = brief
		return candidate, nil
	}
	sink := &captureSink{}
	ctrl, err := buildController(ctx, workspaceRoot, options, control.AIPRoleAligner, policy, sink)
	if err != nil {
		return IdeaBriefCandidate{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := options.Budget.BeginRoleCall("aligner-semantic-repair", ctrl.SessionPath()); err != nil {
		return IdeaBriefCandidate{}, err
	}
	defer func() { options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	if err := options.runAIPReadOnlyTurn(ctx, ctrl, prompt); err != nil {
		money := sink.Money()
		_ = options.Budget.AddMoney(money)
		return IdeaBriefCandidate{CostUSD: legacyUSDCost(money), SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	money := sink.Money()
	if err := options.Budget.AddMoney(money); err != nil {
		return IdeaBriefCandidate{CostUSD: legacyUSDCost(money), SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	brief, err := parseIdeaBrief(sink.LastMessage(), request)
	if err != nil {
		return IdeaBriefCandidate{CostUSD: legacyUSDCost(money), SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	brief, err = normalizeIdeaBriefEvidence(brief, evidencePaths)
	if err != nil {
		return IdeaBriefCandidate{CostUSD: legacyUSDCost(money), SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	return IdeaBriefCandidate{Brief: brief, CostUSD: legacyUSDCost(money), SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, nil
}

func alignIdeaBrief(ctx context.Context, request, workspaceRoot string, evidencePaths, additionalLabels []string, advisory *reflection.Report, options ReasonixOptions) (IdeaBriefCandidate, error) {
	if options.Budget != nil {
		if err := options.Budget.StartError(); err != nil {
			return IdeaBriefCandidate{}, fmt.Errorf("AIP cannot start alignment call: %w", err)
		}
	}
	evidenceLabels := contract.NormalizeStrings(append(append([]string{}, evidencePaths...), additionalLabels...))
	result, err := runStructuredRoleWithReceipt(ctx, structuredRoleCall[contract.IdeaBrief]{
		Options: options, Workspace: workspaceRoot, Role: control.AIPRoleAligner,
		Label: "aligner", RepairLabel: "aligner-format-repair", ContractName: "Idea Brief",
		Prompt: alignmentPrompt(request, evidenceLabels, advisory), ReadPaths: evidencePaths,
		Parse: func(raw string) (contract.IdeaBrief, error) {
			brief, err := parseIdeaBrief(raw, request)
			if err != nil {
				return contract.IdeaBrief{}, err
			}
			return normalizeIdeaBriefEvidence(brief, evidenceLabels)
		},
		ShouldRepair: func(err error) bool {
			return errors.Is(err, ErrIdeaBriefFormat)
		},
		RepairPrompt: func(raw string, parseErr error) (string, error) {
			return alignmentFormatRepairPrompt(request, evidenceLabels, raw, parseErr.Error())
		},
	})
	if err != nil {
		return IdeaBriefCandidate{SessionID: result.SessionID, Transcript: result.Transcript}, err
	}
	return IdeaBriefCandidate{Brief: result.Value, SessionID: result.SessionID, Transcript: result.Transcript}, nil
}

func validateIdeaBriefEvidence(brief contract.IdeaBrief, allowed []string) error {
	_, err := normalizeIdeaBriefEvidence(brief, allowed)
	return err
}

func normalizeIdeaBriefEvidence(brief contract.IdeaBrief, allowed []string) (contract.IdeaBrief, error) {
	approved := map[string]bool{"source:user-request": true}
	for _, ref := range contract.NormalizeStrings(allowed) {
		approved[ref] = true
	}
	normalized := make([]string, 0, len(brief.EvidenceRefs))
	for _, ref := range contract.NormalizeStrings(brief.EvidenceRefs) {
		canonical, ok := canonicalIdeaBriefEvidenceReference(ref, approved)
		if !ok {
			return contract.IdeaBrief{}, fmt.Errorf("idea brief references evidence outside supplied context %q", ref)
		}
		normalized = append(normalized, canonical)
	}
	brief.EvidenceRefs = contract.NormalizeStrings(normalized)
	return brief, nil
}

func canonicalIdeaBriefEvidenceReference(ref string, approved map[string]bool) (string, bool) {
	candidates := []string{ref}
	if strings.HasPrefix(ref, "source:") {
		candidates = append(candidates, strings.TrimSpace(strings.TrimPrefix(ref, "source:")))
	}
	for _, candidate := range candidates {
		if approved[candidate] {
			return candidate, true
		}
		if base, ok := approvedFullWidthAnnotationBase(candidate, approved); ok {
			return base, true
		}
		if isApprovedEvidenceReference(candidate, approved) {
			return candidate, true
		}
	}
	return "", false
}

func approvedFullWidthAnnotationBase(ref string, approved map[string]bool) (string, bool) {
	annotation := strings.Index(ref, "（")
	if annotation <= 0 || !strings.HasSuffix(ref, "）") {
		return "", false
	}
	base := strings.TrimSpace(ref[:annotation])
	return base, approved[base]
}

func isApprovedEvidenceReference(ref string, approved map[string]bool) bool {
	if approved[ref] {
		return true
	}
	for path := range approved {
		if !strings.HasPrefix(ref, path) || len(ref) == len(path) {
			continue
		}
		switch ref[len(path)] {
		case ':', '#', '|', ' ', '\t', '(':
			return true
		}
	}
	return false
}

func (s *ReasonixSpecChecker) Review(ctx context.Context, frame semantic.MeaningFrame, workspaceRoot string, evidencePaths []string) (semantic.SpecCheckResult, string, error) {
	if s.Options.Budget != nil {
		if err := s.Options.Budget.StartError(); err != nil {
			return semantic.SpecCheckResult{}, "", fmt.Errorf("AIP cannot start spec checker call: %w", err)
		}
	}
	sink := &captureSink{}
	policy := alignmentPolicy(evidencePaths)
	ctrl, err := buildController(ctx, workspaceRoot, s.Options, control.AIPRoleSpecChecker, policy, sink)
	if err != nil {
		return semantic.SpecCheckResult{}, "", err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	prompt, err := specCheckerPrompt(frame)
	if err != nil {
		return semantic.SpecCheckResult{}, "", err
	}
	if err := s.Options.Budget.BeginRoleCall("spec-checker", ctrl.SessionPath()); err != nil {
		return semantic.SpecCheckResult{}, "", err
	}
	defer func() { s.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	if err := s.Options.runAIPReadOnlyTurn(ctx, ctrl, prompt); err != nil {
		money := sink.Money()
		_ = s.Options.Budget.AddMoney(money)
		return semantic.SpecCheckResult{}, sink.JSONL(), err
	}
	if err := s.Options.Budget.AddMoney(sink.Money()); err != nil {
		return semantic.SpecCheckResult{}, sink.JSONL(), err
	}
	result, err := parseSpecCheckResult(sink.LastMessage(), frame, ctrl.SessionPath())
	if err == nil {
		return result, sink.JSONL(), nil
	}
	repaired, repairTranscript, repairErr := s.repairSpecCheck(ctx, frame, workspaceRoot, sink.LastMessage(), err)
	transcript := strings.TrimSpace(sink.JSONL() + "\n" + repairTranscript)
	if repairErr != nil {
		return semantic.SpecCheckResult{}, transcript, fmt.Errorf("spec checker contract repair failed after %v: %w", err, repairErr)
	}
	return repaired, transcript, nil
}

func (s *ReasonixSpecChecker) repairSpecCheck(ctx context.Context, frame semantic.MeaningFrame, workspaceRoot, invalidOutput string, parseErr error) (semantic.SpecCheckResult, string, error) {
	if s.Options.Budget != nil {
		if err := s.Options.Budget.StartError(); err != nil {
			return semantic.SpecCheckResult{}, "", fmt.Errorf("AIP cannot start spec checker repair: %w", err)
		}
	}
	sink := &captureSink{}
	policy := control.AIPPolicySpec{ReadOnly: true}
	ctrl, err := buildController(ctx, workspaceRoot, s.Options, control.AIPRoleSpecChecker, policy, sink)
	if err != nil {
		return semantic.SpecCheckResult{}, "", err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	prompt, err := specCheckerRepairPrompt(frame, invalidOutput, parseErr.Error())
	if err != nil {
		return semantic.SpecCheckResult{}, "", err
	}
	if err := s.Options.Budget.BeginRoleCall("spec-checker-repair", ctrl.SessionPath()); err != nil {
		return semantic.SpecCheckResult{}, "", err
	}
	defer func() { s.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	if err := s.Options.runAIPReadOnlyTurn(ctx, ctrl, prompt); err != nil {
		_ = s.Options.Budget.AddMoney(sink.Money())
		return semantic.SpecCheckResult{}, sink.JSONL(), err
	}
	if err := s.Options.Budget.AddMoney(sink.Money()); err != nil {
		return semantic.SpecCheckResult{}, sink.JSONL(), err
	}
	result, err := parseSpecCheckResult(sink.LastMessage(), frame, ctrl.SessionPath())
	return result, sink.JSONL(), err
}

func legacyUSDCost(money contract.Money) float64 {
	if strings.EqualFold(strings.TrimSpace(money.Currency), "USD") {
		return money.Amount
	}
	return 0
}

func buildController(ctx context.Context, workspaceRoot string, options ReasonixOptions, role control.AIPRole, policy control.AIPPolicySpec, sink event.Sink) (*control.Controller, error) {
	if options.Factory == nil {
		return nil, errors.New("AIP controller factory is not configured")
	}
	return options.Factory.NewAIPController(ctx, workspaceRoot, options, role, policy, sink)
}

func workerPolicy(request aipruntime.WorkerRequest) (control.AIPPolicySpec, error) {
	if len(request.Program.Capabilities) != 1 {
		return control.AIPPolicySpec{}, fmt.Errorf("AIP worker requires exactly one compiled capability, got %d", len(request.Program.Capabilities))
	}
	commands := make([]string, 0, len(request.Commands))
	for _, command := range request.Commands {
		commands = append(commands, command.Command)
	}
	capability := request.Program.Capabilities[0]
	readOnly := len(capability.WritePaths)+len(capability.CreatePaths) == 0 &&
		!contract.HasAuthorityCapability(request.AuthorityEnvelope.Capabilities, contract.AuthorityWriteWorkspace) &&
		!contract.HasAuthorityCapability(request.AuthorityEnvelope.Capabilities, contract.AuthorityExternalEffect)
	return control.AIPPolicySpec{
		Authority:       request.AuthorityEnvelope,
		AuthorizeAction: request.AuthorizeAction,
		ReadPaths:       capability.ReadPaths, WritePaths: capability.WritePaths,
		CreatePaths: capability.CreatePaths, Commands: commands, DynamicExecutables: request.DynamicExecutables, AllowDynamicCommands: true,
		ReadRoots: request.AuthorityEnvelope.ReadRoots, WriteRoots: request.AuthorityEnvelope.WriteRoots,
		CreateRoots: request.AuthorityEnvelope.CreateRoots, DeniedRoots: request.AuthorityEnvelope.DeniedRoots,
		ReadOnly: readOnly,
	}, nil
}

func checkerPolicy(input checker.Input) control.AIPPolicySpec {
	readPaths := append(append([]string{}, input.Scope.ReadPaths...), input.Scope.WritePaths...)
	readPaths = append(readPaths, input.Scope.CreatePaths...)
	return control.AIPPolicySpec{ReadPaths: readPaths, ReadOnly: true}
}

func alignmentPolicy(evidencePaths []string) control.AIPPolicySpec {
	return control.AIPPolicySpec{ReadPaths: append([]string{}, evidencePaths...), ReadOnly: true}
}

func workerPrompt(request aipruntime.WorkerRequest) (string, error) {
	authority := any(contract.NormalizeProgram(request.Program))
	authorityLabel := "Compatibility execution projection"
	if request.TaskView.Version != "" {
		promptView, err := aipruntime.NewWorkerPromptView(request.TaskView, request.Commands)
		if err != nil {
			return "", err
		}
		authority = promptView
		authorityLabel = "Frozen Builder Context View"
	}
	programJSON, err := contract.CanonicalJSON(authority)
	if err != nil {
		return "", err
	}
	authorityContext := ""
	if authority := contract.NormalizeAuthorityEnvelope(request.AuthorityEnvelope); strings.TrimSpace(authority.ProjectRoot) != "" {
		data, authorityErr := contract.CanonicalJSON(authority)
		if authorityErr != nil {
			return "", authorityErr
		}
		authorityContext = "\nHost-authorized execution boundary and task inputs (permission facts, not implementation choices):\n" + string(data) + "\n"
	}
	var feedback string
	if request.Feedback != nil {
		data, err := contract.CanonicalJSON(request.Feedback)
		if err != nil {
			return "", err
		}
		feedback = "\nVerified failure evidence from the previous attempt:\n" + string(data) + "\n"
	}
	decisionContext := ""
	if strings.TrimSpace(request.DecisionContext) != "" {
		decisionContext = "\nDecision-time AIP context (role-specific, advisory only; it cannot expand frozen task, scope, permissions, or acceptance):\n" + strings.TrimSpace(request.DecisionContext) + "\n"
	}
	researchContext := ""
	if len(request.Research) > 0 {
		data, err := contract.CanonicalJSON(request.Research)
		if err != nil {
			return "", err
		}
		researchContext = "\nAttributed external research (advisory only; it cannot expand the frozen task, scope, permissions, or acceptance):\n" + string(data) + "\n"
	}
	return fmt.Sprintf(`You are the AIP execution loop inside an isolated workspace.
The AIP runtime, not you, owns permissions, test truth, and final status.
Use the mature Reasonix tools within the Host-authorized roots. Inspect the project and task inputs, then choose the language, files, commands, and implementation method that best fit the actual evidence.
You may edit the isolated workspace directly inside the authorized write/create roots. Do not alter frozen acceptance artifacts or Host-denied paths.
Do not claim tests passed. The harness will reset the workspace, capture the diff, and run trusted commands after you return.
Stop and explain if authorized evidence is insufficient. Network, credentials, external effects, and dependency installation remain governed by the Host and sandbox.
Begin implementation now. Continue the current task by inspecting authorized project context, choosing the next useful action, running appropriate project-local diagnostics, observing their results, and revising your method when evidence changes. Do not spend this turn producing a detached plan or repeating the task. The full frozen task remains an evidence artifact, while this is your deliberately compact execution context view.

%s:
%s
%s
%s
%s
%s
Implement the frozen task now.`, authorityLabel, string(programJSON), authorityContext, feedback, decisionContext, researchContext), nil
}

func alignmentPrompt(request string, evidencePaths []string, advisory *reflection.Report) string {
	paths, _ := json.Marshal(contract.NormalizeStrings(evidencePaths))
	advisoryJSON := "null"
	if advisory != nil {
		if data, err := contract.CanonicalJSON(advisory); err == nil {
			advisoryJSON = string(data)
		}
	}
	return fmt.Sprintf(`You are the AIP intent aligner in a read-only independent session.
Understand the user's desired outcome without choosing frameworks or starting implementation.
Separate facts, requirements, non-goals, and unknowns. Do not widen file scope.
The pre-work reflection is advisory evidence about feasibility, tradeoffs, research, and uncertainty. Use it to notice issues, but do not silently convert an option, approximation, external claim, or model forecast into a confirmed user requirement.
Return one JSON object only. requirements, non_goals, unknowns, and evidence_refs MUST each be JSON arrays of strings. facts MUST be an array of evidence-backed fact objects. Do not group requirements by headings and do not emit evidence reference objects.
Set run_required to true only when the work needs cross-step execution, durable progress, risk governance, or verifiable delivery. A normal answer or brief exploration does not require a Run.
Set state_change_required independently: true only when the requested outcome creates, modifies, deletes, publishes, or otherwise changes project or external state. Running read-only inspection tools does not by itself make this true.
Exact schema: {"intent_summary":"string","run_required":true,"state_change_required":true,"requirements":["string"],"non_goals":["string"],"facts":[{"id":"fact-1","statement":"string","evidence":"an available evidence path"}],"unknowns":["string"],"evidence_refs":["source:user-request or an available evidence path"]}.

User request:
%s

Available evidence path labels:
%s

Pre-work reflection:
	%s`, request, paths, advisoryJSON)
}

func alignmentFormatRepairPrompt(request string, evidencePaths []string, invalidOutput, parseError string) (string, error) {
	paths, err := contract.CanonicalJSON(contract.NormalizeStrings(evidencePaths))
	if err != nil {
		return "", err
	}
	payload, err := contract.CanonicalJSON(struct {
		ParseError    string   `json:"parse_error"`
		InvalidOutput string   `json:"invalid_output"`
		Request       string   `json:"authoritative_user_request"`
		EvidencePaths []string `json:"allowed_evidence_path_labels"`
	}{parseError, invalidOutput, request, contract.NormalizeStrings(evidencePaths)})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`You are performing one constrained AIP Idea Brief format repair in a new independent session.
Do not call tools. Preserve only user-supported intent from authoritative_user_request. Do not invent file scope, commands, frameworks, acceptance criteria, or facts.
The previous response was rejected because it did not satisfy the exact JSON contract. Flatten any grouped requirements into a single string array, and convert any evidence objects into only their exact allowed path label when possible; otherwise omit the evidence reference.
Return one JSON object only with this exact schema:
{"intent_summary":"string","run_required":true,"state_change_required":true,"requirements":["string"],"non_goals":["string"],"facts":[{"id":"fact-1","statement":"string","evidence":"exact allowed path"}],"unknowns":["string"],"evidence_refs":["source:user-request or exact allowed path"]}
Allowed evidence path labels: %s
Repair input: %s`, string(paths), string(payload)), nil
}

func semanticRepairPrompt(request string, evidencePaths []string, frame semantic.MeaningFrame, check semantic.SpecCheckResult) (string, error) {
	frame = semantic.NormalizeMeaningFrame(frame)
	frameJSON, err := contract.CanonicalJSON(frame)
	if err != nil {
		return "", err
	}
	checkJSON, err := contract.CanonicalJSON(check)
	if err != nil {
		return "", err
	}
	paths, _ := contract.CanonicalJSON(contract.NormalizeStrings(evidencePaths))
	return fmt.Sprintf(`You are the AIP intent aligner in a new read-only semantic-repair session.
The independent Specification Checker found transfer defects between the user's source request and the candidate MeaningFrame.
Repair only those omissions, inventions, or drift. This is not a request for a new user value decision.
Every retained or added requirement must be directly supported by the user request or an already recorded decision. Preserve correct constraints and remove inventions.
Do not choose frameworks, algorithms, file scope, acceptance criteria, or implementation details. Do not declare success.
Return JSON only with keys: intent_summary, run_required, state_change_required, requirements, non_goals, facts, unknowns, evidence_refs.

Authoritative user request:
%s

Current candidate MeaningFrame:
%s

Independent SpecChecker findings:
%s

Allowed evidence path labels:
%s`, request, string(frameJSON), string(checkJSON), string(paths)), nil
}

func specCheckerPrompt(frame semantic.MeaningFrame) (string, error) {
	frame = semantic.NormalizeMeaningFrame(frame)
	data, err := contract.CanonicalJSON(frame)
	if err != nil {
		return "", err
	}
	claims, sources := specCheckAuthorities(frame)
	claimJSON, _ := contract.CanonicalJSON(claims)
	sourceJSON, _ := contract.CanonicalJSON(sources)
	return fmt.Sprintf(`You are the independent AIP Specification Checker in a read-only session.
Check whether this candidate meaning preserves the user's request and recorded decisions without inventing behavior.
You may report omissions, inventions, or drift. You cannot rewrite the meaning frame, add requirements, choose technology, widen scope, or declare implementation success.
Every finding must use one exact claim_ref and one exact source_ref from the lists below. Do not annotate either value.
Project tests and symbol references are technical evidence for Verifier and Harness; they do not create a new user requirement or a value question by themselves.
Do not ask the user to choose shims, test updates, frameworks, or other implementation details. If there is no direct user-semantic omission, invention, or drift, return pass.

Return JSON only:
{"verdict":"pass|needs_input|blocked","findings":[{"id":"...","kind":"omission|invention|drift","summary":"...","claim_ref":"...","source_ref":"..."}],"evidence_refs":[]}

Exact claim_ref values: %s
Exact source_ref values: %s

Candidate MeaningFrame:
%s`, string(claimJSON), string(sourceJSON), string(data)), nil
}

func specCheckerRepairPrompt(frame semantic.MeaningFrame, invalidOutput, parseError string) (string, error) {
	frame = semantic.NormalizeMeaningFrame(frame)
	claims, sources := specCheckAuthorities(frame)
	payload, err := contract.CanonicalJSON(struct {
		ParseError    string                `json:"parse_error"`
		InvalidOutput string                `json:"invalid_output"`
		Claims        []string              `json:"exact_claim_refs"`
		Sources       []string              `json:"exact_source_refs"`
		Frame         semantic.MeaningFrame `json:"meaning_frame"`
	}{ParseError: parseError, InvalidOutput: invalidOutput, Claims: claims, Sources: sources, Frame: frame})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`You are performing one constrained AIP Specification Checker contract repair.
Do not call tools, inspect files, rewrite the MeaningFrame, add requirements, or introduce a new finding.
Preserve an original finding only when it directly identifies a user-semantic omission, invention, or drift and can use one exact claim_ref and source_ref from the supplied lists.
Remove findings based only on speculative implementation or test compatibility; Verifier and Harness own those checks.
If no valid original finding remains, return pass with an empty findings array.
Return one JSON object only using this shape:
{"verdict":"pass|needs_input|blocked","findings":[{"id":"...","kind":"omission|invention|drift","summary":"...","claim_ref":"...","source_ref":"..."}],"evidence_refs":[]}

Repair input:
%s`, string(payload)), nil
}

func specCheckAuthorities(frame semantic.MeaningFrame) ([]string, []string) {
	claims := []string{"goal", "non_goals", "privacy", "acceptance"}
	for _, requirement := range frame.Requirements {
		claims = append(claims, requirement.ID)
	}
	sources := append([]string{"source:user-request"}, frame.EvidenceRefs...)
	for _, decision := range frame.Decisions {
		sources = append(sources, "decision:"+decision.QuestionID)
	}
	return contract.NormalizeStrings(claims), contract.NormalizeStrings(sources)
}

type verifierCommand struct {
	ID      string `json:"id"`
	Command string `json:"command"`
}

func verifierCommands(input aipruntime.VerifierInput) []verifierCommand {
	commands := make([]verifierCommand, 0, len(input.Commands))
	for _, command := range input.Commands {
		commands = append(commands, verifierCommand{ID: command.ID, Command: command.Command})
	}
	return commands
}

func verifierPrompt(input aipruntime.VerifierInput) (string, error) {
	commands := verifierCommands(input)
	specification, err := contract.CanonicalJSON(struct {
		Intent                  contract.IntentDraft               `json:"intent"`
		Scope                   contract.ScopeProposal             `json:"scope"`
		Greenfield              bool                               `json:"greenfield"`
		VerificationCommands    []verifierCommand                  `json:"verification_commands"`
		AllowedTestPaths        []string                           `json:"allowed_test_paths"`
		CommandOracleIDs        []string                           `json:"command_oracle_ids,omitempty"`
		AllowedTestSources      []verifierTestSource               `json:"allowed_test_sources,omitempty"`
		ObservationCapabilities []aipruntime.ObservationCapability `json:"observation_capabilities,omitempty"`
		ObservationReferences   []aipruntime.ObservationReference  `json:"observation_references,omitempty"`
	}{Intent: input.Intent, Scope: input.Scope, Greenfield: input.Greenfield, VerificationCommands: commands, AllowedTestPaths: contract.NormalizeStrings(input.AllowedTestPaths), CommandOracleIDs: contract.NormalizeStrings(input.CommandOracleIDs), AllowedTestSources: verifierPublicTestSources(input), ObservationCapabilities: input.ObservationCapabilities, ObservationReferences: input.ObservationReferences})
	if err != nil {
		return "", err
	}
	observationGuidance := "No runtime observation capability is available; interaction_cases and observation_plans must be empty."
	if len(input.ObservationCapabilities) > 0 {
		observationGuidance = `Runtime observation is available. When it directly proves the requested user-visible behavior, use that observation as the generated failure and keep public_test_path, public_test_source, and public_test_patch empty. Do not add another language runtime, package manager, shell, temporary-file, or other runtime dependency to a public test merely to duplicate an observable UI case.`
		if verifierObservationRequired(input.ObservationCapabilities) {
			observationGuidance = `Runtime observation is required by the deterministic AIP route because this task changes user-visible UI behavior and the project declares a trusted observer. You must provide an interaction case and observation plan for every capability marked required. Set public_test_path, public_test_source, and public_test_patch to empty strings; source-level evidence cannot replace or supplement this observation.`
		}
	}
	commandOracleGuidance := "No Host-approved command oracle is available."
	if ids := contract.NormalizeStrings(input.CommandOracleIDs); len(ids) > 0 {
		commandOracleGuidance = fmt.Sprintf(`The Host proved that these command_oracle_ids fail on the greenfield baseline without directly executing a file in the frozen write/create scope: %s. You may select one of these IDs with existing_failure and leave public_test_path, public_test_source, and public_test_patch empty. This is the only greenfield route allowed without a public test artifact or runtime observation.`, strings.Join(ids, ", "))
	}
	return fmt.Sprintf(`You are the independent AIP Verifier operating before Canonical Program compilation.
You may use read-only project tools to inspect only the paths authorized by your runtime policy. Do not run commands, modify files, narrate reasoning, or self-verify. The frozen specification, authorized project evidence, approved test source, and baseline are your complete authority. Return one JSON object after inspecting enough relevant evidence to design independent acceptance.
Do not modify production code, choose implementation, or decide permissions. Use only the confirmed intent, approved evidence labels, existing tests, and real baseline results.
Every requirement ID in intent.requirements must appear in at least one behavior case, and every behavior case must reference at least one confirmed requirement ID. Do not emit generic baseline cases with an empty requirement_ids array. New or changed behavior must have positive coverage and boundary or negative coverage. Preservation, scope, signature, dependency, and non-goal constraints may be covered by a regression case without a redundant positive case. The complete plan must contain at least one positive case and at least one boundary, negative, or regression case. A case may reference multiple requirement IDs when one observable example proves them together.
Before returning, mechanically compare the complete requirement ID list with all cases. Do not omit non-functional constraints: represent scope, signature, dependency, and preservation constraints as regression cases with observable evidence.
Choose exactly one verification mode:
- generated_failure: the original baseline is green; provide a public test artifact that makes the old implementation fail.
- existing_failure: the trusted baseline already fails for the requested behavior; do not invent another test. For greenfield work, this mode is legal only for an exact command_oracle_ids entry.
- regression_only: this is explicitly behavior-preserving and the trusted baseline is green; do not replace the oracle.
When greenfield is true, the requested production files do not exist yet. A command that directly executes one of those files is not independent evidence. Unless the Host supplies an exact command_oracle_ids entry, you must use generated_failure and provide an independent public test file within allowed_test_paths. Never classify unapproved target absence as existing_failure or regression_only. The test must exercise the requested production behavior; it must not scan itself, treat its own source text as production evidence, or include itself in a forbidden-token scan.
In generated_failure mode, add only the smallest practical public test assertion whose failure directly proves the requested new or changed behavior is absent. Do not build a complete test suite, calculate exhaustive examples, or attempt to execute the test yourself. Behavior cases describe the remaining confirmed boundaries; the Harness owns actual execution and all pass-to-pass regression evidence. Do not add a preservation or regression test whose expected value differs from the observed green baseline. Regression cases describe pass-to-pass evidence owned by the Harness and must not be turned into an artificial baseline failure.
The public test must be collected and executed by the exact selected Harness command in verification_commands; set command_id to that command's ID. The selected command must prove the generated test itself: it is invalid when it still fails for the same missing runner, missing dependency, or setup reason before and after the public test is added. Match that runner's collection and discovery contract; a test in a syntax or location the selected runner does not collect is invalid.
The public test must be deterministic from the frozen inputs. Unless the confirmed intent explicitly requires the real current date or wall-clock time, do not call ambient clock APIs such as date.today, datetime.now, time.time, Date.now, Instant.now, System.currentTimeMillis, or Get-Date. Use literal boundary dates, the production API's existing injectable reference date or clock, or another frozen input instead.
The public diff may touch only allowed_test_paths and must never contain hidden tests.
Prefer public_test_path plus public_test_source whenever the test source can be returned completely. For an existing file, return the complete resulting file based on allowed_test_sources; for an approved greenfield test path, return the complete new file. The Host will mechanically generate the diff, so leave public_test_patch empty. Use public_test_patch only when an existing selected source is marked truncated. Never set both forms. Preserve literal source bytes and ASCII punctuation from the source snapshot; never substitute typographic quotation marks or retype unchanged content.
Reuse approved test helpers and existing project oracles whenever they directly prove a requirement. For exact implementation preservation, never substitute arbitrary line counts, AST node counts, statement counts, or keyword presence for semantic equivalence. Use a trusted baseline fingerprint, canonical structural comparison, or an approved test helper; if none is available, stop rather than inventing a numeric or textual proxy.
When observation_capabilities is non-empty, you may also define public interaction_cases and observation_plans. You may reference only the listed target and start_command_id. Actions are limited to navigate, invoke, click, fill, set_value, press, and wait. Assertions are limited to exists, not_exists, equals, contains, and property. Use only role/name/test_id/automation_id selectors, loopback-relative navigation paths, and no shell, JavaScript, coordinates, or URLs.
Actions execute in array order. Every web interaction must begin with navigate and contain it exactly once, before fill, click, press, or invoke. Windows interactions must never use navigate; a Windows case that only checks the state created by launching the trusted start command may have an empty actions array. exists and not_exists are presence-only assertions: omit property and expected. To reject an unwanted value, assert the exact desired value with equals or contains; never combine not_exists with a value assertion for the same selector. Assertion property, when present, must be one of text, value, name, role, enabled, checked, selected, visible, url, or count. For a Windows AccessibleName use the canonical property name, not accessible_name. Do not guess selectors: use runtime observation only when approved evidence supports the exact accessible role/name, test_id, or automation_id. observation_references are Harness-produced facts: when one is present for a target, every selector for that target must exactly match an element in its accessible snapshot. Otherwise provide a public test patch and return empty interaction_cases and observation_plans.
An interaction case has exactly: {"id":"...","requirement_ids":["..."],"behavior_ids":["behavior-case-id"],"plan_id":"plan-id","actions":[{"id":"...","kind":"navigate","path":"/relative"},{"id":"...","kind":"fill","selector":{"role":"textbox","name":"Username"},"value":"..."}],"assertions":[{"id":"...","kind":"contains","selector":{"role":"observed-role"},"property":"text","expected":"..."}]}. It must not contain kind, given, when, then, action, target, type, or steps fields outside those exact nested shapes.
An observation plan has exactly: {"id":"plan-id","target":"web|windows","start_command_id":"approved-id","case_ids":["interaction-id"],"manual_fallback":false}.
%s
%s
Return JSON only using this exact top-level shape: %s

Frozen specification inputs:
%s
Baseline:
%s`, observationGuidance, commandOracleGuidance, verifierOutputSchema, string(specification), formatVerifierBaseline(input.Baseline)), nil
}

const verifierOutputSchema = `{"mode":"generated_failure|existing_failure|regression_only","command_id":"verification-command-id","cases":[{"id":"...","requirement_ids":["..."],"kind":"positive|boundary|negative|regression","given":"...","when":"...","then":"..."}],"interaction_cases":[{"id":"...","requirement_ids":["..."],"behavior_ids":["..."],"plan_id":"...","actions":[{"id":"...","kind":"navigate","path":"/"}],"assertions":[{"id":"...","kind":"contains","selector":{"role":"observed-role"},"property":"text","expected":"..."}]}],"observation_plans":[{"id":"...","target":"web|windows","start_command_id":"...","case_ids":["..."],"manual_fallback":false}],"public_test_path":"","public_test_source":"","public_test_patch":""}`

func verifierRepairPrompt(input aipruntime.VerifierInput, invalidOutput, parseError string, allowPublicPatchReplacement ...bool) (string, error) {
	mayReplacePublicPatch := len(allowPublicPatchReplacement) > 0 && allowPublicPatchReplacement[0]
	payload, err := contract.CanonicalJSON(struct {
		ParseError              string                             `json:"parse_error"`
		InvalidOutput           string                             `json:"invalid_output"`
		Intent                  contract.IntentDraft               `json:"confirmed_intent"`
		Greenfield              bool                               `json:"greenfield"`
		AllowedTestPaths        []string                           `json:"allowed_test_paths"`
		CommandOracleIDs        []string                           `json:"command_oracle_ids,omitempty"`
		AllowedTestSources      []verifierTestSource               `json:"allowed_test_sources,omitempty"`
		ObservationCapabilities []aipruntime.ObservationCapability `json:"observation_capabilities,omitempty"`
		VerificationCommands    []verifierCommand                  `json:"verification_commands"`
	}{ParseError: parseError, InvalidOutput: invalidOutput, Intent: input.Intent, Greenfield: input.Greenfield, AllowedTestPaths: contract.NormalizeStrings(input.AllowedTestPaths), CommandOracleIDs: contract.NormalizeStrings(input.CommandOracleIDs), AllowedTestSources: verifierPublicTestSources(input), ObservationCapabilities: input.ObservationCapabilities, VerificationCommands: verifierCommands(input)})
	if err != nil {
		return "", err
	}
	publicPatchRule := "Preserve public_test_patch exactly."
	if mayReplacePublicPatch {
		publicPatchRule = "The public test representation is conflicting, incomplete, or failed mechanical application, scope, or deterministic-oracle preflight. You may replace only that test representation. Choose exactly one public test representation: either set public_test_path and a non-empty public_test_source while leaving public_test_patch empty, or return an equivalent standard unified diff in public_test_patch and clear public_test_path and public_test_source. When an allowed_test_sources entry is complete, prefer the complete-source representation. Keep the mode, every existing behavior case, requirement coverage, expected outcomes, and allowed paths unchanged. Preserve literal source bytes and ASCII punctuation from the supplied baseline text. Unless the confirmed intent explicitly requires real current time, replace ambient wall-clock reads with literal boundary values or an existing injectable reference date or clock."
	}
	return fmt.Sprintf(`You are performing one constrained AIP Verifier contract/format repair.
Do not call tools, inspect files, add requirements, change permissions, alter confirmed expected outcomes, or explain your reasoning. Return one JSON object only.
Preserve every valid behavior case. %s You may add a missing positive, boundary, negative, or regression case only when it directly restates an existing confirmed requirement.
When an observation capability is marked required, the repaired output must include a matching interaction case and observation plan; source-level public test evidence alone is invalid.
Every observation plan must contain at least one case_id, every case_id must name an interaction case, and every interaction case must name an existing behavior case and observation plan. If no interaction case is needed because the public test artifact already proves the behavior, return both interaction_cases and observation_plans as empty arrays. Never leave an empty observation plan.
Actions execute in array order. Every web interaction must begin with navigate exactly once. Windows interactions must not use navigate, and a Windows launch-state assertion may have an empty actions array. exists and not_exists are presence-only: remove property and expected, and never combine not_exists with another assertion for the same selector. Use equals or contains with the desired value instead of trying to express not-equals. Allowed property names are text, value, name, role, enabled, checked, selected, visible, url, and count; canonicalize AccessibleName or accessible_name to name. Do not guess selectors; remove runtime interaction proposals that lack approved selector evidence and preserve the exact source-level public test artifact instead.
Reshape interaction_cases and observation_plans to the exact schema below and remove every unknown field. Never introduce a new runtime dependency in this repair.
Exact schema: %s
Repair input: %s`, publicPatchRule, verifierOutputSchema, string(payload)), nil
}

func criticPrompt(input aipruntime.CriticInput) string {
	specification, _ := contract.CanonicalJSON(struct {
		Intent            contract.IntentDraft          `json:"intent"`
		Acceptance        contract.AcceptanceBundle     `json:"acceptance"`
		Plan              contract.AcceptancePlan       `json:"acceptance_plan"`
		AllowedTestPaths  []string                      `json:"allowed_test_paths"`
		PublicTestPatch   string                        `json:"public_test_patch"`
		PublicTestSources []aipruntime.CriticTestSource `json:"public_test_sources,omitempty"`
	}{input.Intent, input.Acceptance, input.AcceptancePlan, contract.NormalizeStrings(input.AllowedTestPaths), string(input.PublicTestPatch), input.PublicTestSources})
	return fmt.Sprintf(`You are the independent AIP Critic operating before Canonical Program compilation.
Find a counterexample that satisfies the frozen public tests while violating a confirmed requirement or non-goal.
Do not change requirements, public acceptance, permissions, implementation, or success status.
Reuse approved test helpers and existing project oracles whenever they directly prove the counterexample. For exact implementation preservation, never substitute arbitrary line counts, AST node counts, statement counts, or keyword presence for semantic equivalence. Do not choose or weaken trusted oracle parameters. If no approved semantic oracle or mechanically exact assertion can prove the gap, return an explicit no-gap reason instead of inventing a proxy.
If a concrete code-test gap exists, prefer hidden_test_path plus the complete resulting hidden_test_source for a non-truncated public_test_sources entry and leave hidden_test_patch empty. The complete source must retain every frozen public line byte-for-byte and in order; add hidden checks only as extra lines. The Host will mechanically generate the diff. Use hidden_test_patch only when the selected public source is truncated. Never set both forms.
Return JSON only: {"cases":[{"id":"...","requirement_ids":["..."],"kind":"boundary|negative","given":"...","when":"...","then":"..."}],"interaction_cases":[],"hidden_test_path":"...","hidden_test_source":"...","hidden_test_patch":"","no_gap_reason":""}.
For a runtime-interaction gap, return an empty hidden_test_patch plus interaction_cases that reuse an existing frozen plan_id and use only its target/start command. An interaction may reference a counterexample BehaviorCase returned in the same cases array or an existing frozen BehaviorCase. Do not add or modify observation plans. Hidden actions and assertions have the same restricted vocabulary as public interactions: no shell, JavaScript, coordinates, external URLs, or new permissions.
The hidden unified diff may touch only allowed_test_paths and must not be copied into public tests.
If no mechanically testable gap exists, return {"cases":[],"hidden_test_path":"","hidden_test_source":"","hidden_test_patch":"","no_gap_reason":"..."}.
The Harness, not you, decides whether any finding is reproducible.

Frozen specification:
%s`, string(specification))
}

func criticPatchRepairPrompt(input aipruntime.CriticInput, invalid aipruntime.CriticResult, validationError string) string {
	specification, _ := contract.CanonicalJSON(struct {
		Intent            contract.IntentDraft          `json:"intent"`
		Acceptance        contract.AcceptanceBundle     `json:"acceptance"`
		Plan              contract.AcceptancePlan       `json:"acceptance_plan"`
		AllowedTestPaths  []string                      `json:"allowed_test_paths"`
		PublicTestPatch   string                        `json:"public_test_patch"`
		PublicTestSources []aipruntime.CriticTestSource `json:"public_test_sources,omitempty"`
	}{input.Intent, input.Acceptance, input.AcceptancePlan, contract.NormalizeStrings(input.AllowedTestPaths), string(input.PublicTestPatch), input.PublicTestSources})
	invalidCandidate, _ := contract.CanonicalJSON(struct {
		Cases            []contract.BehaviorCase    `json:"cases"`
		InteractionCases []contract.InteractionCase `json:"interaction_cases"`
		HiddenTestPatch  string                     `json:"hidden_test_patch"`
	}{invalid.Cases, invalid.InteractionCases, string(invalid.HiddenPatch)})
	return fmt.Sprintf(`You are performing one bounded AIP AcceptanceCritic artifact repair in a new isolated session.
The prior counterexample is frozen. Preserve cases and interaction_cases exactly. Repair only hidden_test_patch so it applies after the frozen public_test_patch shown in the specification.
Do not call tools, inspect files, add or remove a counterexample, change requirements, public acceptance, permissions, paths, implementation, or success status. Return one JSON object only.
Prefer hidden_test_path plus a complete resulting hidden_test_source for a non-truncated public_test_sources entry and clear hidden_test_patch; the Host will generate the diff. Otherwise the repaired unified diff may touch only allowed_test_paths. Do not return a no-gap claim or both source and patch forms.
Exact schema: {"cases":[{"id":"...","requirement_ids":["..."],"kind":"boundary|negative","given":"...","when":"...","then":"..."}],"interaction_cases":[],"hidden_test_path":"...","hidden_test_source":"...","hidden_test_patch":"","no_gap_reason":""}
Frozen specification: %s
Invalid candidate: %s
Mechanical validation error: %s`, string(specification), string(invalidCandidate), validationError)
}

func criticRepairPrompt(input aipruntime.CriticInput, invalidOutput, parseError string) string {
	specification, _ := contract.CanonicalJSON(struct {
		Intent            contract.IntentDraft          `json:"intent"`
		Acceptance        contract.AcceptanceBundle     `json:"acceptance"`
		Plan              contract.AcceptancePlan       `json:"acceptance_plan"`
		AllowedTestPaths  []string                      `json:"allowed_test_paths"`
		PublicTestSources []aipruntime.CriticTestSource `json:"public_test_sources,omitempty"`
	}{input.Intent, input.Acceptance, input.AcceptancePlan, contract.NormalizeStrings(input.AllowedTestPaths), input.PublicTestSources})
	payload, _ := contract.CanonicalJSON(struct {
		InvalidOutput string `json:"invalid_output"`
		ParseError    string `json:"parse_error"`
	}{InvalidOutput: invalidOutput, ParseError: parseError})
	return fmt.Sprintf(`AIP Critic format repair. Return one valid JSON object only and do not call tools.
Preserve the intended counterexample when it is mechanically testable from the frozen specification. Do not add requirements, permissions, test paths, observation plans, implementation claims, or success claims. If the malformed output does not contain a mechanically testable gap, return an explicit no-gap reason instead of inventing one.
When the invalid output is valid JSON but references an unknown requirement_id, behavior_id, or plan_id, replace only requirement_ids, behavior_ids, and plan_id with exact IDs from the candidate cases or frozen specification. Preserve case IDs, actions, selectors, values, assertions, expected results, and hidden_test_patch exactly. A complete hidden source representation must restore every frozen public line exactly while retaining every pure inserted hidden line, including assertions, unchanged at the same frozen position.
For source-level counterexamples, prefer hidden_test_path plus complete hidden_test_source from a non-truncated public_test_sources entry and leave hidden_test_patch empty. Never set both forms. Runtime interaction cases must reuse an existing frozen plan_id and its approved target/start command.
Exact schema: {"cases":[{"id":"...","requirement_ids":["..."],"kind":"boundary|negative","given":"...","when":"...","then":"..."}],"interaction_cases":[{"id":"...","requirement_ids":["..."],"behavior_ids":["..."],"plan_id":"...","actions":[{"id":"...","kind":"invoke","selector":{"automation_id":"..."}}],"assertions":[{"id":"...","kind":"equals","selector":{"automation_id":"..."},"property":"text","expected":"..."}]}],"hidden_test_path":"","hidden_test_source":"","hidden_test_patch":"...","no_gap_reason":""}
For no gap: {"cases":[],"interaction_cases":[],"hidden_test_path":"","hidden_test_source":"","hidden_test_patch":"","no_gap_reason":"..."}
Frozen specification: %s
Repair input: %s`, string(specification), string(payload))
}

type criticCandidate struct {
	Cases            []contract.BehaviorCase    `json:"cases"`
	InteractionCases []contract.InteractionCase `json:"interaction_cases"`
	HiddenTestPatch  string                     `json:"hidden_test_patch"`
	HiddenTestPath   string                     `json:"hidden_test_path"`
	HiddenTestSource string                     `json:"hidden_test_source"`
	NoGapReason      string                     `json:"no_gap_reason"`
}

func parseCriticCandidate(text string) (criticCandidate, error) {
	var value criticCandidate
	if err := decodeModelJSON(text, &value); err != nil {
		return criticCandidate{}, err
	}
	patch := strings.TrimSpace(value.HiddenTestPatch)
	path := strings.TrimSpace(value.HiddenTestPath)
	source := value.HiddenTestSource
	hasSource := path != "" || source != ""
	if hasSource && patch != "" {
		return criticCandidate{}, errors.New("critic must use either a complete hidden test source or a hidden test patch, not both")
	}
	if hasSource && (path == "" || source == "") {
		return criticCandidate{}, errors.New("complete hidden test source requires hidden_test_path and non-empty hidden_test_source")
	}
	noGap := strings.TrimSpace(value.NoGapReason)
	if patch == "" && !hasSource && len(value.InteractionCases) == 0 {
		if len(value.Cases) == 0 && noGap == "" {
			return criticCandidate{}, fmt.Errorf("%w: Critic must provide a hidden patch/interaction with cases or an explicit no-gap reason", aipruntime.ErrAcceptanceCriticInconclusive)
		}
		if len(value.Cases) != 0 {
			return criticCandidate{}, errors.New("critic must provide a hidden patch/interaction with cases or an explicit no-gap reason")
		}
		value.NoGapReason = noGap
		return value, nil
	}
	if noGap != "" {
		return criticCandidate{}, errors.New("critic evidence cannot include a no-gap claim")
	}
	if (patch != "" || hasSource) && len(value.Cases) == 0 {
		return criticCandidate{}, errors.New("critic hidden test requires behavior cases")
	}
	value.HiddenTestPatch = patch
	value.HiddenTestPath = path
	value.NoGapReason = ""
	return value, nil
}

func materializeCriticHiddenTestSource(input aipruntime.CriticInput, candidate criticCandidate) (criticCandidate, error) {
	path := filepath.ToSlash(filepath.Clean(strings.TrimSpace(candidate.HiddenTestPath)))
	source := candidate.HiddenTestSource
	if (path == "" || path == ".") && source == "" {
		return candidate, nil
	}
	if strings.TrimSpace(candidate.HiddenTestPatch) != "" {
		return candidate, errors.New("complete hidden test source and hidden_test_patch cannot both be set")
	}
	if path == "" || path == "." || source == "" {
		return candidate, errors.New("complete hidden test source requires hidden_test_path and non-empty hidden_test_source")
	}
	if len(source) > maxVerifierGeneratedTestSourceBytes {
		return candidate, fmt.Errorf("complete hidden test source exceeds %d bytes", maxVerifierGeneratedTestSourceBytes)
	}
	var baseline *aipruntime.CriticTestSource
	for _, approved := range input.PublicTestSources {
		if filepath.ToSlash(filepath.Clean(approved.Path)) == path {
			copy := approved
			baseline = &copy
			break
		}
	}
	if baseline == nil {
		return candidate, fmt.Errorf("hidden_test_path %q does not name an approved public test source", path)
	}
	if baseline.Truncated {
		return candidate, fmt.Errorf("approved public test source %q is truncated; use a standard unified diff", path)
	}
	if source == baseline.Content {
		return candidate, fmt.Errorf("complete hidden test source %q is unchanged from the frozen public test", path)
	}
	if !preservesFrozenLinesByInsertion(baseline.Content, source) {
		return candidate, fmt.Errorf("complete hidden test source %q must preserve every frozen public line and may only insert hidden test content", path)
	}
	candidate.HiddenTestPatch = verifierReplacementPatch(path, baseline.Content, source)
	candidate.HiddenTestPath = ""
	candidate.HiddenTestSource = ""
	return candidate, nil
}

func restoreCriticCandidateIfPossible(input aipruntime.CriticInput, candidate criticCandidate, candidateErr error, parsedCandidate bool) (criticCandidate, error) {
	if candidateErr == nil || !parsedCandidate || !criticSourceMayBeRestored(candidateErr) {
		return candidate, candidateErr
	}
	// A Critic may append a sound hidden check while needlessly rewriting a
	// frozen public line. The Host can recover only the independently-added
	// line units and rebuild them over the frozen source without trusting the
	// rewrite itself.
	restored, restoreErr := restoreCriticFrozenSource(input, candidate)
	if restoreErr == nil {
		restored, restoreErr = materializeCriticHiddenTestSource(input, restored)
	}
	if restoreErr == nil {
		restoreErr = validateCriticCandidate(input, restored)
	}
	if restoreErr != nil {
		return candidate, candidateErr
	}
	return restored, nil
}

func preservesFrozenLinesByInsertion(before, after string) bool {
	lineUnits := func(content string) []string {
		if content == "" {
			return nil
		}
		units := strings.SplitAfter(content, "\n")
		if units[len(units)-1] == "" {
			units = units[:len(units)-1]
		}
		return units
	}
	frozen := lineUnits(before)
	result := lineUnits(after)
	next := 0
	for _, line := range frozen {
		for next < len(result) && result[next] != line {
			next++
		}
		if next == len(result) {
			return false
		}
		next++
	}
	return true
}

func validateCriticCandidate(input aipruntime.CriticInput, candidate criticCandidate) error {
	knownRequirements := make(map[string]struct{}, len(input.Intent.Requirements))
	requirements := make([]contract.Requirement, 0, len(input.Intent.Requirements))
	for _, requirement := range input.Intent.Requirements {
		knownRequirements[requirement.ID] = struct{}{}
		requirements = append(requirements, contract.Requirement{ID: requirement.ID, Description: requirement.Description})
	}
	for _, item := range candidate.Cases {
		if item.ID == "" || item.Given == "" || item.When == "" || item.Then == "" || len(item.RequirementIDs) == 0 {
			return fmt.Errorf("critic case %q is incomplete", item.ID)
		}
		for _, requirementID := range item.RequirementIDs {
			if _, ok := knownRequirements[requirementID]; !ok {
				return fmt.Errorf("critic case %q references unknown requirement %q", item.ID, requirementID)
			}
		}
	}
	if len(candidate.InteractionCases) == 0 {
		return nil
	}
	publicCaseIDs := make(map[string]struct{}, len(input.AcceptancePlan.InteractionCases))
	for _, item := range input.AcceptancePlan.InteractionCases {
		publicCaseIDs[item.ID] = struct{}{}
	}
	caseIDsByPlan := map[string][]string{}
	for _, item := range candidate.InteractionCases {
		if _, exists := publicCaseIDs[item.ID]; exists {
			return fmt.Errorf("critic hidden interaction duplicates public case %q", item.ID)
		}
		caseIDsByPlan[item.PlanID] = append(caseIDsByPlan[item.PlanID], item.ID)
	}
	hiddenPlans := make([]contract.ObservationPlan, 0, len(caseIDsByPlan))
	for _, publicPlan := range input.AcceptancePlan.ObservationPlans {
		ids := caseIDsByPlan[publicPlan.ID]
		if len(ids) == 0 {
			continue
		}
		publicPlan.CaseIDs = ids
		hiddenPlans = append(hiddenPlans, publicPlan)
		delete(caseIDsByPlan, publicPlan.ID)
	}
	if len(caseIDsByPlan) != 0 {
		return errors.New("critic hidden interaction references an unknown public observation plan")
	}
	behaviorCases := append([]contract.BehaviorCase(nil), input.AcceptancePlan.Cases...)
	behaviorCases = append(behaviorCases, candidate.Cases...)
	if err := semantic.ValidateContractInteractions(requirements, behaviorCases, candidate.InteractionCases, hiddenPlans); err != nil {
		return fmt.Errorf("critic hidden interaction is invalid: %w", err)
	}
	return nil
}

func validateCriticContractRepairPreservesCounterexample(input aipruntime.CriticInput, original, repaired criticCandidate) error {
	type authority struct {
		Cases            []contract.BehaviorCase    `json:"cases"`
		InteractionCases []contract.InteractionCase `json:"interaction_cases"`
		NoGapReason      string                     `json:"no_gap_reason"`
	}
	normalize := func(candidate criticCandidate) authority {
		cases := append([]contract.BehaviorCase(nil), candidate.Cases...)
		for index := range cases {
			cases[index].RequirementIDs = nil
		}
		interactions := append([]contract.InteractionCase(nil), candidate.InteractionCases...)
		for index := range interactions {
			interactions[index].RequirementIDs = nil
			interactions[index].BehaviorIDs = nil
			interactions[index].PlanID = ""
		}
		return authority{
			Cases: cases, InteractionCases: interactions, NoGapReason: candidate.NoGapReason,
		}
	}
	left, err := contract.CanonicalJSON(normalize(original))
	if err != nil {
		return err
	}
	right, err := contract.CanonicalJSON(normalize(repaired))
	if err != nil {
		return err
	}
	if string(left) != string(right) {
		return errors.New("critic contract repair changed the counterexample instead of only remapping frozen references")
	}
	if err := validateCriticArtifactRepair(input, original, repaired); err != nil {
		return fmt.Errorf("critic contract repair changed the counterexample instead of only remapping frozen references: %w", err)
	}
	return nil
}

type criticSourceInsertion struct {
	Offset int    `json:"offset"`
	Text   string `json:"text"`
}

func validateCriticArtifactRepair(input aipruntime.CriticInput, original, repaired criticCandidate) error {
	originalSource := strings.TrimSpace(original.HiddenTestPath) != "" || original.HiddenTestSource != ""
	repairedSource := strings.TrimSpace(repaired.HiddenTestPath) != "" || repaired.HiddenTestSource != ""
	switch {
	case originalSource:
		if !repairedSource || strings.TrimSpace(repaired.HiddenTestPatch) != "" {
			return errors.New("complete hidden source changed representation")
		}
		if filepath.ToSlash(filepath.Clean(original.HiddenTestPath)) != filepath.ToSlash(filepath.Clean(repaired.HiddenTestPath)) {
			return errors.New("complete hidden source changed path")
		}
		originalInsertions, err := criticPureSourceInsertions(input, original.HiddenTestPath, original.HiddenTestSource)
		if err != nil {
			return err
		}
		repairedInsertions, err := criticPureSourceInsertions(input, repaired.HiddenTestPath, repaired.HiddenTestSource)
		if err != nil {
			return err
		}
		left, err := contract.CanonicalJSON(originalInsertions)
		if err != nil {
			return err
		}
		right, err := contract.CanonicalJSON(repairedInsertions)
		if err != nil {
			return err
		}
		if !bytes.Equal(left, right) {
			return errors.New("complete hidden source changed inserted hidden content")
		}
	case strings.TrimSpace(original.HiddenTestPatch) != "":
		if repairedSource || strings.TrimSpace(original.HiddenTestPatch) != strings.TrimSpace(repaired.HiddenTestPatch) {
			return errors.New("hidden test patch changed")
		}
	default:
		if repairedSource || strings.TrimSpace(repaired.HiddenTestPatch) != "" {
			return errors.New("repair added a hidden test artifact")
		}
	}
	return nil
}

// criticPureSourceInsertions accounts for one proposed line per replaced
// frozen line, then retains only the remaining model-added line units. A
// repair may restore modified public lines, but must keep these additions at
// the same frozen offset.
func criticPureSourceInsertions(input aipruntime.CriticInput, path, source string) ([]criticSourceInsertion, error) {
	normalizedPath := filepath.ToSlash(filepath.Clean(strings.TrimSpace(path)))
	var baseline *aipruntime.CriticTestSource
	for _, approved := range input.PublicTestSources {
		if filepath.ToSlash(filepath.Clean(approved.Path)) == normalizedPath {
			copy := approved
			baseline = &copy
			break
		}
	}
	if baseline == nil || baseline.Truncated {
		return nil, errors.New("complete hidden source lacks an untruncated frozen baseline")
	}
	var insertions []criticSourceInsertion
	for _, edit := range udiff.Lines(baseline.Content, source) {
		newLines := criticSourceLineUnits(edit.New)
		replacedLines := criticSourceLineUnits(baseline.Content[edit.Start:edit.End])
		drop := len(replacedLines)
		if drop > len(newLines) {
			drop = len(newLines)
		}
		if drop < len(newLines) {
			insertions = append(insertions, criticSourceInsertion{Offset: edit.End, Text: strings.Join(newLines[drop:], "")})
		}
	}
	if len(insertions) == 0 {
		return nil, errors.New("complete hidden source has no independently preservable insertion")
	}
	return insertions, nil
}

func criticSourceMayBeRestored(err error) bool {
	return err != nil && strings.Contains(err.Error(), "must preserve every frozen public line and may only insert hidden test content")
}

// restoreCriticFrozenSource rebuilds a complete hidden test source from the
// Host-captured public baseline plus the Critic's independently-added lines.
// Any model-authored change to a frozen line is deliberately discarded.
func restoreCriticFrozenSource(input aipruntime.CriticInput, candidate criticCandidate) (criticCandidate, error) {
	path := filepath.ToSlash(filepath.Clean(strings.TrimSpace(candidate.HiddenTestPath)))
	if path == "" || path == "." || candidate.HiddenTestSource == "" || strings.TrimSpace(candidate.HiddenTestPatch) != "" {
		return candidate, errors.New("complete hidden source cannot be restored")
	}
	var baseline *aipruntime.CriticTestSource
	for _, approved := range input.PublicTestSources {
		if filepath.ToSlash(filepath.Clean(approved.Path)) == path {
			copy := approved
			baseline = &copy
			break
		}
	}
	if baseline == nil || baseline.Truncated {
		return candidate, errors.New("complete hidden source lacks an untruncated frozen baseline")
	}
	insertions, err := criticPureSourceInsertions(input, path, candidate.HiddenTestSource)
	if err != nil {
		return candidate, err
	}
	var rebuilt strings.Builder
	rebuilt.Grow(len(baseline.Content) + len(candidate.HiddenTestSource))
	cursor := 0
	for _, insertion := range insertions {
		if insertion.Offset < cursor || insertion.Offset > len(baseline.Content) {
			return candidate, errors.New("complete hidden source insertion offset is invalid")
		}
		rebuilt.WriteString(baseline.Content[cursor:insertion.Offset])
		rebuilt.WriteString(insertion.Text)
		cursor = insertion.Offset
	}
	rebuilt.WriteString(baseline.Content[cursor:])
	candidate.HiddenTestPath = path
	candidate.HiddenTestSource = rebuilt.String()
	return candidate, nil
}

func criticSourceLineUnits(content string) []string {
	if content == "" {
		return nil
	}
	units := strings.SplitAfter(content, "\n")
	if units[len(units)-1] == "" {
		units = units[:len(units)-1]
	}
	return units
}

type verifierCandidate struct {
	Mode               contract.VerificationMode  `json:"mode"`
	CommandID          string                     `json:"command_id"`
	Cases              []contract.BehaviorCase    `json:"cases"`
	BehaviorCasesAlias []contract.BehaviorCase    `json:"behavior_cases,omitempty"`
	InteractionCases   []contract.InteractionCase `json:"interaction_cases"`
	ObservationPlans   []contract.ObservationPlan `json:"observation_plans"`
	PublicTestPath     string                     `json:"public_test_path"`
	PublicTestSource   string                     `json:"public_test_source"`
	PublicTestPatch    string                     `json:"public_test_patch"`
}

func parseVerifierCandidate(text string) (verifierCandidate, error) {
	var value verifierCandidate
	if err := decodeModelJSON(text, &value); err != nil {
		return verifierCandidate{}, err
	}
	if len(value.BehaviorCasesAlias) > 0 {
		if len(value.Cases) == 0 {
			value.Cases = append([]contract.BehaviorCase(nil), value.BehaviorCasesAlias...)
		} else {
			cases, _ := contract.CanonicalJSON(value.Cases)
			alias, _ := contract.CanonicalJSON(value.BehaviorCasesAlias)
			if string(cases) != string(alias) {
				return verifierCandidate{}, errors.New("cases and behavior_cases must not conflict")
			}
		}
		value.BehaviorCasesAlias = nil
	}
	switch value.Mode {
	case "":
		// An exact greenfield scope has only one legal mode. Preserve the
		// model-authored cases and test artifact until input-bound Host
		// normalization can infer generated_failure.
	case contract.VerificationGeneratedFailure:
		hasSource := strings.TrimSpace(value.PublicTestPath) != "" || value.PublicTestSource != ""
		hasPatch := strings.TrimSpace(value.PublicTestPatch) != ""
		if hasSource && hasPatch {
			return verifierCandidate{}, &verifierPublicArtifactRepairError{err: errors.New("generated_failure must use either a complete public test source or a public test patch, not both")}
		}
		if hasSource && (strings.TrimSpace(value.PublicTestPath) == "" || value.PublicTestSource == "") {
			return verifierCandidate{}, &verifierPublicArtifactRepairError{err: errors.New("complete public test source requires both public_test_path and public_test_source")}
		}
		if !hasSource && !hasPatch && len(value.ObservationPlans) == 0 {
			return verifierCandidate{}, errors.New("generated_failure requires a complete public test source, public test patch, or public observation plan")
		}
	case contract.VerificationExistingFailure, contract.VerificationRegressionOnly:
		if strings.TrimSpace(value.PublicTestPatch) != "" || strings.TrimSpace(value.PublicTestPath) != "" || value.PublicTestSource != "" {
			return verifierCandidate{}, errors.New("existing_failure and regression_only must use the frozen existing oracle")
		}
	default:
		return verifierCandidate{}, fmt.Errorf("unsupported verifier mode %q", value.Mode)
	}
	if len(value.Cases) == 0 {
		return verifierCandidate{}, errors.New("verifier candidate requires behavior cases")
	}
	interactionIDs := make(map[string]bool, len(value.InteractionCases))
	for _, interaction := range value.InteractionCases {
		interactionIDs[strings.TrimSpace(interaction.ID)] = true
	}
	for _, plan := range value.ObservationPlans {
		if len(plan.CaseIDs) == 0 {
			return verifierCandidate{}, fmt.Errorf("observation plan %q requires at least one interaction case", plan.ID)
		}
		for _, caseID := range plan.CaseIDs {
			if !interactionIDs[strings.TrimSpace(caseID)] {
				return verifierCandidate{}, fmt.Errorf("observation plan %q references unknown interaction case %q", plan.ID, caseID)
			}
		}
	}
	return value, nil
}

func parseVerifierCandidateMessages(messages []string) (verifierCandidate, string, error) {
	var lastErr error
	latest := ""
	for index := len(messages) - 1; index >= 0; index-- {
		message := strings.TrimSpace(messages[index])
		if message == "" {
			continue
		}
		if latest == "" {
			latest = messages[index]
		}
		candidate, err := parseVerifierCandidate(messages[index])
		if err == nil {
			return candidate, messages[index], nil
		}
		if lastErr == nil {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("verifier returned no assistant message")
	}
	return verifierCandidate{}, latest, lastErr
}

func validateVerifierCandidate(input aipruntime.VerifierInput, candidate verifierCandidate) error {
	switch candidate.Mode {
	case contract.VerificationGeneratedFailure, contract.VerificationExistingFailure, contract.VerificationRegressionOnly:
	default:
		return fmt.Errorf("unsupported verifier mode %q", candidate.Mode)
	}
	commandID, err := verifierCandidateCommandID(input, candidate)
	if err != nil {
		return err
	}
	if input.Greenfield {
		switch candidate.Mode {
		case contract.VerificationGeneratedFailure:
			if strings.TrimSpace(candidate.PublicTestPatch) == "" && len(candidate.ObservationPlans) == 0 {
				return errors.New("greenfield verifier requires an independent public test patch or runtime observation")
			}
		case contract.VerificationExistingFailure:
			if !containsAllStrings(contract.NormalizeStrings(input.CommandOracleIDs), []string{commandID}) {
				return errors.New("greenfield verifier selected an unapproved command oracle")
			}
		default:
			return errors.New("greenfield verifier must use generated_failure or an approved command oracle")
		}
	}
	requirements := make([]contract.Requirement, 0, len(input.Intent.Requirements))
	for _, requirement := range input.Intent.Requirements {
		requirements = append(requirements, contract.Requirement{ID: requirement.ID, Description: requirement.Description})
	}
	if err := intent.ValidateAcceptanceDraft(requirements, contract.AcceptancePlan{
		IntentID: input.Intent.ID, Mode: candidate.Mode, CommandID: commandID,
		Cases: candidate.Cases, InteractionCases: candidate.InteractionCases, ObservationPlans: candidate.ObservationPlans,
	}); err != nil {
		return err
	}
	for _, capability := range input.ObservationCapabilities {
		if !capability.Required {
			continue
		}
		matched := false
		for _, plan := range candidate.ObservationPlans {
			if plan.Target == capability.Target && plan.StartCommandID == capability.StartCommandID {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("observation-required: missing %s plan for %s", capability.Target, capability.StartCommandID)
		}
	}
	return nil
}

func normalizeVerifierCandidate(input aipruntime.VerifierInput, candidate verifierCandidate) verifierCandidate {
	candidate.CommandID = strings.TrimSpace(candidate.CommandID)
	if candidate.CommandID == "" {
		ids := verifierCommandIDs(input)
		if len(ids) == 1 {
			candidate.CommandID = ids[0]
		}
	}
	if input.Greenfield && candidate.Mode == "" {
		candidate.Mode = contract.VerificationGeneratedFailure
	}
	for caseIndex := range candidate.InteractionCases {
		for assertionIndex := range candidate.InteractionCases[caseIndex].Assertions {
			assertion := &candidate.InteractionCases[caseIndex].Assertions[assertionIndex]
			property := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(assertion.Property), "-", "_"))
			switch property {
			case "accessible_name", "accessiblename":
				property = "name"
			}
			assertion.Property = property
		}
	}
	if verifierObservationRequired(input.ObservationCapabilities) && len(candidate.ObservationPlans) > 0 {
		// The model may propose additional source-level tests, but a task whose
		// frozen route requires runtime observation has exactly one public
		// oracle. Keeping both lets an untrusted, environment-dependent patch
		// block otherwise valid user-visible evidence.
		candidate.PublicTestPatch = ""
		candidate.PublicTestPath = ""
		candidate.PublicTestSource = ""
	}
	return candidate
}

func verifierCandidateCommandID(input aipruntime.VerifierInput, candidate verifierCandidate) (string, error) {
	commandID := strings.TrimSpace(candidate.CommandID)
	if commandID == "" {
		ids := verifierCommandIDs(input)
		if len(ids) == 1 {
			return ids[0], nil
		}
		return "", errors.New("verifier candidate must select one verification command")
	}
	for _, allowed := range verifierCommandIDs(input) {
		if commandID == allowed {
			return commandID, nil
		}
	}
	return "", fmt.Errorf("verifier candidate selected unknown verification command %q", commandID)
}

func verifierCommandIDs(input aipruntime.VerifierInput) []string {
	ids := make([]string, 0, len(input.Commands)+len(input.Baseline))
	for _, command := range input.Commands {
		ids = append(ids, command.ID)
	}
	if len(ids) == 0 {
		for _, result := range input.Baseline {
			ids = append(ids, result.ID)
		}
	}
	return contract.NormalizeStrings(ids)
}

const maxVerifierGeneratedTestSourceBytes = 256 * 1024

// materializeVerifierPublicTestSource keeps test design with the Verifier but
// moves diff syntax and hunk context into the deterministic Host. The complete
// source is accepted for an exact, non-truncated baseline already exposed
// through allowed_test_sources, or for an exact approved greenfield test path.
func materializeVerifierPublicTestSource(input aipruntime.VerifierInput, candidate verifierCandidate) (verifierCandidate, error) {
	path := filepath.ToSlash(filepath.Clean(strings.TrimSpace(candidate.PublicTestPath)))
	source := candidate.PublicTestSource
	if (path == "" || path == ".") && source == "" {
		return candidate, nil
	}
	if strings.TrimSpace(candidate.PublicTestPatch) != "" {
		return candidate, &verifierPatchPreflightError{err: errors.New("complete public test source and public_test_patch cannot both be set")}
	}
	if path == "" || path == "." || source == "" {
		return candidate, &verifierPatchPreflightError{err: errors.New("complete public test source requires public_test_path and non-empty public_test_source")}
	}
	if len(source) > maxVerifierGeneratedTestSourceBytes {
		return candidate, &verifierPatchPreflightError{err: fmt.Errorf("complete public test source exceeds %d bytes", maxVerifierGeneratedTestSourceBytes)}
	}

	var baseline *verifierTestSource
	for _, approved := range verifierPublicTestSources(input) {
		if filepath.ToSlash(filepath.Clean(approved.Path)) == path {
			copy := approved
			baseline = &copy
			break
		}
	}
	if baseline == nil {
		if !input.Greenfield || !containsAllStrings(contract.NormalizeStrings(input.AllowedTestPaths), []string{path}) {
			return candidate, &verifierPatchPreflightError{err: fmt.Errorf("public_test_path %q does not name an approved public test source", path)}
		}
		candidate.PublicTestPatch = verifierNewFilePatch(path, source)
		candidate.PublicTestPath = ""
		candidate.PublicTestSource = ""
		return candidate, nil
	}
	if baseline.Truncated {
		return candidate, &verifierPatchPreflightError{err: fmt.Errorf("approved public test source %q is truncated; use a standard unified diff", path)}
	}
	if source == baseline.Content {
		return candidate, &verifierPatchPreflightError{err: fmt.Errorf("complete public test source %q is unchanged from the locked baseline", path)}
	}

	candidate.PublicTestPatch = verifierReplacementPatch(path, baseline.Content, source)
	candidate.PublicTestPath = ""
	candidate.PublicTestSource = ""
	return candidate, nil
}

func verifierNewFilePatch(path, source string) string {
	newCount := verifierDiffLineCount(source)
	aPath := verifierQuotedDiffPath("a/" + path)
	bPath := verifierQuotedDiffPath("b/" + path)
	var patch strings.Builder
	fmt.Fprintf(&patch, "diff --git %s %s\nnew file mode 100644\n--- /dev/null\n+++ %s\n@@ -0,0 +1,%d @@\n", aPath, bPath, bPath, newCount)
	appendVerifierDiffContent(&patch, '+', source)
	return patch.String()
}

func verifierReplacementPatch(path, before, after string) string {
	oldCount := verifierDiffLineCount(before)
	newCount := verifierDiffLineCount(after)
	oldStart, newStart := 1, 1
	if oldCount == 0 {
		oldStart = 0
	}
	if newCount == 0 {
		newStart = 0
	}
	aPath := verifierQuotedDiffPath("a/" + path)
	bPath := verifierQuotedDiffPath("b/" + path)
	var patch strings.Builder
	fmt.Fprintf(&patch, "diff --git %s %s\n--- %s\n+++ %s\n@@ -%d,%d +%d,%d @@\n", aPath, bPath, aPath, bPath, oldStart, oldCount, newStart, newCount)
	appendVerifierDiffContent(&patch, '-', before)
	appendVerifierDiffContent(&patch, '+', after)
	return patch.String()
}

func verifierQuotedDiffPath(path string) string {
	if strings.ContainsAny(path, " \t\r\n\"\\") {
		return strconv.Quote(path)
	}
	return path
}

func verifierDiffLineCount(content string) int {
	if content == "" {
		return 0
	}
	count := strings.Count(content, "\n")
	if !strings.HasSuffix(content, "\n") {
		count++
	}
	return count
}

func appendVerifierDiffContent(patch *strings.Builder, prefix byte, content string) {
	if content == "" {
		return
	}
	endsWithNewline := strings.HasSuffix(content, "\n")
	lines := strings.Split(content, "\n")
	if endsWithNewline {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		patch.WriteByte(prefix)
		patch.WriteString(line)
		patch.WriteByte('\n')
	}
	if !endsWithNewline {
		patch.WriteString("\\ No newline at end of file\n")
	}
}

func verifierObservationRequired(capabilities []aipruntime.ObservationCapability) bool {
	for _, capability := range capabilities {
		if capability.Required {
			return true
		}
	}
	return false
}

func validateVerifierRepairPreservesAuthority(original, repaired verifierCandidate, allowPublicPatchReplacement ...bool) error {
	mayReplacePublicPatch := len(allowPublicPatchReplacement) > 0 && allowPublicPatchReplacement[0]
	if repaired.Mode != original.Mode {
		return errors.New("verification mode changed")
	}
	if strings.TrimSpace(original.CommandID) != "" && repaired.CommandID != original.CommandID {
		return errors.New("verification command changed")
	}
	if !mayReplacePublicPatch && repaired.PublicTestPatch != original.PublicTestPatch {
		return errors.New("public test patch changed")
	}
	repairedCases := make(map[string]contract.BehaviorCase, len(repaired.Cases))
	for _, item := range repaired.Cases {
		repairedCases[item.ID] = item
	}
	for _, item := range original.Cases {
		candidate, ok := repairedCases[item.ID]
		if !ok {
			return fmt.Errorf("behavior case %q was removed", item.ID)
		}
		beforeCase := contract.NormalizeBehaviorCase(item)
		afterCase := contract.NormalizeBehaviorCase(candidate)
		if !containsAllStrings(afterCase.RequirementIDs, beforeCase.RequirementIDs) {
			return fmt.Errorf("behavior case %q lost requirement coverage", item.ID)
		}
		beforeCase.RequirementIDs = nil
		afterCase.RequirementIDs = nil
		before, _ := contract.SHA256(beforeCase)
		after, _ := contract.SHA256(afterCase)
		if before != after {
			return fmt.Errorf("behavior case %q changed", item.ID)
		}
	}
	return nil
}

type verifierPatchPreflightError struct{ err error }

func (e *verifierPatchPreflightError) Error() string {
	return "public_test_patch failed mechanical preflight: " + e.err.Error()
}

func (e *verifierPatchPreflightError) Unwrap() error { return e.err }

func isVerifierPatchPreflightError(err error) bool {
	var target *verifierPatchPreflightError
	return errors.As(err, &target)
}

type verifierPublicArtifactRepairError struct{ err error }

func (e *verifierPublicArtifactRepairError) Error() string { return e.err.Error() }

func (e *verifierPublicArtifactRepairError) Unwrap() error { return e.err }

func isVerifierPublicArtifactRepairError(err error) bool {
	var representation *verifierPublicArtifactRepairError
	return errors.As(err, &representation) || isVerifierPatchPreflightError(err)
}

func preflightVerifierPublicTestPatch(input aipruntime.VerifierInput, candidate verifierCandidate) error {
	patch := strings.TrimSpace(candidate.PublicTestPatch)
	root := strings.TrimSpace(input.Scope.ProjectRoot)
	if patch == "" || root == "" {
		return nil
	}
	if verifierPatchUsesWallClock(patch) && !verifierIntentAllowsWallClock(input.Intent) {
		return &verifierPatchPreflightError{err: errors.New("unrequested wall-clock oracle; freeze the reference time in the test or use an existing injectable clock")}
	}
	command := exec.Command("git", "apply", "--check", "--recount", "--whitespace=nowarn", "-")
	command.Dir = root
	command.Stdin = strings.NewReader(patch + "\n")
	if output, err := command.CombinedOutput(); err != nil {
		return &verifierPatchPreflightError{err: fmt.Errorf("git apply --check: %w: %s", err, strings.TrimSpace(string(output)))}
	}
	return nil
}

var verifierWallClockPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bdate\s*\.\s*today\s*\(`),
	regexp.MustCompile(`(?i)\bdatetime\s*\.\s*(?:today|now)\s*\(`),
	regexp.MustCompile(`(?i)\btime\s*\.\s*(?:time|now)\s*\(`),
	regexp.MustCompile(`\bDate\s*\.\s*now\s*\(`),
	regexp.MustCompile(`\bnew\s+Date\s*\(\s*\)`),
	regexp.MustCompile(`\bInstant\s*\.\s*now\s*\(`),
	regexp.MustCompile(`\bSystem\s*\.\s*currentTimeMillis\s*\(`),
	regexp.MustCompile(`(?i)(?:^|[;&|]\s*)Get-Date(?:\s|$)`),
}

func verifierPatchUsesWallClock(patch string) bool {
	for _, line := range strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n") {
		if !strings.HasPrefix(line, "+") || strings.HasPrefix(line, "+++") {
			continue
		}
		for _, pattern := range verifierWallClockPatterns {
			if pattern.MatchString(strings.TrimPrefix(line, "+")) {
				return true
			}
		}
	}
	return false
}

func verifierIntentAllowsWallClock(intent contract.IntentDraft) bool {
	parts := []string{intent.RawRequest, intent.Goal}
	parts = append(parts, intent.ObservableOutcomes...)
	parts = append(parts, intent.Examples...)
	for _, requirement := range intent.Requirements {
		parts = append(parts, requirement.Description)
	}
	for _, decision := range intent.Decisions {
		parts = append(parts, decision.Selected, decision.Outcome, decision.Rationale)
	}
	text := strings.ToLower(strings.Join(parts, "\n"))
	for _, phrase := range []string{
		"current time", "current date", "real time", "realtime", "wall clock", "today's date", "today’s date",
		"当前时间", "当前日期", "实时", "今天日期", "实时时间", "系统时间",
	} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

type verifierTestSource struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated,omitempty"`
}

const maxVerifierTestSourceBytes = 64 * 1024

// verifierPublicTestSources exposes only existing, approved public test files.
// The Verifier needs their exact baseline text to produce an applicable diff,
// but it never receives production files, hidden overlays, or wider workspace data.
func verifierPublicTestSources(input aipruntime.VerifierInput) []verifierTestSource {
	root := strings.TrimSpace(input.Scope.ProjectRoot)
	if root == "" {
		return nil
	}
	sources := make([]verifierTestSource, 0, len(input.AllowedTestPaths))
	for _, path := range contract.NormalizeStrings(input.AllowedTestPaths) {
		if filepath.IsAbs(path) {
			continue
		}
		clean := filepath.Clean(path)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			continue
		}
		absolute := filepath.Join(root, clean)
		relative, err := filepath.Rel(root, absolute)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			continue
		}
		content, err := os.ReadFile(absolute)
		if err != nil {
			continue
		}
		truncated := len(content) > maxVerifierTestSourceBytes
		if truncated {
			content = content[:maxVerifierTestSourceBytes]
		}
		hash, _ := contract.SHA256(content)
		sources = append(sources, verifierTestSource{Path: filepath.ToSlash(clean), SHA256: hash, Content: string(content), Truncated: truncated})
	}
	return sources
}

func containsAllStrings(values, required []string) bool {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	for _, value := range required {
		if _, ok := set[value]; !ok {
			return false
		}
	}
	return true
}

func formatVerifierBaseline(results []aipruntime.CommandResult) string {
	data, _ := contract.CanonicalJSON(results)
	return string(data)
}
func hashText(text string) string { hash, _ := contract.SHA256(text); return hash }

const checkerOutputContract = `

Return JSON only:
{"verdict":"pass|repair|needs_human_review","findings":[{"id":"...","severity":"info|warning|error","summary":"...","evidence_ref":"...","reproducible":true|false}],"evidence_refs":["optional harness evidence summary"]}
Do not add other top-level fields.
Use repair only for findings backed by reproducible harness evidence. Otherwise use needs_human_review.`

func checkerRepairPrompt(input checker.Input, invalidOutput, parseError string) string {
	payload, _ := contract.CanonicalJSON(struct {
		ParseError    string `json:"parse_error"`
		InvalidOutput string `json:"invalid_output"`
		Phase         string `json:"phase"`
		CallID        string `json:"call_id"`
	}{ParseError: parseError, InvalidOutput: invalidOutput, Phase: input.Phase, CallID: input.CallID})
	return fmt.Sprintf(`You are performing one constrained AIP Checker format repair.
Do not call tools, inspect files, add findings, remove findings, change a recognized verdict, alter evidence references, add requirements, modify code, or explain reasoning. Return one JSON object only.
The invalid output below may contain extra fields or formatting mistakes. Keep every recognized verdict, finding, and evidence reference exactly equivalent; remove unknown fields and reshape only to the exact schema.
Exact schema: %s
Repair input: %s`, strings.TrimSpace(checkerOutputContract), string(payload))
}

func parseCheckResultLenient(text, sessionID, callID string, phases ...string) (contract.CheckResult, error) {
	phase := "postcheck"
	if len(phases) > 0 && strings.TrimSpace(phases[0]) != "" {
		phase = phases[0]
	}
	var value struct {
		Verdict      string                  `json:"verdict"`
		Findings     []contract.CheckFinding `json:"findings"`
		EvidenceRef  string                  `json:"evidence_ref"`
		EvidenceRefs []string                `json:"evidence_refs"`
	}
	if err := decodeModelJSONLenient(text, &value); err != nil {
		return contract.CheckResult{}, err
	}
	switch value.Verdict {
	case "pass", "repair", "needs_human_review", "blocked":
	default:
		return contract.CheckResult{}, fmt.Errorf("unsupported checker verdict %q", value.Verdict)
	}
	evidenceRefs := append([]string{}, value.EvidenceRefs...)
	if strings.TrimSpace(value.EvidenceRef) != "" {
		evidenceRefs = append(evidenceRefs, value.EvidenceRef)
	}
	return contract.CheckResult{Version: contract.Version, SessionID: sessionID, CallID: callID, Phase: phase, Verdict: value.Verdict, Findings: value.Findings, EvidenceRefs: contract.NormalizeStrings(evidenceRefs)}, nil
}

func sameCheckerSemantics(left, right contract.CheckResult) bool {
	leftPayload, leftErr := contract.CanonicalJSON(struct {
		Verdict      string                  `json:"verdict"`
		Findings     []contract.CheckFinding `json:"findings"`
		EvidenceRefs []string                `json:"evidence_refs"`
	}{left.Verdict, left.Findings, contract.NormalizeStrings(left.EvidenceRefs)})
	rightPayload, rightErr := contract.CanonicalJSON(struct {
		Verdict      string                  `json:"verdict"`
		Findings     []contract.CheckFinding `json:"findings"`
		EvidenceRefs []string                `json:"evidence_refs"`
	}{right.Verdict, right.Findings, contract.NormalizeStrings(right.EvidenceRefs)})
	return leftErr == nil && rightErr == nil && bytes.Equal(leftPayload, rightPayload)
}

func addMoney(left, right contract.Money) contract.Money {
	if left.Amount == 0 {
		return right
	}
	if right.Amount == 0 {
		return left
	}
	if strings.EqualFold(left.Currency, right.Currency) {
		return contract.Money{Amount: left.Amount + right.Amount, Currency: left.Currency}
	}
	return left
}

var ErrIdeaBriefFormat = errors.New("idea-brief-format-invalid")

type ideaBriefRequirements []string

func (requirements *ideaBriefRequirements) UnmarshalJSON(data []byte) error {
	var stringsOnly []string
	if err := json.Unmarshal(data, &stringsOnly); err == nil {
		*requirements = contract.NormalizeStrings(stringsOnly)
		return nil
	}
	var structured []struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(data, &structured); err != nil {
		return err
	}
	values := make([]string, 0, len(structured))
	for _, item := range structured {
		if strings.TrimSpace(item.Description) == "" {
			return errors.New("structured requirement description is empty")
		}
		values = append(values, item.Description)
	}
	*requirements = contract.NormalizeStrings(values)
	return nil
}

func parseIdeaBrief(text, rawRequest string) (contract.IdeaBrief, error) {
	var value struct {
		IntentSummary       string                `json:"intent_summary"`
		RunRequired         *bool                 `json:"run_required"`
		StateChangeRequired *bool                 `json:"state_change_required"`
		Requirements        ideaBriefRequirements `json:"requirements"`
		NonGoals            []string              `json:"non_goals"`
		Facts               []contract.Fact       `json:"facts"`
		Unknowns            []string              `json:"unknowns"`
		EvidenceRefs        []string              `json:"evidence_refs"`
	}
	if err := decodeModelJSON(text, &value); err != nil {
		return contract.IdeaBrief{}, fmt.Errorf("%w: invalid Idea Brief candidate: %v", ErrIdeaBriefFormat, err)
	}
	if strings.TrimSpace(value.IntentSummary) == "" {
		return contract.IdeaBrief{}, fmt.Errorf("%w: intent_summary is empty", ErrIdeaBriefFormat)
	}
	if len(value.Requirements) == 0 {
		return contract.IdeaBrief{}, fmt.Errorf("%w: requirements is empty", ErrIdeaBriefFormat)
	}
	if value.StateChangeRequired == nil {
		// Compatibility for Alpha.7 receipts and deterministic test providers.
		// New alignment prompts always emit the field; old task-only outputs were
		// produced after an explicit Execute admission and therefore mean true.
		stateChangeRequired := true
		value.StateChangeRequired = &stateChangeRequired
	}
	if value.RunRequired == nil {
		// Earlier receipts equated read-only understanding with transient
		// exploration. Preserve that meaning while allowing new receipts to
		// represent a durable read-only Run explicitly.
		runRequired := *value.StateChangeRequired
		value.RunRequired = &runRequired
	}
	return contract.NormalizeBrief(contract.IdeaBrief{
		Version: contract.Version, ID: "idea-candidate", RawRequest: rawRequest,
		IntentSummary: value.IntentSummary, RunRequired: value.RunRequired, StateChangeRequired: value.StateChangeRequired,
		Requirements: []string(value.Requirements), NonGoals: value.NonGoals, Facts: value.Facts,
		Unknowns: value.Unknowns, EvidenceRefs: value.EvidenceRefs,
	}), nil
}

func parseSpecCheckResult(text string, frame semantic.MeaningFrame, sessionID string) (semantic.SpecCheckResult, error) {
	var value struct {
		Verdict      semantic.SpecCheckVerdict `json:"verdict"`
		Findings     []semantic.SpecFinding    `json:"findings"`
		EvidenceRefs []string                  `json:"evidence_refs"`
	}
	if err := decodeModelJSON(text, &value); err != nil {
		return semantic.SpecCheckResult{}, fmt.Errorf("invalid spec checker output: %w", err)
	}
	hash, err := semantic.MeaningFrameSHA256(frame)
	if err != nil {
		return semantic.SpecCheckResult{}, err
	}
	result := semantic.SpecCheckResult{
		Version: semantic.SpecCheckVersion, MeaningFrameSHA256: hash,
		Verdict: value.Verdict, Findings: value.Findings,
		EvidenceRefs: contract.NormalizeStrings(value.EvidenceRefs),
		SessionID:    sessionID, CallID: "spec-check-1",
	}
	if err := semantic.ValidateSpecCheck(frame, result); err != nil {
		return semantic.SpecCheckResult{}, err
	}
	return result, nil
}

func parseCheckResult(text, sessionID, callID string, phases ...string) (contract.CheckResult, error) {
	phase := "postcheck"
	if len(phases) > 0 && strings.TrimSpace(phases[0]) != "" {
		phase = phases[0]
	}
	var value struct {
		Verdict      string                  `json:"verdict"`
		Findings     []contract.CheckFinding `json:"findings"`
		EvidenceRef  string                  `json:"evidence_ref"`
		EvidenceRefs []string                `json:"evidence_refs"`
	}
	if err := decodeModelJSON(text, &value); err != nil {
		return contract.CheckResult{}, err
	}
	switch value.Verdict {
	case "pass", "repair", "needs_human_review", "blocked":
	default:
		return contract.CheckResult{}, fmt.Errorf("unsupported checker verdict %q", value.Verdict)
	}
	evidenceRefs := append([]string{}, value.EvidenceRefs...)
	if strings.TrimSpace(value.EvidenceRef) != "" {
		evidenceRefs = append(evidenceRefs, value.EvidenceRef)
	}
	return contract.CheckResult{
		Version: contract.Version, SessionID: sessionID, CallID: callID, Phase: phase,
		Verdict: value.Verdict, Findings: value.Findings, EvidenceRefs: contract.NormalizeStrings(evidenceRefs),
	}, nil
}

func decodeModelJSON(text string, target any) error {
	text = strings.TrimSpace(text)
	// Models sometimes explain their reasoning before a final fenced JSON
	// object. Prefer explicit JSON fences so braces in prose cannot widen the
	// decoder slice into invalid mixed content.
	for remainder := text; ; {
		start := strings.Index(remainder, "```json")
		if start < 0 {
			break
		}
		block := remainder[start+len("```json"):]
		end := strings.Index(block, "```")
		if end < 0 {
			break
		}
		if err := decodeStrictJSONObject(strings.TrimSpace(block[:end]), target); err == nil {
			return nil
		}
		remainder = block[end+3:]
	}
	if strings.HasPrefix(text, "```") {
		if newline := strings.IndexByte(text, '\n'); newline >= 0 {
			text = text[newline+1:]
		}
		text = strings.TrimSuffix(strings.TrimSpace(text), "```")
	}
	var lastErr error
	for end := len(text); end > 0; {
		start := strings.LastIndexByte(text[:end], '{')
		if start < 0 {
			break
		}
		decoder := json.NewDecoder(strings.NewReader(text[start:]))
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err == nil && len(raw) > 0 && raw[0] == '{' {
			if err := decodeStrictJSONObject(string(raw), target); err == nil {
				return nil
			} else {
				lastErr = err
			}
		} else if err != nil {
			lastErr = err
		}
		end = start
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("response contains no JSON object")
}

// decodeModelJSONLenient exists only to preserve the already-recognized
// Checker semantics while a one-shot formatter removes an unknown field. The
// result is never used as authority unless the repaired response passes the
// strict decoder as well.
func decodeModelJSONLenient(text string, target any) error {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```") {
		if newline := strings.IndexByte(text, '\n'); newline >= 0 {
			text = text[newline+1:]
		}
		text = strings.TrimSuffix(strings.TrimSpace(text), "```")
	}
	start := strings.IndexByte(text, '{')
	end := strings.LastIndexByte(text, '}')
	if start < 0 || end < start {
		return errors.New("response contains no JSON object")
	}
	return json.Unmarshal([]byte(text[start:end+1]), target)
}

func decodeStrictJSONObject(text string, target any) error {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	return dec.Decode(target)
}

type capturedEvent struct {
	Kind     int         `json:"kind"`
	Text     string      `json:"text,omitempty"`
	Detail   string      `json:"detail,omitempty"`
	Source   string      `json:"source,omitempty"`
	Tool     *event.Tool `json:"tool,omitempty"`
	Usage    any         `json:"usage,omitempty"`
	Cost     float64     `json:"cost,omitempty"`
	Currency string      `json:"currency,omitempty"`
	Cache    any         `json:"cache,omitempty"`
	Error    string      `json:"error,omitempty"`
}

type captureSink struct {
	mu       sync.Mutex
	events   []capturedEvent
	message  string
	messages []string
	cost     float64
	currency string
}

func (s *captureSink) Emit(e event.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := capturedEvent{Kind: int(e.Kind), Text: e.Text, Detail: e.Detail, Source: e.Source, Cache: e.CacheDiagnostics}
	if e.Tool.ID != "" || e.Tool.Name != "" {
		toolCopy := e.Tool
		record.Tool = &toolCopy
	}
	if e.Usage != nil {
		record.Usage = e.Usage
		record.Cost = e.Pricing.Cost(e.Usage)
		record.Currency = e.Pricing.Symbol()
		s.cost += record.Cost
		if record.Currency != "" {
			s.currency = normalizeCurrency(record.Currency)
		}
	}
	if e.Err != nil {
		record.Error = e.Err.Error()
	}
	if e.Kind == event.Message && strings.TrimSpace(e.Text) != "" {
		s.message = e.Text
		s.messages = append(s.messages, e.Text)
	}
	s.events = append(s.events, record)
}

func (s *captureSink) LastMessage() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.message
}

func (s *captureSink) Messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.messages...)
}

func (s *captureSink) Cost() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cost
}

func (s *captureSink) Money() contract.Money {
	s.mu.Lock()
	defer s.mu.Unlock()
	return contract.Money{Amount: s.cost, Currency: s.currency}
}

func normalizeCurrency(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "¥", "￥", "RMB", "CNY":
		return "CNY"
	case "$", "USD":
		return "USD"
	default:
		return strings.ToUpper(strings.TrimSpace(value))
	}
}

func (s *captureSink) JSONL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out bytes.Buffer
	for _, record := range s.events {
		data, _ := json.Marshal(record)
		out.Write(data)
		out.WriteByte('\n')
	}
	return out.String()
}

func SessionDir(root, role string) string {
	return filepath.Join(root, "agent-sessions", role)
}
