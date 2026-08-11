package observation

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"reasonix/internal/aip/semantic"
)

const WinappCLIVersion = "0.3.1"

type WindowsOptions struct {
	Tool     ToolSpec
	Runner   CommandRunner
	Launcher ProcessLauncher
}

type WindowsObserver struct {
	tool     ToolSpec
	runner   CommandRunner
	launcher ProcessLauncher
	sequence atomic.Uint64
	mu       sync.Mutex
	sessions map[string]*windowsSession
}

type windowsSession struct {
	request    Request
	process    ManagedProcess
	hwnd       uint64
	root       *windowsRootElement
	accessible bool
	cliSeq     int
}

type windowsRootElement struct {
	Type         string
	Name         string
	AutomationID string
	Enabled      bool
	Offscreen    bool
}

func NewWindowsObserver(options WindowsOptions) *WindowsObserver {
	if options.Tool.Version == "" {
		options.Tool.Version = WinappCLIVersion
	}
	if options.Runner == nil {
		options.Runner = execCommandRunner{}
	}
	if options.Launcher == nil {
		options.Launcher = execProcessLauncher{}
	}
	return &WindowsObserver{tool: options.Tool, runner: options.Runner, launcher: options.Launcher, sessions: map[string]*windowsSession{}}
}

func (o *WindowsObserver) Preflight(ctx context.Context, request Request) (PreflightResult, error) {
	result := PreflightResult{Observer: "winapp-cli", Version: o.tool.Version}
	if request.Plan.Target != semantic.TargetWindows {
		return result, fmt.Errorf("winapp observer only supports windows targets")
	}
	if strings.TrimSpace(o.tool.Executable) == "" {
		return result, fmt.Errorf("winapp CLI executable is missing")
	}
	output, err := o.runner.Run(ctx, CommandInvocation{Executable: o.tool.Executable, Args: append(append([]string{}, o.tool.PrefixArgs...), "--version"), Dir: request.WorkspaceRoot, Env: winappEnvironment()})
	if err != nil || output.ExitCode != 0 || !strings.Contains(string(output.Stdout)+string(output.Stderr), o.tool.Version) {
		return result, fmt.Errorf("winapp CLI %s is unavailable", o.tool.Version)
	}
	result.Ready = true
	return result, nil
}

func (o *WindowsObserver) Start(ctx context.Context, request Request) (Session, error) {
	if err := os.MkdirAll(request.ArtifactsDir, 0o755); err != nil {
		return Session{}, err
	}
	workingDir, err := observationWorkingDir(request.WorkspaceRoot, request.Start.WorkingDirectory)
	if err != nil {
		return Session{}, err
	}
	process, err := o.launcher.Start(ctx, ProcessStart{
		Executable: request.Start.Executable, Args: append([]string(nil), request.Start.Args...), Dir: workingDir, Env: request.Start.Env,
		StdoutPath: filepath.Join(request.ArtifactsDir, "application.stdout.log"), StderrPath: filepath.Join(request.ArtifactsDir, "application.stderr.log"),
	})
	if err != nil {
		return Session{}, err
	}
	id := fmt.Sprintf("aip-windows-%d-%d", process.PID(), o.sequence.Add(1))
	state := &windowsSession{request: request, process: process}
	o.mu.Lock()
	o.sessions[id] = state
	o.mu.Unlock()

	timeout := request.Start.ReadyTimeoutMillis
	if timeout <= 0 {
		timeout = 30000
	}
	deadline := time.Now().Add(time.Duration(timeout) * time.Millisecond)
	for {
		windows, listErr := o.runWinapp(ctx, id, state, "ui", "list-windows", "-a", strconv.Itoa(process.PID()))
		if listErr == nil && windows.ExitCode == 0 {
			if hwnd, parseErr := parseFirstHWND(windows.Stdout); parseErr == nil && hwnd != 0 {
				inspect, inspectErr := o.runWinapp(ctx, id, state, "ui", "inspect", "-w", strconv.FormatUint(hwnd, 10), "--depth", "8")
				if inspectErr == nil && inspect.ExitCode == 0 {
					state.hwnd = hwnd
					state.root, _ = parseWindowsRoot(inspect.Stdout, hwnd)
					state.accessible = true
					break
				}
			}
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			_ = o.Stop(ctx, Session{ID: id})
			return Session{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !state.accessible && !request.Plan.ManualFallback {
		_ = o.Stop(ctx, Session{ID: id})
		return Session{}, fmt.Errorf("windows UI Automation tree is unavailable")
	}
	return Session{
		ID: id, Target: semantic.TargetWindows, ProcessID: process.PID(), WindowHandle: state.hwnd,
		Observer: "winapp-cli", ObserverVersion: o.tool.Version, AutomationAvailable: state.accessible,
	}, nil
}

func (o *WindowsObserver) Execute(ctx context.Context, session Session, interaction semantic.InteractionCase) (CaseReceipt, error) {
	state, err := o.windowsState(session.ID)
	if err != nil {
		return CaseReceipt{}, err
	}
	if !state.accessible {
		return CaseReceipt{CaseID: interaction.ID, ManualReview: true, StopReason: "uia-unavailable"}, nil
	}
	receipt := CaseReceipt{CaseID: interaction.ID, Passed: true}
	for _, action := range interaction.Actions {
		result := o.executeWindowsAction(ctx, session.ID, state, action)
		receipt.Actions = append(receipt.Actions, result)
		if !result.Passed {
			receipt.Passed = false
			receipt.StopReason = "interaction-action-failed"
			return receipt, nil
		}
	}
	for _, assertion := range interaction.Assertions {
		result := o.executeWindowsAssertion(ctx, session.ID, state, assertion)
		receipt.Assertions = append(receipt.Assertions, result)
		if !result.Passed {
			receipt.Passed = false
			receipt.StopReason = "interaction-assertion-failed"
		}
	}
	return receipt, nil
}

func (o *WindowsObserver) Collect(ctx context.Context, session Session) (Collection, error) {
	state, err := o.windowsState(session.ID)
	if err != nil {
		return Collection{}, err
	}
	screenshot := filepath.Join(state.request.ArtifactsDir, "windows-observation.png")
	target := windowsAppTarget(state)
	args := []string{"ui", "screenshot"}
	args = append(args, target...)
	args = append(args, "--output", screenshot)
	output, screenshotErr := o.runWinapp(ctx, session.ID, state, args...)
	collection := Collection{}
	if !state.accessible {
		collection.ManualReason = "UI Automation could not expose an accessible tree; screenshot requires human review"
	}
	if screenshotErr != nil || output.ExitCode != 0 {
		if state.accessible {
			return Collection{}, fmt.Errorf("winapp screenshot failed")
		}
	}
	collection.Artifacts, err = collectArtifacts(state.request.ArtifactsDir)
	return collection, err
}

func (o *WindowsObserver) Stop(ctx context.Context, session Session) error {
	o.mu.Lock()
	state := o.sessions[session.ID]
	delete(o.sessions, session.ID)
	o.mu.Unlock()
	if state == nil {
		return nil
	}
	return state.process.Stop()
}

func (o *WindowsObserver) executeWindowsAction(ctx context.Context, sessionID string, state *windowsSession, action semantic.InteractionAction) ActionReceipt {
	result := ActionReceipt{ActionID: action.ID, Kind: string(action.Kind)}
	target, targetErr := windowsElementTarget(action.Selector)
	var args []string
	switch action.Kind {
	case semantic.ActionInvoke:
		if targetErr != nil {
			result.Error = targetErr.Error()
			return result
		}
		args = []string{"ui", "invoke", target}
	case semantic.ActionClick:
		if targetErr != nil {
			result.Error = targetErr.Error()
			return result
		}
		// A UIA InvokePattern is deterministic for buttons and avoids treating
		// coordinates as evidence. Some controls expose only a resolved click,
		// so retain that as a fallback; the later assertion still decides success.
		invokeArgs := append([]string{"ui", "invoke", target}, windowsAppTarget(state)...)
		invokeOutput, invokeErr := o.runWinapp(ctx, sessionID, state, invokeArgs...)
		if invokeErr == nil && invokeOutput.ExitCode == 0 {
			result.Passed = true
			result.Actual = strings.TrimSpace(string(invokeOutput.Stdout))
			return result
		}
		if ctx.Err() != nil {
			result.Error = ctx.Err().Error()
			return result
		}
		args = []string{"ui", "click", target}
	case semantic.ActionFill, semantic.ActionSetValue:
		if targetErr != nil {
			result.Error = targetErr.Error()
			return result
		}
		args = []string{"ui", "set-value", target, action.Value}
	case semantic.ActionPress:
		key, ok := winappKey(action.Key)
		if !ok {
			result.Error = "unsupported key"
			return result
		}
		args = []string{"ui", "send-keys", key}
		if selectorPresent(action.Selector) {
			if targetErr != nil {
				result.Error = targetErr.Error()
				return result
			}
			args = append(args, "--target", target)
		}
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
		result.Error = "unsupported windows action"
		return result
	}
	args = append(args, windowsAppTarget(state)...)
	output, err := o.runWinapp(ctx, sessionID, state, args...)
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

func (o *WindowsObserver) executeWindowsAssertion(ctx context.Context, sessionID string, state *windowsSession, assertion semantic.InteractionAssertion) AssertionReceipt {
	result := AssertionReceipt{AssertionID: assertion.ID, Kind: string(assertion.Kind), Expected: assertion.Expected}
	target, err := windowsElementTarget(assertion.Selector)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	if root := matchingWindowsRoot(state.root, assertion.Selector); root != nil {
		return evaluateWindowsRootAssertion(result, root, assertion)
	}
	appTarget := windowsAppTarget(state)
	if assertion.Kind == semantic.AssertionExists || assertion.Kind == semantic.AssertionNotExists {
		args := append([]string{"ui", "search", target, "--max", "2"}, appTarget...)
		output, runErr := o.runWinapp(ctx, sessionID, state, args...)
		if runErr != nil {
			result.Error = runErr.Error()
			return result
		}
		count := parseMatchCount(output.Stdout)
		exists := output.ExitCode == 0 && count == 1
		result.Actual = strconv.Itoa(count)
		result.Passed = exists == (assertion.Kind == semantic.AssertionExists)
		return result
	}
	property := assertion.Property
	if property == "" {
		property = "value"
	}
	var args []string
	if property == "text" || property == "value" {
		args = []string{"ui", "get-value", target}
	} else if propertyName, ok := winappProperty(property); ok {
		args = []string{"ui", "get-property", target, "--property", propertyName}
	} else {
		result.Error = "unsupported UIA property"
		return result
	}
	args = append(args, appTarget...)
	output, runErr := o.runWinapp(ctx, sessionID, state, args...)
	if runErr != nil || output.ExitCode != 0 {
		result.Error = strings.TrimSpace(string(output.Stderr))
		return result
	}
	actual := parseWinappValue(output.Stdout)
	if property == "visible" {
		actual = strconv.FormatBool(!strings.EqualFold(actual, "true"))
	}
	result.Actual = actual
	if assertion.Kind == semantic.AssertionContains {
		result.Passed = strings.Contains(actual, assertion.Expected)
	} else {
		result.Passed = strings.EqualFold(actual, assertion.Expected)
	}
	return result
}

func matchingWindowsRoot(root *windowsRootElement, selector semantic.InteractionSelector) *windowsRootElement {
	if root == nil {
		return nil
	}
	if selector.AutomationID != "" && !strings.EqualFold(selector.AutomationID, root.AutomationID) {
		return nil
	}
	if selector.Name != "" && !strings.EqualFold(selector.Name, root.Name) {
		return nil
	}
	if selector.AutomationID == "" && selector.Name == "" {
		return nil
	}
	if selector.Role != "" && !strings.EqualFold(selector.Role, root.Type) {
		return nil
	}
	return root
}

func evaluateWindowsRootAssertion(result AssertionReceipt, root *windowsRootElement, assertion semantic.InteractionAssertion) AssertionReceipt {
	if assertion.Kind == semantic.AssertionExists || assertion.Kind == semantic.AssertionNotExists {
		result.Actual = "1"
		result.Passed = assertion.Kind == semantic.AssertionExists
		return result
	}
	property := assertion.Property
	if property == "" {
		property = "value"
	}
	var actual string
	switch property {
	case "text", "value", "name":
		actual = root.Name
	case "role":
		actual = root.Type
	case "enabled":
		actual = strconv.FormatBool(root.Enabled)
	case "visible":
		actual = strconv.FormatBool(!root.Offscreen)
	default:
		result.Error = "unsupported root UIA property"
		return result
	}
	result.Actual = actual
	if assertion.Kind == semantic.AssertionContains {
		result.Passed = strings.Contains(actual, assertion.Expected)
	} else {
		result.Passed = strings.EqualFold(actual, assertion.Expected)
	}
	return result
}

func (o *WindowsObserver) runWinapp(ctx context.Context, sessionID string, state *windowsSession, args ...string) (CommandOutput, error) {
	state.cliSeq++
	allArgs := append([]string{}, o.tool.PrefixArgs...)
	allArgs = append(allArgs, args...)
	allArgs = append(allArgs, "--json")
	output, err := o.runner.Run(ctx, CommandInvocation{Executable: o.tool.Executable, Args: allArgs, Dir: state.request.WorkspaceRoot, Env: winappEnvironment()})
	name := fmt.Sprintf("winapp-%03d-%s.json", state.cliSeq, safeArtifactName(firstArg(args)))
	transcript := append(append([]byte(nil), output.Stdout...), output.Stderr...)
	_ = os.WriteFile(filepath.Join(state.request.ArtifactsDir, name), transcript, 0o600)
	return output, err
}

func (o *WindowsObserver) windowsState(id string) (*windowsSession, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	state := o.sessions[id]
	if state == nil {
		return nil, fmt.Errorf("unknown windows observation session")
	}
	return state, nil
}

func windowsAppTarget(state *windowsSession) []string {
	if state.hwnd != 0 {
		return []string{"-w", strconv.FormatUint(state.hwnd, 10)}
	}
	return []string{"-a", strconv.Itoa(state.process.PID())}
}

func windowsElementTarget(selector semantic.InteractionSelector) (string, error) {
	if selector.AutomationID != "" {
		if !safeLocatorToken.MatchString(selector.AutomationID) {
			return "", fmt.Errorf("unsafe AutomationId")
		}
		return selector.AutomationID, nil
	}
	if selector.Name != "" {
		if strings.ContainsAny(selector.Name, "\r\n") {
			return "", fmt.Errorf("unsafe accessible name")
		}
		return selector.Name, nil
	}
	return "", fmt.Errorf("Windows interaction requires AutomationId or accessible name")
}

func parseFirstHWND(data []byte) (uint64, error) {
	type window struct {
		HWND json.RawMessage `json:"hwnd"`
	}
	var envelope struct {
		Windows []struct {
			HWND json.RawMessage `json:"hwnd"`
		} `json:"windows"`
	}
	_ = json.Unmarshal(data, &envelope)
	windows := make([]window, 0, len(envelope.Windows))
	for _, item := range envelope.Windows {
		windows = append(windows, window{HWND: item.HWND})
	}
	if len(windows) == 0 {
		if err := json.Unmarshal(data, &windows); err != nil || len(windows) == 0 {
			return 0, fmt.Errorf("winapp returned no UIA windows")
		}
	}
	if len(windows[0].HWND) == 0 {
		return 0, fmt.Errorf("winapp inspect returned no UIA windows")
	}
	var numeric uint64
	if err := json.Unmarshal(windows[0].HWND, &numeric); err == nil {
		return numeric, nil
	}
	var text string
	if err := json.Unmarshal(windows[0].HWND, &text); err != nil {
		return 0, err
	}
	return strconv.ParseUint(text, 0, 64)
}

func parseWindowsRoot(data []byte, hwnd uint64) (*windowsRootElement, error) {
	type element struct {
		Type         string `json:"type"`
		Name         string `json:"name"`
		AutomationID string `json:"automationId"`
		IsEnabled    bool   `json:"isEnabled"`
		IsOffscreen  bool   `json:"isOffscreen"`
	}
	type window struct {
		HWND     json.RawMessage `json:"hwnd"`
		Title    string          `json:"title"`
		Elements []element       `json:"elements"`
	}
	var envelope struct {
		Windows []window `json:"windows"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	windows := envelope.Windows
	if len(windows) == 0 {
		if err := json.Unmarshal(data, &windows); err != nil {
			return nil, err
		}
	}
	for _, candidate := range windows {
		candidateHWND, err := parseHWND(candidate.HWND)
		if err != nil || (hwnd != 0 && candidateHWND != hwnd) {
			continue
		}
		for _, item := range candidate.Elements {
			if !strings.EqualFold(item.Type, "window") {
				continue
			}
			name := item.Name
			if name == "" {
				name = candidate.Title
			}
			return &windowsRootElement{
				Type: item.Type, Name: name, AutomationID: item.AutomationID,
				Enabled: item.IsEnabled, Offscreen: item.IsOffscreen,
			}, nil
		}
	}
	return nil, fmt.Errorf("winapp inspect returned no bound root window")
}

func parseHWND(raw json.RawMessage) (uint64, error) {
	if len(raw) == 0 {
		return 0, fmt.Errorf("missing hwnd")
	}
	var numeric uint64
	if err := json.Unmarshal(raw, &numeric); err == nil {
		return numeric, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return 0, err
	}
	return strconv.ParseUint(text, 0, 64)
}

func parseMatchCount(data []byte) int {
	var envelope map[string]any
	if json.Unmarshal(data, &envelope) != nil {
		return 0
	}
	if value, ok := envelope["matchCount"].(float64); ok {
		return int(value)
	}
	if value, ok := envelope["match_count"].(float64); ok {
		return int(value)
	}
	return 0
}

func parseWinappValue(data []byte) string {
	var envelope map[string]any
	if json.Unmarshal(data, &envelope) != nil {
		return strings.TrimSpace(string(data))
	}
	for _, key := range []string{"text", "value", "name", "result", "propertyValue"} {
		if value, ok := envelope[key]; ok {
			return fmt.Sprint(value)
		}
	}
	if properties, ok := envelope["properties"].(map[string]any); ok {
		for _, value := range properties {
			return fmt.Sprint(value)
		}
	}
	return strings.TrimSpace(string(data))
}

func winappEnvironment() map[string]string {
	return map[string]string{"WINAPP_CLI_TELEMETRY_OPTOUT": "1"}
}

func winappProperty(property string) (string, bool) {
	properties := map[string]string{
		"name": "Name", "role": "ControlType", "enabled": "IsEnabled", "checked": "ToggleState",
		"selected": "IsSelected", "visible": "IsOffscreen",
	}
	value, ok := properties[property]
	return value, ok
}

func winappKey(key string) (string, bool) {
	keys := map[string]string{
		"Enter": "enter", "Escape": "escape", "Tab": "tab", "Space": "space", "ArrowUp": "up", "ArrowDown": "down",
		"ArrowLeft": "left", "ArrowRight": "right", "Backspace": "backspace", "Delete": "delete",
	}
	value, ok := keys[key]
	return value, ok
}
