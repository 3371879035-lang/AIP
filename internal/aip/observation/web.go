package observation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"reasonix/internal/aip/semantic"
)

const PlaywrightCLIVersion = "0.1.9"

type WebOptions struct {
	Tool     ToolSpec
	Runner   CommandRunner
	Launcher ProcessLauncher
	Probe    ReadyProbe
}

type WebObserver struct {
	tool     ToolSpec
	runner   CommandRunner
	launcher ProcessLauncher
	probe    ReadyProbe
	sequence atomic.Uint64
	mu       sync.Mutex
	sessions map[string]*webSession
}

type webSession struct {
	request Request
	process ManagedProcess
	config  string
	cliSeq  int
}

func NewWebObserver(options WebOptions) *WebObserver {
	if options.Tool.Version == "" {
		options.Tool.Version = PlaywrightCLIVersion
	}
	if options.Runner == nil {
		options.Runner = execCommandRunner{}
	}
	if options.Launcher == nil {
		options.Launcher = execProcessLauncher{}
	}
	if options.Probe == nil {
		options.Probe = httpReadyProbe{}
	}
	return &WebObserver{tool: options.Tool, runner: options.Runner, launcher: options.Launcher, probe: options.Probe, sessions: map[string]*webSession{}}
}

func (o *WebObserver) Preflight(ctx context.Context, request Request) (PreflightResult, error) {
	result := PreflightResult{Observer: "playwright-cli", Version: o.tool.Version}
	if request.Plan.Target != semantic.TargetWeb {
		return result, fmt.Errorf("playwright observer only supports web targets")
	}
	if strings.TrimSpace(o.tool.Executable) == "" {
		return result, fmt.Errorf("playwright CLI executable is missing")
	}
	output, err := o.runner.Run(ctx, CommandInvocation{Executable: o.tool.Executable, Args: append(append([]string{}, o.tool.PrefixArgs...), "--version"), Dir: request.WorkspaceRoot})
	if err != nil || output.ExitCode != 0 || !strings.Contains(string(output.Stdout)+string(output.Stderr), o.tool.Version) {
		return result, fmt.Errorf("playwright CLI %s is unavailable", o.tool.Version)
	}
	result.Ready = true
	return result, nil
}

func (o *WebObserver) Start(ctx context.Context, request Request) (Session, error) {
	if err := os.MkdirAll(request.ArtifactsDir, 0o755); err != nil {
		return Session{}, err
	}
	workingDir, err := observationWorkingDir(request.WorkspaceRoot, request.Start.WorkingDirectory)
	if err != nil {
		return Session{}, err
	}
	configPath := filepath.Join(request.ArtifactsDir, "playwright.config.json")
	if err := writePlaywrightConfig(configPath, request.Start.BaseURL, request.ArtifactsDir); err != nil {
		return Session{}, err
	}
	process, err := o.launcher.Start(ctx, ProcessStart{
		Executable: request.Start.Executable, Args: append([]string(nil), request.Start.Args...), Dir: workingDir, Env: request.Start.Env,
		StdoutPath: filepath.Join(request.ArtifactsDir, "application.stdout.log"), StderrPath: filepath.Join(request.ArtifactsDir, "application.stderr.log"),
	})
	if err != nil {
		return Session{}, err
	}
	timeout := request.Start.ReadyTimeoutMillis
	if timeout <= 0 {
		timeout = 30000
	}
	if err := o.probe.Wait(ctx, request.Start.BaseURL, timeout); err != nil {
		_ = process.Stop()
		return Session{}, err
	}
	id := fmt.Sprintf("aip-web-%d-%d", process.PID(), o.sequence.Add(1))
	state := &webSession{request: request, process: process, config: configPath}
	o.mu.Lock()
	o.sessions[id] = state
	o.mu.Unlock()
	args := []string{"open", request.Start.BaseURL, "--browser=chrome"}
	if request.ShowLive {
		args = append(args, "--headed")
	}
	if output, runErr := o.runCLI(ctx, id, state, args...); runErr != nil || output.ExitCode != 0 {
		_ = o.Stop(ctx, Session{ID: id})
		return Session{}, fmt.Errorf("playwright open failed")
	}
	if output, runErr := o.runCLI(ctx, id, state, "tracing-start"); runErr != nil || output.ExitCode != 0 {
		_ = o.Stop(ctx, Session{ID: id})
		return Session{}, fmt.Errorf("playwright trace start failed")
	}
	if request.ShowLive {
		_, _ = o.runner.Run(ctx, CommandInvocation{Executable: o.tool.Executable, Args: append(append([]string{}, o.tool.PrefixArgs...), "show"), Dir: request.WorkspaceRoot})
	}
	return Session{ID: id, Target: semantic.TargetWeb, ProcessID: process.PID(), BaseURL: request.Start.BaseURL, Observer: "playwright-cli", ObserverVersion: o.tool.Version}, nil
}

func (o *WebObserver) Execute(ctx context.Context, session Session, interaction semantic.InteractionCase) (CaseReceipt, error) {
	state, err := o.state(session.ID)
	if err != nil {
		return CaseReceipt{}, err
	}
	receipt := CaseReceipt{CaseID: interaction.ID, Passed: true}
	for _, action := range interaction.Actions {
		result := o.executeAction(ctx, session.ID, state, action)
		receipt.Actions = append(receipt.Actions, result)
		if !result.Passed {
			receipt.Passed = false
			receipt.StopReason = "interaction-action-failed"
			return receipt, nil
		}
	}
	for _, assertion := range interaction.Assertions {
		result := o.executeAssertion(ctx, session.ID, state, interaction.ID, assertion)
		receipt.Assertions = append(receipt.Assertions, result)
		if !result.Passed {
			receipt.Passed = false
			receipt.StopReason = "interaction-assertion-failed"
		}
	}
	base := safeArtifactName(interaction.ID)
	_, _ = o.runCLI(ctx, session.ID, state, "snapshot", "--filename="+filepath.Join(state.request.ArtifactsDir, base+".snapshot.yml"))
	_, _ = o.runCLI(ctx, session.ID, state, "screenshot", "--filename="+filepath.Join(state.request.ArtifactsDir, base+".png"))
	return receipt, nil
}

func (o *WebObserver) Collect(ctx context.Context, session Session) (Collection, error) {
	state, err := o.state(session.ID)
	if err != nil {
		return Collection{}, err
	}
	console, consoleErr := o.runCLI(ctx, session.ID, state, "console", "debug")
	network, networkErr := o.runCLI(ctx, session.ID, state, "network", "--static")
	_, traceErr := o.runCLI(ctx, session.ID, state, "tracing-stop")
	if consoleErr != nil || networkErr != nil || traceErr != nil {
		return Collection{}, fmt.Errorf("playwright evidence collection failed")
	}
	consoleText := strings.TrimSpace(string(console.Stdout))
	networkText := strings.TrimSpace(string(network.Stdout))
	collection := Collection{Console: consoleText, Network: networkText}
	if err := os.WriteFile(filepath.Join(state.request.ArtifactsDir, "console.json"), console.Stdout, 0o600); err != nil {
		return Collection{}, err
	}
	if err := os.WriteFile(filepath.Join(state.request.ArtifactsDir, "network.json"), network.Stdout, 0o600); err != nil {
		return Collection{}, err
	}
	collection.Findings = externalNetworkFindings(networkText, state.request.Start.BaseURL)
	collection.Artifacts, err = collectArtifacts(state.request.ArtifactsDir)
	return collection, err
}

func (o *WebObserver) CaptureReference(ctx context.Context, request Request) ([]byte, error) {
	session, err := o.Start(ctx, request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = o.Stop(ctx, session) }()
	caseID := "verifier-ui-shell"
	receipt, err := o.Execute(ctx, session, semantic.InteractionCase{ID: caseID, PlanID: request.Plan.ID})
	if err != nil {
		return nil, err
	}
	if !receipt.Passed {
		return nil, fmt.Errorf("unable to capture verifier UI reference: %s", receipt.StopReason)
	}
	if _, err := o.Collect(ctx, session); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(request.ArtifactsDir, safeArtifactName(caseID)+".snapshot.yml"))
}

func (o *WebObserver) Stop(ctx context.Context, session Session) error {
	o.mu.Lock()
	state := o.sessions[session.ID]
	delete(o.sessions, session.ID)
	o.mu.Unlock()
	if state == nil {
		return nil
	}
	_, _ = o.runCLIState(ctx, session.ID, state, "close")
	return state.process.Stop()
}

func (o *WebObserver) executeAction(ctx context.Context, sessionID string, state *webSession, action semantic.InteractionAction) ActionReceipt {
	result := ActionReceipt{ActionID: action.ID, Kind: string(action.Kind)}
	var args []string
	switch action.Kind {
	case semantic.ActionNavigate:
		target, err := resolveLoopbackPath(state.request.Start.BaseURL, action.Path)
		if err != nil {
			result.Error = err.Error()
			return result
		}
		args = []string{"goto", target}
	case semantic.ActionClick, semantic.ActionInvoke:
		locator, err := webLocator(action.Selector)
		if err != nil {
			result.Error = err.Error()
			return result
		}
		args = []string{"click", locator}
	case semantic.ActionFill, semantic.ActionSetValue:
		locator, err := webLocator(action.Selector)
		if err != nil {
			result.Error = err.Error()
			return result
		}
		args = []string{"fill", locator, action.Value}
	case semantic.ActionPress:
		if selectorPresent(action.Selector) {
			locator, err := webLocator(action.Selector)
			if err != nil {
				result.Error = err.Error()
				return result
			}
			if output, err := o.runCLI(ctx, sessionID, state, "click", locator); err != nil || output.ExitCode != 0 {
				result.Error = "failed to focus target"
				return result
			}
		}
		args = []string{"press", action.Key}
	case semantic.ActionWait:
		timer := time.NewTimer(time.Duration(action.WaitMillis) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			result.Error = ctx.Err().Error()
			return result
		case <-timer.C:
			result.Passed = true
			return result
		}
	default:
		result.Error = "unsupported web action"
		return result
	}
	output, err := o.runCLI(ctx, sessionID, state, args...)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Passed = output.ExitCode == 0
	result.Actual = strings.TrimSpace(string(output.Stdout))
	if !result.Passed {
		result.Error = strings.TrimSpace(string(output.Stderr))
	}
	return result
}

func (o *WebObserver) executeAssertion(ctx context.Context, sessionID string, state *webSession, caseID string, assertion semantic.InteractionAssertion) AssertionReceipt {
	result := AssertionReceipt{AssertionID: assertion.ID, Kind: string(assertion.Kind), Expected: assertion.Expected}
	locator, err := webLocator(assertion.Selector)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	if assertion.Kind == semantic.AssertionExists || assertion.Kind == semantic.AssertionNotExists {
		path := filepath.Join(state.request.ArtifactsDir, safeArtifactName(caseID+"-"+assertion.ID)+".yml")
		output, runErr := o.runCLI(ctx, sessionID, state, "snapshot", locator, "--filename="+path)
		if runErr != nil {
			result.Error = runErr.Error()
			return result
		}
		exists := output.ExitCode == 0
		result.Passed = exists == (assertion.Kind == semantic.AssertionExists)
		result.Actual = strconv.FormatBool(exists)
		return result
	}
	property := assertion.Property
	if property == "" {
		property = "text"
	}
	function, ok := webPropertyFunction(property)
	if !ok {
		result.Error = "unsupported property"
		return result
	}
	output, runErr := o.runCLI(ctx, sessionID, state, "eval", function, locator)
	if runErr != nil || output.ExitCode != 0 {
		result.Error = commandOutputError(runErr, output)
		return result
	}
	actual, parseErr := parseCLIResult(output.Stdout)
	if parseErr != nil {
		result.Error = parseErr.Error()
		return result
	}
	result.Actual = actual
	if assertion.Kind == semantic.AssertionContains {
		result.Passed = strings.Contains(actual, assertion.Expected)
	} else {
		result.Passed = actual == assertion.Expected
	}
	return result
}

func (o *WebObserver) runCLI(ctx context.Context, sessionID string, state *webSession, args ...string) (CommandOutput, error) {
	return o.runCLIState(ctx, sessionID, state, args...)
}

func (o *WebObserver) runCLIState(ctx context.Context, sessionID string, state *webSession, args ...string) (CommandOutput, error) {
	state.cliSeq++
	allArgs := append([]string{}, o.tool.PrefixArgs...)
	allArgs = append(allArgs, "--json", "-s="+sessionID)
	if len(args) > 0 && args[0] == "open" {
		allArgs = append(allArgs, "--config="+state.config)
	}
	allArgs = append(allArgs, args...)
	origin, _ := originOf(state.request.Start.BaseURL)
	env := map[string]string{
		"PLAYWRIGHT_MCP_ALLOWED_ORIGINS":       origin,
		"PLAYWRIGHT_MCP_BLOCK_SERVICE_WORKERS": "true",
		"PLAYWRIGHT_MCP_OUTPUT_DIR":            state.request.ArtifactsDir,
		"PLAYWRIGHT_MCP_SAVE_TRACE":            "true",
	}
	output, err := o.runner.Run(ctx, CommandInvocation{Executable: o.tool.Executable, Args: allArgs, Dir: state.request.WorkspaceRoot, Env: env})
	name := fmt.Sprintf("playwright-%03d-%s.json", state.cliSeq, safeArtifactName(firstArg(args)))
	transcript := append(append([]byte(nil), output.Stdout...), output.Stderr...)
	_ = os.WriteFile(filepath.Join(state.request.ArtifactsDir, name), transcript, 0o600)
	if err == nil && output.ExitCode == 0 {
		if cliErr := playwrightCLIError(output.Stdout); cliErr != nil {
			return output, cliErr
		}
	}
	return output, err
}

func playwrightCLIError(data []byte) error {
	var envelope struct {
		IsError bool            `json:"isError"`
		Error   json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil || !envelope.IsError {
		return nil
	}
	message := strings.TrimSpace(string(envelope.Error))
	var text string
	if json.Unmarshal(envelope.Error, &text) == nil {
		message = strings.TrimSpace(text)
	}
	if message == "" {
		message = "unknown tool error"
	}
	return fmt.Errorf("playwright CLI reported error: %s", message)
}

func (o *WebObserver) state(id string) (*webSession, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	state := o.sessions[id]
	if state == nil {
		return nil, fmt.Errorf("unknown web observation session")
	}
	return state, nil
}

type httpReadyProbe struct{}

func (httpReadyProbe) Wait(ctx context.Context, rawURL string, timeoutMillis int) error {
	deadline := time.Now().Add(time.Duration(timeoutMillis) * time.Millisecond)
	client := &http.Client{Timeout: time.Second, CheckRedirect: func(request *http.Request, via []*http.Request) error {
		if err := validateLoopbackURL(request.URL.String()); err != nil {
			return err
		}
		return nil
	}}
	for time.Now().Before(deadline) {
		request, _ := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		response, err := client.Do(request)
		if err == nil {
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
			if response.StatusCode < 500 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("loopback application did not become ready")
}

func writePlaywrightConfig(path, baseURL, outputDir string) error {
	origin, err := originOf(baseURL)
	if err != nil {
		return err
	}
	config := map[string]any{
		"browser":   map[string]any{"browserName": "chromium", "isolated": true},
		"outputDir": outputDir, "outputMode": "file", "codegen": "none",
		"network": map[string]any{"allowedOrigins": []string{origin}},
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

func observationWorkingDir(root, relative string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	candidate := root
	if strings.TrimSpace(relative) != "" {
		if filepath.IsAbs(relative) {
			candidate = filepath.Clean(relative)
		} else {
			candidate = filepath.Join(root, relative)
		}
	}
	rel, err := filepath.Rel(root, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("observation working directory escapes the isolated workspace")
	}
	return candidate, nil
}

func resolveLoopbackPath(baseURL, path string) (string, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	reference, err := url.Parse(path)
	if err != nil || reference.IsAbs() || reference.Host != "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return "", fmt.Errorf("navigation path is not local")
	}
	resolved := base.ResolveReference(reference)
	if err := validateLoopbackURL(resolved.String()); err != nil || !strings.EqualFold(resolved.Host, base.Host) {
		return "", fmt.Errorf("navigation escaped the loopback application")
	}
	return resolved.String(), nil
}

var safeLocatorToken = regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`)

func webLocator(selector semantic.InteractionSelector) (string, error) {
	switch {
	case selector.TestID != "":
		return "getByTestId(" + strconv.Quote(selector.TestID) + ")", nil
	case selector.Role != "":
		if !safeLocatorToken.MatchString(selector.Role) {
			return "", fmt.Errorf("unsafe role selector")
		}
		locator := "getByRole(" + strconv.Quote(selector.Role)
		if selector.Name != "" {
			locator += ", { name: " + strconv.Quote(selector.Name) + " }"
		}
		return locator + ")", nil
	case selector.AutomationID != "":
		if !safeLocatorToken.MatchString(selector.AutomationID) {
			return "", fmt.Errorf("unsafe automation id")
		}
		css := `[data-automation-id="` + selector.AutomationID + `"]`
		return "locator(" + strconv.Quote(css) + ")", nil
	case selector.Name != "":
		return "getByText(" + strconv.Quote(selector.Name) + ", { exact: true })", nil
	default:
		return "", fmt.Errorf("accessible web selector is required")
	}
}

func selectorPresent(selector semantic.InteractionSelector) bool {
	return selector.AutomationID != "" || selector.TestID != "" || selector.Role != "" || selector.Name != ""
}

func webPropertyFunction(property string) (string, bool) {
	functions := map[string]string{
		"text":     `el => (el.textContent ?? '').trim()`,
		"value":    `el => ('value' in el ? String(el.value) : '')`,
		"name":     `el => (el.getAttribute('aria-label') ?? el.textContent ?? '').trim()`,
		"role":     `el => el.getAttribute('role') ?? ''`,
		"enabled":  `el => String(!el.disabled)`,
		"checked":  `el => String(Boolean(el.checked))`,
		"selected": `el => String(Boolean(el.selected))`,
		"visible":  `el => String(Boolean(el.offsetWidth || el.offsetHeight || el.getClientRects().length))`,
	}
	function, ok := functions[property]
	return function, ok
}

func parseCLIResult(data []byte) (string, error) {
	var envelope struct {
		Result any `json:"result"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return "", fmt.Errorf("invalid playwright JSON result: %w", err)
	}
	switch value := envelope.Result.(type) {
	case string:
		// playwright-cli serializes eval's string result once more inside the
		// JSON envelope. Decode that scalar layer so assertions compare the DOM
		// value rather than the CLI representation of that value.
		var decoded string
		if json.Unmarshal([]byte(value), &decoded) == nil {
			return decoded, nil
		}
		return value, nil
	case bool, float64:
		return fmt.Sprint(value), nil
	default:
		encoded, err := json.Marshal(value)
		return string(encoded), err
	}
}

func commandOutputError(runErr error, output CommandOutput) string {
	if runErr != nil {
		return runErr.Error()
	}
	if message := strings.TrimSpace(string(output.Stderr)); message != "" {
		return message
	}
	return fmt.Sprintf("Playwright command exited with code %d", output.ExitCode)
}

func collectArtifacts(root string) ([]Artifact, error) {
	artifacts := []Artifact{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		artifacts = append(artifacts, Artifact{Kind: artifactKind(path), Path: filepath.ToSlash(relative), SHA256: hex.EncodeToString(sum[:])})
		return nil
	})
	return artifacts, err
}

func artifactKind(path string) string {
	lower := strings.ToLower(filepath.Base(path))
	switch {
	case strings.HasSuffix(lower, ".png"):
		return "screenshot"
	case strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml"):
		return "accessibility-snapshot"
	case strings.HasSuffix(lower, ".zip"):
		return "trace"
	case strings.Contains(lower, "console"):
		return "console"
	case strings.Contains(lower, "network") || strings.Contains(lower, "request"):
		return "network"
	case strings.HasSuffix(lower, ".log"):
		return "process-log"
	default:
		return "observer"
	}
}

func externalNetworkFindings(output, baseURL string) []string {
	base, err := url.Parse(baseURL)
	if err != nil {
		return []string{"invalid observation base URL"}
	}
	matcher := regexp.MustCompile(`https?://[^\s"'<>]+`)
	findings := []string{}
	for _, raw := range matcher.FindAllString(output, -1) {
		parsed, err := url.Parse(strings.TrimRight(raw, ",.;)"))
		if err == nil && !strings.EqualFold(parsed.Host, base.Host) {
			findings = append(findings, "external request observed: "+parsed.Scheme+"://"+parsed.Host)
		}
	}
	return uniqueStrings(findings)
}

func originOf(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid origin")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func safeArtifactName(value string) string {
	var builder strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			builder.WriteRune(r)
		} else {
			builder.WriteByte('_')
		}
	}
	if builder.Len() == 0 {
		return "evidence"
	}
	return builder.String()
}

func firstArg(args []string) string {
	if len(args) == 0 {
		return "command"
	}
	return args[0]
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	result := []string{}
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}
