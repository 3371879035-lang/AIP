// Package aipcli is the native AIP command surface.
package aipcli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/native"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/boot"
	"reasonix/internal/cli"
	"reasonix/internal/config"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/sandbox"
)

type IO struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

type runOptions struct {
	request    string
	projectDir string
	model      string
	worker     string
	checker    string
	yes        bool
	yolo       bool
	budgetUSD  float64
	budget     contract.Money
	sandbox    bool
	smokeCase  string
}

func Run(args []string, version string, streams IO) int {
	streams = normalizeIO(streams)
	sandbox.RegisterHelperDispatch()
	if len(args) > 0 && args[0] == sandbox.WindowsHelperCommand {
		return sandbox.RunWindowsSandboxHelper(args[1:], os.Stdin, os.Stdout, os.Stderr)
	}
	if len(args) == 0 {
		return cli.Run(args, version)
	}
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintln(streams.Out, "aip", version)
		return 0
	case "help", "--help", "-h":
		usage(streams.Out)
		return 0
	}
	if !aipCommandNeedsHome(args[0]) {
		return cli.Run(args, version)
	}
	home, err := aipCommandHome(args[0])
	if err != nil {
		fmt.Fprintln(streams.Err, "aip:", err)
		return 1
	}
	switch args[0] {
	case "run":
		options, code := parseRunOptions(args[1:], streams.Err)
		if code != 0 {
			return code
		}
		return runAIP(context.Background(), home, options, streams)
	case "smoke":
		options, code := parseSmokeOptions(args[1:], streams.Err)
		if code != 0 {
			return code
		}
		return runNativeSmoke(context.Background(), home, options, streams)
	case "behavior-smoke":
		options, code := parseBehaviorSmokeOptions(args[1:], streams.Err)
		if code != 0 {
			return code
		}
		return runBehaviorSmoke(context.Background(), home, options, streams)
	case "semantic-smoke":
		options, code := parseSemanticSmokeOptions(args[1:], streams.Err)
		if code != 0 {
			return code
		}
		return runSemanticSmoke(context.Background(), home, options, streams)
	case "corpus-smoke":
		options, code := parseCorpusSmokeOptions(args[1:], streams.Err)
		if code != 0 {
			return code
		}
		return runCorpusSmoke(context.Background(), home, options, streams)
	case "status":
		return statusCommand(home, args[1:], streams)
	case "trace":
		return traceCommand(home, args[1:], streams)
	case "review":
		return reviewCommand(home, args[1:], streams)
	case "accept":
		return acceptCommand(context.Background(), home, args[1:], streams)
	case "reject":
		return rejectCommand(home, args[1:], streams)
	case "rollback":
		return rollbackCommand(home, args[1:], streams)
	default:
		return cli.Run(args, version)
	}
}

func aipCommandNeedsHome(command string) bool {
	switch strings.TrimSpace(command) {
	case "run", "smoke", "behavior-smoke", "semantic-smoke", "corpus-smoke", "status", "trace", "review", "accept", "reject", "rollback":
		return true
	default:
		return false
	}
}

// aipCommandHome deliberately gives production programming work the same
// Reasonix session root used by ordinary CLI and Desktop turns. Standalone
// smoke/corpus diagnostics retain their explicitly isolated artifact home so
// they cannot pollute a user's real conversation history.
func aipCommandHome(command string) (string, error) {
	switch strings.TrimSpace(command) {
	case "smoke", "behavior-smoke", "semantic-smoke", "corpus-smoke":
		return aipruntime.ConfigureProcessHome()
	default:
		home := strings.TrimSpace(config.SessionDir())
		if home == "" {
			return "", errors.New("Reasonix session directory is unavailable")
		}
		absolute, err := filepath.Abs(home)
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(absolute, 0o700); err != nil {
			return "", err
		}
		return absolute, nil
	}
}

func runAIP(ctx context.Context, home string, options runOptions, streams IO) int {
	if options.checker != "reasonix" {
		fmt.Fprintln(streams.Err, "aip run: --checker mechanical is available only to deterministic smoke fixtures; production turns use the isolated AIP Checker")
		return 2
	}
	projectRoot, err := filepath.Abs(options.projectDir)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip run:", err)
		return 1
	}
	before, err := aipruntime.SnapshotProject(projectRoot, nil)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip run:", err)
		return 1
	}
	// The command is a thin alias for the normal Reasonix programming turn.
	// It deliberately does not construct a Coordinator or a second parent
	// session: boot.Build wires the same Controller, role factory, event flow,
	// memory substrate, and GraphRunner used by Desktop.
	fallback := standaloneWindowsIsolatedFallback(options.sandbox)
	headlessApproval := headlessApprovalFor(options)
	sink := &aipRunEventSink{ctx: ctx, streams: streams, ask: cliGraphAsk(streams, options.yes || options.yolo)}
	controller, err := boot.Build(ctx, nativeRunBootOptions(projectRoot, home, options, sink, headlessApproval, fallback, streams.Err))
	if err != nil {
		fmt.Fprintln(streams.Err, "aip run:", err)
		return 1
	}
	defer controller.Close()
	sink.bindAnswer(controller.AnswerQuestion)
	controller.EnsureSessionPath()
	runErr := runInteractiveProgrammingTurn(ctx, controller, options.request)
	status := controller.AIPStatus()
	if runErr == nil && status.RunID == "" {
		runErr = errors.New("standard Reasonix programming turn did not enter the native AIP runtime")
	}
	after, snapshotErr := aipruntime.SnapshotProject(projectRoot, nil)
	if snapshotErr != nil && runErr == nil {
		runErr = snapshotErr
	}
	if after.SHA256 != "" && before.SHA256 != after.SHA256 && runErr == nil {
		runErr = errors.New("native GraphRunner modified the source project before user acceptance")
	}
	sessionDir := findSessionDir(home, status.RunID)
	fmt.Fprintf(streams.Out, "\nAIP session: %s\nState: %s\nStage: %s\nStop reason: %s\nSource project modified: %t\nArtifacts: %s\n", status.RunID, status.State, status.Stage, status.StopReason, before.SHA256 != after.SHA256, sessionDir)
	if runErr != nil {
		fmt.Fprintln(streams.Err, "aip run:", runErr)
		return 1
	}
	if status.State == contract.StateReady {
		fmt.Fprintln(streams.Out, "The verified patch is waiting for user acceptance.")
		return 0
	}
	return 3
}

func headlessApprovalFor(options runOptions) string {
	if options.yolo {
		return control.ToolApprovalYolo
	}
	if options.yes {
		return control.ToolApprovalAuto
	}
	return control.ToolApprovalDontAsk
}

type interactiveProgrammingTurnController interface {
	RunTurn(context.Context, string) error
}

func runInteractiveProgrammingTurn(ctx context.Context, controller interactiveProgrammingTurnController, request string) error {
	return controller.RunTurn(ctx, request)
}

func nativeRunBootOptions(projectRoot, home string, options runOptions, sink event.Sink, headlessApproval string, fallback bool, stderr io.Writer) boot.Options {
	return boot.Options{
		Model: options.model, RequireKey: true, Sink: sink, Stderr: stderr,
		WorkspaceRoot: projectRoot, SessionDir: home, StatsSource: "cli",
		AutoPricingCurrency: "CNY", HeadlessApprovalMode: headlessApproval,
		ForceNativeAIP: true,
		NativeAIPRunOptions: &boot.NativeAIPRunOptions{
			Budget: options.budget, MaxModelCalls: 24, DisableSandbox: !options.sandbox,
			WindowsIsolatedFallback: &fallback, ToolchainsDir: discoverToolchainsDir(),
		},
	}
}

// aipRunEventSink preserves the normal parent-controller event stream for the
// standalone alias without inventing a second AIP renderer. The final L1
// delivery is emitted as both Text and Message for existing frontends; the
// command prints the Message form once.
type aipRunEventSink struct {
	ctx     context.Context
	streams IO
	mu      sync.Mutex
	ask     func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error)
	answer  func(string, []event.AskAnswer)
}

func (s *aipRunEventSink) Emit(e event.Event) {
	if e.Kind == event.AskRequest {
		s.dispatchAsk(e.Ask)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch e.Kind {
	case event.Message:
		if e.Source == "aip-l1" && strings.TrimSpace(e.Text) != "" {
			fmt.Fprintln(s.streams.Out, e.Text)
		}
	case event.Notice:
		if strings.TrimSpace(e.Text) != "" {
			fmt.Fprintln(s.streams.Err, "aip:", e.Text)
		}
	}
}

func (s *aipRunEventSink) bindAnswer(answer func(string, []event.AskAnswer)) {
	s.mu.Lock()
	s.answer = answer
	s.mu.Unlock()
}

func (s *aipRunEventSink) dispatchAsk(askEvent event.Ask) {
	s.mu.Lock()
	ask := s.ask
	answer := s.answer
	ctx := s.ctx
	s.mu.Unlock()
	if ask == nil || answer == nil {
		s.mu.Lock()
		fmt.Fprintln(s.streams.Err, "aip: interactive Ask bridge is unavailable")
		s.mu.Unlock()
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		// Keep event output from interleaving with the interactive prompt. Release
		// the lock before answering so the resumed controller can emit immediately.
		s.mu.Lock()
		answers, err := ask(ctx, askEvent.Questions)
		if err != nil {
			fmt.Fprintln(s.streams.Err, "aip:", err)
			s.mu.Unlock()
			answer(askEvent.ID, nil)
			return
		}
		s.mu.Unlock()
		answer(askEvent.ID, answers)
	}()
}

func standaloneWindowsIsolatedFallback(sandboxRequested bool) bool {
	if runtime.GOOS != "windows" || !sandboxRequested {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AIP_WINDOWS_ISOLATED_FALLBACK"))) {
	case "0", "false", "no":
		return false
	default:
		return true
	}
}

func runModelIdentityFromConfig(cfg *config.Config, options runOptions) (semanticModelIdentity, error) {
	modelRef := strings.TrimSpace(options.model)
	if modelRef == "" && cfg != nil {
		modelRef = strings.TrimSpace(cfg.DefaultModel)
	}
	return configuredModelIdentity(cfg, modelRef, "run")
}

// diagnosticAIPFactory is retained only for deterministic fixture and corpus
// diagnostics that intentionally construct role-specific controllers. The
// user-facing `aip run` command above never uses it: production work
// always enters Reasonix through boot.Build and the parent Controller.
type diagnosticAIPFactory struct{}

func (diagnosticAIPFactory) NewAIPController(ctx context.Context, root string, options adapter.ReasonixOptions, role control.AIPRole, policy control.AIPPolicySpec, sink event.Sink) (*control.Controller, error) {
	ctrl, err := boot.Build(ctx, boot.Options{
		Model: options.Model, MaxSteps: native.RoleMaxSteps(role, options.MaxSteps, 0), RequireKey: true, Sink: sink,
		WorkspaceRoot: root, SessionDir: options.SessionDir, AIPRole: role, AutoPricingCurrency: "CNY",
	})
	if err != nil {
		return nil, err
	}
	ctrl.SetAIPPolicy(policy)
	ctrl.EnsureSessionPath()
	return ctrl, nil
}

func parseRunOptions(args []string, stderr io.Writer) (runOptions, int) {
	fs := flag.NewFlagSet("aip run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "project directory")
	model := fs.String("model", "", "configured Reasonix model")
	worker := fs.String("worker", "reasonix", "reasonix or mock")
	checkerName := fs.String("checker", "reasonix", "reasonix or mechanical")
	yes := fs.Bool("yes", false, "approve low/medium scope non-interactively")
	yolo := fs.Bool("yolo", false, "auto-approve ordinary Reasonix tools; AIP authority remains enforced")
	budgetCNY := fs.Float64("budget-cny", 0.10, "whole-session budget in CNY")
	budgetUSD := fs.Float64("budget-usd", 0, "deprecated whole-session budget in USD")
	sandboxed := fs.Bool("sandbox", true, "enforce OS sandbox for trusted commands")
	promptFile := fs.String("prompt-file", "", "read the request from a UTF-8 file")
	if err := fs.Parse(args); err != nil {
		return runOptions{}, 2
	}
	request, err := resolveRunRequest(fs.Args(), *promptFile)
	if err != nil {
		fmt.Fprintln(stderr, "aip run:", err)
		return runOptions{}, 2
	}
	if *worker == "mock" {
		fmt.Fprintln(stderr, "generic run does not support mock workers; use a fixed smoke command")
		return runOptions{}, 2
	}
	if *worker != "reasonix" || *checkerName != "reasonix" && *checkerName != "mechanical" || *budgetCNY <= 0 || *budgetUSD < 0 {
		fmt.Fprintln(stderr, "invalid worker, checker, or budget")
		return runOptions{}, 2
	}
	limit, legacyUSD := diagnosticBudget(*budgetCNY, *budgetUSD)
	return runOptions{request: request, projectDir: *dir, model: *model, worker: *worker, checker: *checkerName, yes: *yes, yolo: *yolo, budgetUSD: legacyUSD, budget: limit, sandbox: *sandboxed}, 0
}

const maxRunRequestFileBytes = 1 << 20

func resolveRunRequest(args []string, promptFile string) (string, error) {
	promptFile = strings.TrimSpace(promptFile)
	if promptFile != "" && len(args) != 0 {
		return "", fmt.Errorf("--prompt-file cannot be combined with a positional request")
	}
	if promptFile == "" {
		if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
			return "", fmt.Errorf("usage: aip run [flags] \"<request>\"")
		}
		return strings.TrimSpace(args[0]), nil
	}
	f, err := os.Open(promptFile)
	if err != nil {
		return "", fmt.Errorf("read prompt file: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxRunRequestFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("read prompt file: %w", err)
	}
	if len(raw) > maxRunRequestFileBytes {
		return "", fmt.Errorf("prompt file exceeds %d bytes", maxRunRequestFileBytes)
	}
	if !utf8.Valid(raw) {
		return "", fmt.Errorf("prompt file must contain valid UTF-8")
	}
	request := strings.TrimSpace(strings.TrimPrefix(string(raw), "\uFEFF"))
	if request == "" {
		return "", fmt.Errorf("prompt file is empty")
	}
	return request, nil
}

func parseSmokeOptions(args []string, stderr io.Writer) (runOptions, int) {
	caseArg := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		caseArg = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("aip smoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	model := fs.String("model", "", "configured Reasonix model")
	worker := fs.String("worker", "reasonix", "reasonix or mock")
	checkerName := fs.String("checker", "reasonix", "reasonix or mechanical")
	yes := fs.Bool("yes", false, "approve scope")
	budgetCNY := fs.Float64("budget-cny", 0.10, "whole-session budget in CNY")
	budgetUSD := fs.Float64("budget-usd", 0, "deprecated whole-session budget in USD")
	sandboxed := fs.Bool("sandbox", true, "enforce OS sandbox for trusted commands")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(stderr, "usage: aip smoke <004|005|006> [flags]")
		return runOptions{}, 2
	}
	if caseArg == "" && fs.NArg() == 1 {
		caseArg = fs.Arg(0)
	}
	if caseArg == "" || fs.NArg() > 0 && fs.Arg(0) != caseArg {
		fmt.Fprintln(stderr, "usage: aip smoke <004|005|006> [flags]")
		return runOptions{}, 2
	}
	caseID := strings.TrimPrefix(caseArg, "00")
	if caseID != "4" && caseID != "5" && caseID != "6" {
		fmt.Fprintln(stderr, "smoke supports only 004, 005, and 006")
		return runOptions{}, 2
	}
	caseID = "00" + caseID
	if *worker != "reasonix" && *worker != "mock" || *checkerName != "reasonix" && *checkerName != "mechanical" || *budgetCNY <= 0 || *budgetUSD < 0 {
		fmt.Fprintln(stderr, "invalid worker, checker, or budget")
		return runOptions{}, 2
	}
	limit, legacyUSD := diagnosticBudget(*budgetCNY, *budgetUSD)
	return runOptions{model: *model, worker: *worker, checker: *checkerName, yes: *yes, budgetUSD: legacyUSD, budget: limit, sandbox: *sandboxed, smokeCase: caseID}, 0
}

func diagnosticBudget(cny, usd float64) (contract.Money, float64) {
	if usd > 0 {
		return contract.Money{Amount: usd, Currency: "USD"}, usd
	}
	return contract.Money{Amount: cny, Currency: "CNY"}, 0
}

func statusCommand(home string, args []string, streams IO) int {
	store, err := resolveSession(home, args)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip status:", err)
		return 1
	}
	data, _ := json.MarshalIndent(store.Status, "", "  ")
	fmt.Fprintln(streams.Out, string(data))
	return 0
}

func traceCommand(home string, args []string, streams IO) int {
	store, err := resolveSession(home, args)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip trace:", err)
		return 1
	}
	events, err := store.Events()
	if err != nil {
		fmt.Fprintln(streams.Err, "aip trace:", err)
		return 1
	}
	for _, item := range events {
		data, _ := contract.CanonicalJSON(item)
		fmt.Fprintln(streams.Out, string(data))
	}
	return 0
}

func reviewCommand(home string, args []string, streams IO) int {
	store, err := resolveSession(home, args)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip review:", err)
		return 1
	}
	fmt.Fprintf(streams.Out, "AIP Review\nSession: %s\nState: %s\nIntent: %s\nCurrent node: %s\nStop reason: %s\nProgram: %s\nPatch: %s\nSpent: %.6f\nArtifacts: %s\n",
		store.Status.SessionID, store.Status.State, store.Status.Request, store.Status.CurrentNode,
		store.Status.StopReason, store.Status.ProgramSHA256, store.Status.PatchSHA256, store.Status.SpentUSD, store.Dir)
	return 0
}

func acceptCommand(ctx context.Context, home string, args []string, streams IO) int {
	store, err := resolveSession(home, args)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip accept:", err)
		return 1
	}
	receipt, err := aipruntime.AcceptSession(ctx, store)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip accept:", err)
		return 1
	}
	fmt.Fprintf(streams.Out, "AIP session %s accepted. Trusted verification passed after write-back (%s).\n", store.Status.SessionID, receipt.AfterSnapshotSHA256)
	return 0
}

func rejectCommand(home string, args []string, streams IO) int {
	store, err := resolveSession(home, args)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip reject:", err)
		return 1
	}
	if err := aipruntime.RejectSession(store); err != nil {
		fmt.Fprintln(streams.Err, "aip reject:", err)
		return 1
	}
	fmt.Fprintf(streams.Out, "AIP session %s rejected. Source project was not modified.\n", store.Status.SessionID)
	return 0
}

func rollbackCommand(home string, args []string, streams IO) int {
	store, err := resolveSession(home, args)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip rollback:", err)
		return 1
	}
	if err := aipruntime.RollbackSession(store); err != nil {
		fmt.Fprintln(streams.Err, "aip rollback:", err)
		return 1
	}
	fmt.Fprintf(streams.Out, "AIP session %s rolled back to its frozen source snapshot.\n", store.Status.SessionID)
	return 0
}

func resolveSession(home string, args []string) (*aipruntime.SessionStore, error) {
	if len(args) > 1 {
		return nil, errors.New("expected zero or one session id")
	}
	if len(args) == 1 {
		store, err := openSessionAnyLayout(home, args[0])
		if err == nil || !hasExplicitDiagnosticArtifactHome() {
			return store, err
		}
		return openSessionAnyLayoutFromExplicitDiagnosticHome(args[0], err)
	}
	if store, err := latestSessionAnyLayout(home); err != nil || store != nil {
		return store, err
	}
	if hasExplicitDiagnosticArtifactHome() {
		if diagnosticHome, err := aipruntime.DefaultHome(); err == nil && filepath.Clean(diagnosticHome) != filepath.Clean(home) {
			if store, err := latestSessionAnyLayout(diagnosticHome); err != nil || store != nil {
				return store, err
			}
		}
	}
	return nil, errors.New("no AIP sessions found")
}

func hasExplicitDiagnosticArtifactHome() bool {
	return strings.TrimSpace(os.Getenv("AIP_REASONIX_HOME")) != "" || strings.TrimSpace(os.Getenv("AIP_HOME")) != ""
}

func openSessionAnyLayoutFromExplicitDiagnosticHome(id string, primary error) (*aipruntime.SessionStore, error) {
	diagnosticHome, err := aipruntime.DefaultHome()
	if err != nil {
		return nil, primary
	}
	store, err := openSessionAnyLayout(diagnosticHome, id)
	if err != nil {
		return nil, primary
	}
	return store, nil
}

// openSessionAnyLayout supports both the original flat CLI store and the
// GraphRunner store nested under the Reasonix parent session. The status ID is
// still a single path component and every discovered store is reopened through
// the runtime's normal validation path.
func openSessionAnyLayout(home, id string) (*aipruntime.SessionStore, error) {
	store, err := aipruntime.OpenSessionStore(home, id)
	if err == nil {
		return store, nil
	}
	dir := findSessionDir(home, id)
	if dir == "" {
		return nil, err
	}
	return openSessionAtStatus(filepath.Join(dir, "status.json"), id)
}

func latestSessionAnyLayout(home string) (*aipruntime.SessionStore, error) {
	if id, err := aipruntime.LatestSessionID(home); err != nil {
		return nil, err
	} else if id != "" {
		return aipruntime.OpenSessionStore(home, id)
	}
	var latest *aipruntime.SessionStore
	var latestTime time.Time
	walkErr := filepath.WalkDir(home, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || entry.Name() != "status.json" || filepath.Base(filepath.Dir(path)) == "" {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		var status aipruntime.SessionStatus
		if json.Unmarshal(data, &status) != nil || strings.TrimSpace(status.SessionID) == "" || filepath.Base(status.SessionID) != status.SessionID {
			return nil
		}
		store, openErr := openSessionAtStatus(path, status.SessionID)
		if openErr != nil {
			return nil
		}
		updated, parseErr := time.Parse(time.RFC3339Nano, status.UpdatedAt)
		if parseErr != nil {
			if info, infoErr := entry.Info(); infoErr == nil {
				updated = info.ModTime()
			}
		}
		if latest == nil || updated.After(latestTime) {
			latest, latestTime = store, updated
		}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	return latest, nil
}

func openSessionAtStatus(path, id string) (*aipruntime.SessionStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var status aipruntime.SessionStatus
	if err := json.Unmarshal(data, &status); err != nil {
		return nil, err
	}
	if status.SessionID != id {
		return nil, errors.New("AIP session status id does not match requested id")
	}
	if strings.TrimSpace(status.ParentSessionID) != "" {
		return aipruntime.OpenLinkedSessionStore(status.ParentSessionID, id)
	}
	// The conventional diagnostic layout is <home>/aip-sessions/<id>.
	return aipruntime.OpenSessionStore(filepath.Dir(filepath.Dir(filepath.Dir(path))), id)
}

func cliGraphAsk(streams IO, approveScope bool) func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error) {
	reader := bufio.NewReader(streams.In)
	return func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		answers := make([]event.AskAnswer, 0, len(questions))
		for _, question := range questions {
			if len(question.Options) == 0 {
				return nil, fmt.Errorf("AIP question %q has no selectable options", question.ID)
			}
			// --yes grants only the exact scope permission represented by this
			// host-owned question. Delivery remains isolated for the explicit
			// accept command, and value questions are never answered by the host.
			if question.ID == "aip-scope" && approveScope || question.ID == "aip-result" {
				answers = append(answers, event.AskAnswer{QuestionID: question.ID, Selected: []string{question.Options[0].Label}})
				continue
			}
			fmt.Fprintf(streams.Out, "\n%s\n%s\n", question.Header, question.Prompt)
			for i, option := range question.Options {
				fmt.Fprintf(streams.Out, "  %d. %s - %s\n", i+1, option.Label, option.Description)
			}
			fmt.Fprint(streams.Out, "Select one option, or type a correction: ")
			line, err := reader.ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			selected := strings.TrimSpace(line)
			for i, option := range question.Options {
				if selected == fmt.Sprintf("%d", i+1) || selected == option.Label {
					selected = option.Label
					break
				}
			}
			valid := false
			for _, option := range question.Options {
				if selected == option.Label {
					valid = true
					break
				}
			}
			// Desktop Ask cards permit a user-authored correction alongside the
			// offered choices. Preserve that same controller contract for the CLI:
			// an exact option stays normalized, while any non-empty answer reaches
			// L1 unchanged for a follow-up alignment turn.
			if !valid && selected == "" {
				return nil, fmt.Errorf("AIP question %q was not answered", question.ID)
			}
			answers = append(answers, event.AskAnswer{QuestionID: question.ID, Selected: []string{selected}})
		}
		return answers, nil
	}
}

func randomNonce() string {
	data := make([]byte, 8)
	if _, err := rand.Read(data); err != nil {
		return time.Now().UTC().Format("150405.000000000")
	}
	return hex.EncodeToString(data)
}

func normalizeIO(streams IO) IO {
	if streams.In == nil {
		streams.In = os.Stdin
	}
	if streams.Out == nil {
		streams.Out = os.Stdout
	}
	if streams.Err == nil {
		streams.Err = os.Stderr
	}
	return streams
}

func usage(out io.Writer) {
	fmt.Fprintln(out, `AIP 人-AI协作编程工具

Usage:
  aip
  aip run [--yes|--yolo] [flags] "<request>"
  aip smoke <004|005|006> [flags]
  aip semantic-smoke file-advisor --profile expert|guided|foundational
  aip corpus-smoke <case-id> --worker mock|reasonix|aider
  aip status [session]
  aip trace <session>
  aip review <session>
  aip accept [session]
  aip reject [session]
  aip rollback [session]

Programming turns use the AIP runtime. Compatibility commands retain the
MIT-derived Reasonix kernel without presenting this build as an official
Reasonix release.`)
}

type mechanicalChecker struct{}

func (mechanicalChecker) Review(_ context.Context, input checker.Input) (contract.CheckReview, error) {
	verdict := "pass"
	var findings []contract.CheckFinding
	if input.Phase == "postcheck" && !mechanicalVerificationPassed(input.TestOutput) {
		verdict = "repair"
		findings = []contract.CheckFinding{{
			ID: "mechanical-verification-failed", Severity: "high",
			Summary: "trusted verification did not pass", EvidenceRef: "harness-command-output", Reproducible: true,
		}}
	}
	result := contract.CheckResult{
		Version: contract.Version, SessionID: input.CheckerSessionID, CallID: input.CallID,
		Phase: input.Phase, Verdict: verdict, Findings: findings, EvidenceRefs: []string{"harness-command-output"},
	}
	return contract.CheckReview{Result: result, ActualSessionID: input.CheckerSessionID}, nil
}

func mechanicalVerificationPassed(output string) bool {
	seen := false
	for _, line := range strings.Split(output, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "[") || !strings.Contains(line, " exit=") {
			continue
		}
		seen = true
		if !strings.Contains(line, " exit=0 ") || strings.Contains(line, "timed_out=true") {
			return false
		}
	}
	return seen
}
