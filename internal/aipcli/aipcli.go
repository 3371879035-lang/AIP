// Package aipcli is the native AIP-Reasonix command surface.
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
	"strings"
	"time"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/forecast"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/boot"
	"reasonix/internal/cli"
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
	home, err := aipruntime.ConfigureProcessHome()
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix:", err)
		return 1
	}
	if len(args) == 0 {
		return cli.Run(args, version)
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
	case "version", "--version", "-v":
		fmt.Fprintln(streams.Out, "aip-reasonix", version)
		return 0
	case "help", "--help", "-h":
		usage(streams.Out)
		return 0
	default:
		// setup/chat/code/acp and the Windows helper stay native Reasonix, but
		// run under the isolated AIP_REASONIX_HOME configured above.
		return cli.Run(args, version)
	}
}

func runAIP(ctx context.Context, home string, options runOptions, streams IO) int {
	projectRoot, err := filepath.Abs(options.projectDir)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix run:", err)
		return 1
	}
	store, err := aipruntime.NewSessionStore(home, options.request, projectRoot)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix run:", err)
		return 1
	}
	var budget *adapter.BudgetMeter
	fail := func(stage string, err error) int {
		_ = persistRunEvidence(store, budget, "", nil)
		_ = store.UpdateResult(stage, err.Error(), "", "", 0)
		if store.Status.State != contract.StateNeedsHumanReview && aipruntime.CanTransition(store.Status.State, contract.StateNeedsHumanReview) {
			_ = store.Transition(contract.StateNeedsHumanReview, stage+".blocked", "", err.Error())
		}
		fmt.Fprintf(streams.Err, "AIP session %s stopped at %s: %v\n", store.Status.SessionID, stage, err)
		return 1
	}
	if err := store.Transition(contract.StateAligning, "alignment.started", "", ""); err != nil {
		return fail("aligning", err)
	}
	workspace, err := aipruntime.PrepareIsolatedWorkspace(projectRoot, filepath.Join(store.Dir, "workspace"))
	if err != nil {
		return fail("inspect", err)
	}
	if _, err := store.WriteJSON("source-snapshot.json", workspace.SourceSnapshot); err != nil {
		return fail("inspect", err)
	}
	discovery, err := aipruntime.DiscoverProject(workspace.Root, options.request)
	if err != nil {
		return fail("scope", err)
	}
	if options.smokeCase != "" {
		applySmokeVerificationCommands(&discovery)
	}
	for i := range discovery.Commands {
		discovery.Commands[i].EnforceSandbox = options.sandbox
	}
	if err := aipruntime.PreflightCommands(ctx, workspace.Root, discovery.Commands); err != nil {
		return fail("preflight", err)
	}
	if !options.sandbox {
		warning := "UNCONFINED TEST MODE: trusted commands are not OS-sandboxed"
		fmt.Fprintln(streams.Err, warning)
		_, _ = store.WriteJSON("unconfined-test-mode.json", map[string]any{"warning": warning, "enabled": true})
	}
	if _, err := store.WriteJSON("verification-commands.json", discovery.Commands); err != nil {
		return fail("inspect", err)
	}
	budget = adapter.NewNativeBudgetMeter(options.budget, 8)
	brief := deterministicBrief(options.request, discovery)
	if options.worker == "reasonix" {
		candidate, err := adapter.AlignIdeaBrief(ctx, options.request, workspace.Root, discovery.EvidencePaths, adapter.ReasonixOptions{
			Model: options.model, MaxSteps: 8, SessionDir: adapter.SessionDir(store.Dir, "aligner"), Budget: budget, Factory: legacyAIPFactory{},
		})
		if persistErr := persistRunEvidence(store, budget, "alignment-transcript.jsonl", []byte(candidate.Transcript)); persistErr != nil {
			return fail("alignment", persistErr)
		}
		if err != nil {
			return fail("alignment", err)
		}
		brief = candidate.Brief
		brief.ID = deterministicBriefID(options.request, discovery.Snapshot.SHA256)
	}
	_, err = store.WriteJSON("idea-brief.json", brief)
	if err != nil {
		return fail("alignment", err)
	}
	proposal, err := scope.Propose(discovery.Trusted, discovery.Candidate)
	if err != nil {
		return fail("scope", err)
	}
	scopePath, err := store.WriteJSON("scope-proposal.json", proposal)
	if err != nil {
		return fail("scope", err)
	}
	if err := store.Transition(contract.StateAwaitingScope, "scope.proposed", filepath.Base(scopePath), string(proposal.Risk)); err != nil {
		return fail("scope", err)
	}
	printScope(streams.Out, proposal)
	if proposal.Risk == contract.ScopeHigh || len(proposal.BlockedReasons) > 0 {
		return fail("scope", errors.New("high-risk scope is blocked"))
	}
	if !options.yes && !confirmScope(streams) {
		_ = store.Transition(contract.StateRejected, "scope.rejected", "", "user rejected scope")
		fmt.Fprintln(streams.Out, "Scope rejected; source project was not modified.")
		return 2
	}
	approval, err := scope.Approve(proposal, "cli-user", randomNonce())
	if err != nil {
		return fail("scope", err)
	}
	approvalPath, err := store.WriteJSON("scope-approval.json", approval)
	if err != nil {
		return fail("scope", err)
	}
	program, manifest, err := aipruntime.Compile(aipruntime.CompileInput{
		Brief: brief,
		Proposal: aipruntime.ChangeProposal{
			IntentSummary: brief.IntentSummary, Requirements: brief.Requirements, NonGoals: brief.NonGoals,
			CandidatePaths: proposal.WritePaths, EvidenceRefs: proposal.EvidenceRefs, Unknowns: brief.Unknowns,
		},
		Scope: proposal, Approval: approval, CurrentSnapshot: discovery.Snapshot.SHA256,
	})
	if err != nil {
		return fail("compile", err)
	}
	programPath, err := store.WriteJSON("program.json", program)
	if err != nil {
		return fail("compile", err)
	}
	_, err = store.WriteJSON("program-compile-manifest.json", manifest)
	if err != nil {
		return fail("compile", err)
	}
	if err := store.Transition(contract.StateCompiled, "program.compiled", filepath.Base(programPath), manifest.ProgramSHA256); err != nil {
		return fail("compile", err)
	}
	if err := store.Transition(contract.StatePrecheck, "precheck.started", "assertion-bundle.json", ""); err != nil {
		return fail("precheck", err)
	}
	if err := store.Transition(contract.StateExecuting, "execution.started", filepath.Base(approvalPath), ""); err != nil {
		return fail("execution", err)
	}
	var worker aipruntime.Worker
	if options.worker == "mock" {
		worker = smokeMockWorker{caseID: options.smokeCase}
	} else {
		worker = &adapter.ReasonixWorker{Options: adapter.ReasonixOptions{
			Model: options.model, MaxSteps: 24, SessionDir: adapter.SessionDir(store.Dir, "worker"), Budget: budget, Factory: legacyAIPFactory{},
		}}
	}
	var checkPort aipruntime.CheckPort = mechanicalChecker{}
	checkerSessionID := "checker-mechanical"
	if options.checker == "reasonix" {
		checkerSessionID = "checker-" + randomNonce()
		checkPort = &adapter.ReasonixChecker{Options: adapter.ReasonixOptions{
			Model: options.model, MaxSteps: 8, SessionDir: adapter.SessionDir(store.Dir, "checker"), Budget: budget, Factory: legacyAIPFactory{},
		}}
	}
	result, err := aipruntime.Execute(ctx, aipruntime.ExecutionRequest{
		Brief: brief, Program: program, Scope: proposal, Workspace: workspace, Commands: discovery.Commands,
		Worker: worker, Checker: checkPort, CheckerSessionID: checkerSessionID,
		BudgetUSD: options.budgetUSD, Budget: budget, ArtifactsDir: filepath.Join(store.Dir, "artifacts"),
	})
	if err != nil {
		return fail("execution", err)
	}
	result.Spent = budget.Status().Spent
	if result.Spent.Currency == "USD" {
		result.SpentUSD = result.Spent.Amount
	} else {
		result.SpentUSD = 0
	}
	_ = store.UpdateBudget(budget.Status())
	resultPath, err := store.WriteJSON("execution-result.json", result)
	if err != nil {
		return fail("execution", err)
	}
	if len(result.FinalDiff) > 0 {
		_, _ = store.Write("delivery.diff", result.FinalDiff)
	}
	if result.State == contract.StateReady {
		if err := store.Transition(contract.StateVerifying, "verification.completed", filepath.Base(resultPath), "tests passed"); err != nil {
			return fail("verification", err)
		}
		if err := store.Transition(contract.StatePostcheck, "postcheck.completed", filepath.Base(resultPath), "checker passed"); err != nil {
			return fail("postcheck", err)
		}
		if err := store.Transition(contract.StateReady, "delivery.ready", "delivery.diff", result.FinalSHA256); err != nil {
			return fail("delivery", err)
		}
	} else {
		if err := store.Transition(contract.StateNeedsHumanReview, "execution.stopped", filepath.Base(resultPath), result.StopReason); err != nil {
			return fail("execution", err)
		}
	}
	_ = store.UpdateResult(result.CurrentNode, result.StopReason, manifest.ProgramSHA256, result.FinalSHA256, result.SpentUSD)
	recordCapability(home, options, proposal, result, manifest.ProgramSHA256)
	fmt.Fprintf(streams.Out, "\nAIP session: %s\nState: %s\nStop reason: %s\nSource project modified: no\nArtifacts: %s\n", store.Status.SessionID, store.Status.State, result.StopReason, store.Dir)
	if store.Status.State == contract.StateReady {
		fmt.Fprintln(streams.Out, "The verified patch is waiting for user acceptance.")
		return 0
	}
	return 3
}

func persistRunEvidence(store *aipruntime.SessionStore, budget *adapter.BudgetMeter, artifact string, data []byte) error {
	if store == nil {
		return errors.New("AIP session store is unavailable")
	}
	if budget != nil {
		if err := store.UpdateBudget(budget.Status()); err != nil {
			return err
		}
	}
	if strings.TrimSpace(artifact) != "" && len(data) > 0 {
		_, err := store.Write(artifact, data)
		return err
	}
	return nil
}

// legacyAIPFactory keeps the standalone diagnostic command compatible while
// the normal Reasonix process uses the in-process factory injected by boot.
// It is intentionally not used by the Controller's user-facing route.
type legacyAIPFactory struct{}

func (legacyAIPFactory) NewAIPController(ctx context.Context, root string, options adapter.ReasonixOptions, role control.AIPRole, policy control.AIPPolicySpec, sink event.Sink) (*control.Controller, error) {
	ctrl, err := boot.Build(ctx, boot.Options{
		Model: options.Model, MaxSteps: options.MaxSteps, RequireKey: true, Sink: sink,
		WorkspaceRoot: root, SessionDir: options.SessionDir, AIPRole: role, AutoPricingCurrency: "CNY",
	})
	if err != nil {
		return nil, err
	}
	ctrl.SetAIPPolicy(policy)
	ctrl.EnsureSessionPath()
	return ctrl, nil
}

func deterministicBrief(request string, discovery aipruntime.Discovery) contract.IdeaBrief {
	return contract.NormalizeBrief(contract.IdeaBrief{
		Version: contract.Version, ID: deterministicBriefID(request, discovery.Snapshot.SHA256), RawRequest: request,
		IntentSummary: strings.TrimSpace(request), Requirements: []string{strings.TrimSpace(request)},
		NonGoals:     []string{"do not modify files outside approved scope", "do not install dependencies"},
		EvidenceRefs: append([]string{"snapshot:" + discovery.Snapshot.SHA256}, discovery.EvidencePaths...),
	})
}

func deterministicBriefID(request, snapshot string) string {
	hash, _ := contract.SHA256(struct {
		Request  string `json:"request"`
		Snapshot string `json:"snapshot"`
	}{strings.TrimSpace(request), snapshot})
	return "idea-" + hash[:16]
}

func parseRunOptions(args []string, stderr io.Writer) (runOptions, int) {
	fs := flag.NewFlagSet("aip-reasonix run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "project directory")
	model := fs.String("model", "", "configured Reasonix model")
	worker := fs.String("worker", "reasonix", "reasonix or mock")
	checkerName := fs.String("checker", "reasonix", "reasonix or mechanical")
	yes := fs.Bool("yes", false, "approve low/medium scope non-interactively")
	budgetCNY := fs.Float64("budget-cny", 0.10, "whole-session budget in CNY")
	budgetUSD := fs.Float64("budget-usd", 0, "deprecated whole-session budget in USD")
	sandboxed := fs.Bool("sandbox", true, "enforce OS sandbox for trusted commands")
	if err := fs.Parse(args); err != nil {
		return runOptions{}, 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: aip-reasonix run [flags] \"<request>\"")
		return runOptions{}, 2
	}
	if *worker != "reasonix" && *worker != "mock" || *checkerName != "reasonix" && *checkerName != "mechanical" || *budgetCNY <= 0 || *budgetUSD < 0 {
		fmt.Fprintln(stderr, "invalid worker, checker, or budget")
		return runOptions{}, 2
	}
	limit, legacyUSD := diagnosticBudget(*budgetCNY, *budgetUSD)
	return runOptions{request: fs.Arg(0), projectDir: *dir, model: *model, worker: *worker, checker: *checkerName, yes: *yes, budgetUSD: legacyUSD, budget: limit, sandbox: *sandboxed}, 0
}

func parseSmokeOptions(args []string, stderr io.Writer) (runOptions, int) {
	caseArg := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		caseArg = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("aip-reasonix smoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	model := fs.String("model", "", "configured Reasonix model")
	worker := fs.String("worker", "reasonix", "reasonix or mock")
	checkerName := fs.String("checker", "reasonix", "reasonix or mechanical")
	yes := fs.Bool("yes", false, "approve scope")
	budgetCNY := fs.Float64("budget-cny", 0.10, "whole-session budget in CNY")
	budgetUSD := fs.Float64("budget-usd", 0, "deprecated whole-session budget in USD")
	sandboxed := fs.Bool("sandbox", true, "enforce OS sandbox for trusted commands")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(stderr, "usage: aip-reasonix smoke <004|005|006> [flags]")
		return runOptions{}, 2
	}
	if caseArg == "" && fs.NArg() == 1 {
		caseArg = fs.Arg(0)
	}
	if caseArg == "" || fs.NArg() > 0 && fs.Arg(0) != caseArg {
		fmt.Fprintln(stderr, "usage: aip-reasonix smoke <004|005|006> [flags]")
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
		fmt.Fprintln(streams.Err, "aip-reasonix status:", err)
		return 1
	}
	data, _ := json.MarshalIndent(store.Status, "", "  ")
	fmt.Fprintln(streams.Out, string(data))
	return 0
}

func traceCommand(home string, args []string, streams IO) int {
	store, err := resolveSession(home, args)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix trace:", err)
		return 1
	}
	events, err := store.Events()
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix trace:", err)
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
		fmt.Fprintln(streams.Err, "aip-reasonix review:", err)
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
		fmt.Fprintln(streams.Err, "aip-reasonix accept:", err)
		return 1
	}
	receipt, err := aipruntime.AcceptSession(ctx, store)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix accept:", err)
		return 1
	}
	fmt.Fprintf(streams.Out, "AIP session %s accepted. Trusted verification passed after write-back (%s).\n", store.Status.SessionID, receipt.AfterSnapshotSHA256)
	return 0
}

func rejectCommand(home string, args []string, streams IO) int {
	store, err := resolveSession(home, args)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix reject:", err)
		return 1
	}
	if err := aipruntime.RejectSession(store); err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix reject:", err)
		return 1
	}
	fmt.Fprintf(streams.Out, "AIP session %s rejected. Source project was not modified.\n", store.Status.SessionID)
	return 0
}

func rollbackCommand(home string, args []string, streams IO) int {
	store, err := resolveSession(home, args)
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix rollback:", err)
		return 1
	}
	if err := aipruntime.RollbackSession(store); err != nil {
		fmt.Fprintln(streams.Err, "aip-reasonix rollback:", err)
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
		return openSessionAnyLayout(home, args[0])
	}
	if store, err := latestSessionAnyLayout(home); err != nil || store != nil {
		return store, err
	}
	return nil, errors.New("no AIP sessions found")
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
	return aipruntime.OpenSessionStore(filepath.Dir(filepath.Dir(dir)), id)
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
		store, openErr := aipruntime.OpenSessionStore(filepath.Dir(filepath.Dir(filepath.Dir(path))), status.SessionID)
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

func printScope(out io.Writer, proposal contract.ScopeProposal) {
	fmt.Fprintf(out, "AIP scope proposal (%s)\nRead:   %s\nWrite:  %s\nCreate: %s\nCommands: %s\n",
		proposal.Risk, strings.Join(proposal.ReadPaths, ", "), strings.Join(proposal.WritePaths, ", "),
		strings.Join(proposal.CreatePaths, ", "), strings.Join(proposal.CommandIDs, ", "))
}

func confirmScope(streams IO) bool {
	fmt.Fprint(streams.Out, "Approve this isolated scope? [y/N] ")
	line, _ := bufio.NewReader(streams.In).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

func randomNonce() string {
	data := make([]byte, 8)
	if _, err := rand.Read(data); err != nil {
		return time.Now().UTC().Format("150405.000000000")
	}
	return hex.EncodeToString(data)
}

func recordCapability(home string, options runOptions, proposal contract.ScopeProposal, result aipruntime.ExecutionResult, programHash string) {
	record := contract.CapabilityRecord{
		Version: contract.Version, Protocol: "aip-native-v0.8", Worker: options.worker, Checker: options.checker,
		Language: smokeLanguage(options.smokeCase), TaskType: smokeTaskType(options.smokeCase), ScopeRisk: string(proposal.Risk),
		TestCondition: strings.Join(proposal.CommandIDs, ","), TechnicalVerified: result.State == contract.StateReady,
		ScopeViolation: result.StopReason == "scope-violation", FalseVerification: false,
		Attempts: len(result.Attempts), StopReason: result.StopReason, RunSHA256: programHash,
	}
	_ = forecast.Append(filepath.Join(home, "capability-records.jsonl"), record)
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
	fmt.Fprintln(out, `AIP-Reasonix Native

Usage:
  aip-reasonix
  aip-reasonix run [flags] "<request>"
  aip-reasonix smoke <004|005|006> [flags]
  aip-reasonix semantic-smoke file-advisor --profile expert|guided|foundational
  aip-reasonix corpus-smoke <case-id> --worker mock|reasonix|aider
  aip-reasonix status [session]
  aip-reasonix trace <session>
  aip-reasonix review <session>
  aip-reasonix accept [session]
  aip-reasonix reject [session]
  aip-reasonix rollback [session]

Other Reasonix commands (setup, code, chat, acp) run with isolated AIP config.`)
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
