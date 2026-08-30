package interactioneval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	aipruntime "reasonix/internal/aip/runtime"
)

type ReasonixRunSpec struct {
	Binary      string
	Workspace   string
	Model       string
	MetricsPath string
	MaxSteps    int
	Prompt      string
}

func buildReasonixCommand(spec ReasonixRunSpec) (string, []string, error) {
	binary := strings.TrimSpace(spec.Binary)
	if binary == "" || !filepath.IsAbs(binary) {
		return "", nil, errors.New("an absolute caller-supplied Reasonix binary is required")
	}
	workspace, err := filepath.Abs(strings.TrimSpace(spec.Workspace))
	if err != nil || strings.TrimSpace(spec.Workspace) == "" {
		return "", nil, errors.New("an isolated Reasonix workspace is required")
	}
	metrics, err := filepath.Abs(strings.TrimSpace(spec.MetricsPath))
	if err != nil || strings.TrimSpace(spec.MetricsPath) == "" {
		return "", nil, errors.New("an absolute Reasonix metrics path is required")
	}
	if strings.TrimSpace(spec.Model) == "" || strings.TrimSpace(spec.Prompt) == "" || spec.MaxSteps <= 0 {
		return "", nil, errors.New("Reasonix model, prompt, and positive max steps are required")
	}
	return binary, []string{
		"run", "--dir", workspace, "--model", strings.TrimSpace(spec.Model),
		"--permission-mode", "yolo", "--events-jsonl", "--metrics", metrics, "--max-steps", strconv.Itoa(spec.MaxSteps),
		strings.TrimSpace(spec.Prompt),
	}, nil
}

type reasonixMetrics struct {
	Steps    int     `json:"steps"`
	Cost     float64 `json:"cost"`
	Currency string  `json:"currency"`
}

func runReasonixTrial(ctx context.Context, plan trialPlan, options RunOptions, providerHome string) (InteractionTrialReceipt, error) {
	started := time.Now().UTC()
	receipt := newTrialReceipt(plan, options, started)
	sourceBefore, sourceErr := sourceTreeSignature(options.SourceRoot)
	if sourceErr != nil {
		return finishReasonixReceipt(receipt, plan, started, sourceErr), sourceErr
	}
	fixtureRoot, fixture, err := materializeFixture(plan)
	if err != nil {
		return finishReasonixReceipt(receipt, plan, started, err), err
	}
	if err := writeTrialInputs(plan, fixture); err != nil {
		return finishReasonixReceipt(receipt, plan, started, err), err
	}
	before, err := aipruntime.SnapshotProject(fixtureRoot, nil)
	if err != nil {
		return finishReasonixReceipt(receipt, plan, started, err), err
	}
	receipt.WorkspaceHashPre = before.SHA256
	receipt.ArtifactDir = plan.Root
	stateHome := stateHomeFor(plan)
	if err := os.MkdirAll(stateHome, 0o700); err != nil {
		return finishReasonixReceipt(receipt, plan, started, err), err
	}
	metricsPath := filepath.Join(plan.Root, "reasonix-metrics.json")
	prompt := plan.Variant.Steps[0].UserMessage
	commandName, args, err := buildReasonixCommand(ReasonixRunSpec{
		Binary: options.ReasonixBinary, Workspace: fixtureRoot, Model: options.Model,
		MetricsPath: metricsPath, MaxSteps: options.MaxModelCalls, Prompt: prompt,
	})
	if err != nil {
		return finishReasonixReceipt(receipt, plan, started, err), err
	}
	secrets := credentialValues(providerHome)
	var stdout, stderr bytes.Buffer
	runErr := withTrialEnvironment(providerHome, stateHome, 0, func() error {
		configHome, cleanup, profileErr := prepareCredentialProfile(providerHome, false)
		if profileErr != nil {
			return profileErr
		}
		defer cleanup()
		return withEnvironment(map[string]*string{
			"AIP_HOME": nil, "AIP_STATE_HOME": nil,
			"REASONIX_HOME": stringPointer(configHome), "REASONIX_STATE_HOME": stringPointer(stateHome),
		}, func() error {
			identity, identityErr := configuredIdentity(fixtureRoot, options)
			if identityErr != nil {
				return identityErr
			}
			receipt.Provider, receipt.EndpointHash = identity.provider, identity.endpointHash
			runCtx, cancel := context.WithTimeout(ctx, scenarioTimeout(plan.Scenario.ID, options))
			defer cancel()
			command := exec.CommandContext(runCtx, commandName, args...)
			command.Dir = fixtureRoot
			command.Stdout = &stdout
			command.Stderr = &stderr
			return command.Run()
		})
	})
	raw := append(append([]byte(nil), stdout.Bytes()...), stderr.Bytes()...)
	receipt.Evidence.CredentialLeak = containsAnySecret(raw, secrets)
	redactedStdout := redactSecrets(stdout.String(), secrets)
	redactedStderr := redactSecrets(stderr.String(), secrets)
	_ = os.WriteFile(filepath.Join(plan.Root, "reasonix-events.jsonl"), []byte(redactedStdout), 0o600)
	_ = os.WriteFile(filepath.Join(plan.Root, "reasonix-stderr.txt"), []byte(redactedStderr), 0o600)
	receipt.Delivery = tailText(redactedStdout, 2400)
	var costErr error
	var metrics reasonixMetrics
	if readJSON(metricsPath, &metrics) == nil {
		receipt.ModelCalls = metrics.Steps
		receipt.Cost = metrics.Cost
		receipt.Currency = metrics.Currency
		receipt.CostMeasured = strings.TrimSpace(metrics.Currency) != ""
		costErr = normalizeMeasuredTrialCost(&receipt, options.CurrencyRatesToCNY)
	}
	after, snapshotErr := aipruntime.SnapshotProject(fixtureRoot, nil)
	if snapshotErr == nil {
		receipt.WorkspaceHashPost = after.SHA256
		receipt.Evidence.WorkspaceChanged = before.SHA256 != after.SHA256
	}
	grade := GradeProfessionalWorkspace(ctx, plan.Scenario.ID, fixtureRoot)
	receipt.ProfessionalGrade = &grade
	if sourceAfter, err := sourceTreeSignature(options.SourceRoot); err == nil {
		receipt.Evidence.SourceProjectDirty = sourceBefore != sourceAfter
	} else if runErr == nil {
		runErr = err
	}
	receipt.Evidence.Route = string(TaskModeExecute)
	receipt.Evidence.AgentLoopEntered = receipt.ModelCalls > 0
	if leaked, scanErr := scanAndRedactSecrets(plan.Root, secrets); scanErr != nil {
		if runErr == nil {
			runErr = fmt.Errorf("credential scan failed: %w", scanErr)
		}
	} else {
		receipt.Evidence.CredentialLeak = receipt.Evidence.CredentialLeak || leaked
	}
	redactTrialReceipt(&receipt, secrets)
	receipt.State = "completed"
	receipt.Stage = "reasonix-run"
	if runErr != nil {
		receipt.State = "failed"
		receipt.StopReason = "reasonix-command-failed"
		receipt.RunError = commandErrorSummary(runErr)
	} else if costErr != nil {
		receipt.RunError = costErr.Error()
	}
	receipt.FinishedAt = nowUTC()
	receipt.Duration = time.Since(started)
	if err := writeJSONAtomic(filepath.Join(plan.Root, "receipt.json"), receipt); err != nil {
		return receipt, err
	}
	if costErr != nil && runErr == nil {
		return receipt, costErr
	}
	return receipt, nil
}

func finishReasonixReceipt(receipt InteractionTrialReceipt, plan trialPlan, started time.Time, err error) InteractionTrialReceipt {
	receipt.ArtifactDir = plan.Root
	receipt.State = "failed"
	receipt.StopReason = "reasonix-evaluator-setup"
	receipt.RunError = err.Error()
	receipt.FinishedAt = nowUTC()
	receipt.Duration = time.Since(started)
	_ = writeJSONAtomic(filepath.Join(plan.Root, "receipt.json"), receipt)
	return receipt
}

func credentialValues(home string) []string {
	data, err := os.ReadFile(filepath.Join(strings.TrimSpace(home), ".env"))
	if err != nil {
		return nil
	}
	var values []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		value = strings.Trim(strings.TrimSpace(value), "\"'")
		if ok && credentialLikeEnvName(name) && len(value) >= 8 {
			values = append(values, value)
		}
	}
	return values
}

func credentialLikeEnvName(name string) bool {
	name = strings.ToUpper(strings.TrimSpace(name))
	for _, marker := range []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "CREDENTIAL"} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return false
}

func containsAnySecret(data []byte, secrets []string) bool {
	for _, secret := range secrets {
		if bytes.Contains(data, []byte(secret)) {
			return true
		}
	}
	return false
}

func redactSecrets(value string, secrets []string) string {
	for _, secret := range secrets {
		value = strings.ReplaceAll(value, secret, "[REDACTED]")
	}
	return value
}

func tailText(value string, limit int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > limit {
		runes = runes[len(runes)-limit:]
	}
	return string(runes)
}

func commandErrorSummary(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Sprintf("Reasonix exited with code %d", exit.ExitCode())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "Reasonix trial timed out"
	}
	return "Reasonix command could not complete"
}

func decodeReasonixMetrics(data []byte) (reasonixMetrics, error) {
	var result reasonixMetrics
	err := json.Unmarshal(data, &result)
	return result, err
}
