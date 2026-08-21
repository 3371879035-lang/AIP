package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/experience"
	"reasonix/internal/aip/feedback"
	"reasonix/internal/aip/forecast"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/config"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/memory"
)

type Coordinator struct {
	Factory     adapter.ControllerFactory
	ProjectRoot string
	// TaskRoot preserves a user-selected directory nested inside ProjectRoot.
	// Reasonix may keep the Git root for config and memory discovery, but AIP
	// must not silently widen a nested package task back to the whole repository.
	TaskRoot   string
	SessionDir string
	// StoreHome optionally pins the durable AIP session layout. It is used by
	// headless diagnostics that must remain addressable by the CLI delivery
	// commands and avoid deeply nested Windows workspace paths.
	StoreHome     string
	Budget        contract.Money
	BudgetUSD     float64 // Deprecated compatibility field.
	MaxModelCalls int
	MaxSteps      int
	Model         string
	Provider      string
	Endpoint      string
	// Profile only changes explanation depth and value-question phrasing. It
	// never weakens the frozen task, graph template, or verification contract.
	Profile       graph.UserProfile
	WorkerKind    string
	AiderBin      string
	AiderModel    string
	ToolchainsDir string
	// CapabilityResolver is an optional Host-owned metadata discovery port.
	// It has no authority to install or enable a capability; any result becomes
	// a disabled, single-task preflight lease until a later approved path exists.
	CapabilityResolver CapabilityResolver
	// CapabilityAcquirer is an optional Host-owned materialization port for a
	// pinned, documentation-only Skill. It never receives Builder authority and
	// cannot activate scripts, MCPs, or any capability requiring user approval.
	CapabilityAcquirer ReadOnlyCapabilityAcquirer
	ObservationStarts  map[string]observation.StartSpec
	Observers          map[semantic.InteractionTarget]observation.RuntimeObserver
	ObserveLive        bool
	// DisableSandbox is reserved for bounded diagnostics that explicitly opt
	// into unconfined execution. Normal Reasonix requests keep the default
	// sandboxed command contract.
	DisableSandbox bool
	// WindowsIsolatedFallback is a host-owned opt-in for Windows, where
	// Reasonix has no OS-level Bash sandbox. It runs commands only in an AIP
	// source snapshot and records the weaker confinement mode for delivery.
	// Models cannot enable it from task content.
	WindowsIsolatedFallback bool
	// Checker is an optional diagnostic override. Production runs leave it nil
	// and receive an isolated Reasonix checker; bounded fixtures may inject a
	// deterministic checker without changing GraphRunner ownership.
	Checker           aipruntime.CheckPort
	SyntheticProvider string
	Sink              event.Sink
	// MemoryStore is Reasonix's existing persistent-memory substrate. AIP's
	// typed JSONL remains authoritative; only confirmed AIP preferences are
	// projected here for desktop visibility and ordinary-session recall.
	MemoryStore memory.Store

	mu     sync.RWMutex
	status contract.AIPRunStatus
}

const (
	complexReflectionModelCallTimeout = 10 * time.Minute
	specCheckerModelCallTimeout       = 10 * time.Minute
	l1ArbitrationModelCallTimeout     = 10 * time.Minute
	l1DeliveryModelCallTimeout        = 5 * time.Minute
)

func verifierModelCallTimeout(assurance graph.AssuranceLevel) time.Duration {
	switch assurance {
	case graph.AssuranceA3, graph.AssuranceA4:
		return 10 * time.Minute
	case graph.AssuranceA2:
		return 8 * time.Minute
	case graph.AssuranceA1:
		return 5 * time.Minute
	default:
		return 3 * time.Minute
	}
}

func checkerModelCallTimeout(assurance graph.AssuranceLevel) time.Duration {
	return verifierModelCallTimeout(assurance)
}

// requiresReflectionLane is Host policy, not a model-controlled edge. A
// bounded capability request is meaningful only when the isolated Research
// lane is available to evaluate it; it cannot silently turn into an extra
// Builder tool or an unreviewed installation.
func requiresReflectionLane(assurance graph.AssuranceLevel, method *adapter.MethodGraphResult) bool {
	return graph.AtLeast(assurance, graph.AssuranceA3) || (method != nil && strings.TrimSpace(method.CapabilityNeed) != "")
}

const acceptanceCriticDeferredArtifact = "acceptance-critic-deferred.json"

func applyAcceptanceCriticPreparation(prepared *aipruntime.AcceptancePreparationResult, critic aipruntime.HiddenOverlayPreparationResult, completed bool) aipruntime.FrozenHiddenOverlay {
	if prepared == nil || !completed {
		return aipruntime.FrozenHiddenOverlay{}
	}
	prepared.Plan = critic.Plan
	return critic.Overlay
}

var _ control.AIPCoordinator = (*Coordinator)(nil)

func (c *Coordinator) ShouldHandle(input string) bool {
	route, err := routeForRequest(input)
	return err == nil && route.Kind != scope.RouteChat
}

// routeForRequest keeps admission and execution on the same route decision.
// A valid bootstrap contract is an explicit bounded programming request, even
// if its long safety preamble is otherwise classified as ordinary chat.
func routeForRequest(input string) (scope.RouteDecision, error) {
	taskInput, _, splitErr := splitUserAssurancePreference(input)
	if splitErr != nil {
		return scope.RouteDecision{}, splitErr
	}
	route := scope.ClassifyRoute(taskInput)
	if _, enabled, err := bootstrapExperimentContractFromRequest(taskInput); enabled {
		if err != nil {
			return route, err
		}
		return scope.RouteDecision{Kind: scope.RouteProgramming, Reason: "bootstrap-experiment-contract"}, nil
	}
	return route, nil
}

func (c *Coordinator) Status() contract.AIPRunStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.status
}

func (c *Coordinator) setStatus(state contract.State, stage, stop string, needsInput bool, budget *adapter.BudgetMeter) {
	c.mu.Lock()
	c.status.Version = contract.Version
	c.status.State = state
	c.status.Stage = stage
	c.status.StopReason = stop
	c.status.NeedsInput = needsInput
	if budget != nil {
		c.status.Budget = budget.Status()
		if c.status.Budget.Limit.Currency == "USD" {
			c.status.BudgetUSD = c.status.Budget.Limit.Amount
			c.status.SpentUSD = c.status.Budget.Spent.Amount
		}
	}
	status := c.status
	c.mu.Unlock()
	if c.Sink != nil {
		c.Sink.Emit(event.Event{Kind: event.Phase, Text: stage, Detail: stop})
		c.Sink.Emit(event.Event{Kind: event.AIPStateChanged, AIP: &event.AIPState{
			RunID: status.RunID, Stage: status.Stage, State: status.State,
			Role: status.Role, Risk: status.Risk, StopReason: status.StopReason,
			NeedsInput: status.NeedsInput,
		}})
	}
}

func (c *Coordinator) Run(ctx context.Context, req control.AIPRunRequest) error {
	if c.Factory == nil {
		return errors.New("native AIP coordinator has no agent factory")
	}
	originalRawInput := req.RawInput
	taskInput, userAssurance, splitErr := splitUserAssurancePreference(originalRawInput)
	if splitErr != nil {
		return splitErr
	}
	// A user may explicitly ask to inspect prior experience, but that is an
	// interaction directive rather than a requirement for the code change.
	// Keep the original wording for the Host-side request record below while
	// ensuring it cannot perturb FrozenTask or Execution hashes.
	taskInput = stripHistoricalExperienceDirective(taskInput)
	route, routeErr := routeForRequest(taskInput)
	if routeErr != nil {
		return routeErr
	}
	if route.Kind == scope.RouteChat {
		return errors.New("native AIP coordinator received a chat-only request")
	}
	root := strings.TrimSpace(req.WorkspaceRoot)
	if root == "" {
		root = strings.TrimSpace(c.ProjectRoot)
	}
	root = boundedTaskRoot(root, c.TaskRoot)
	root, err := filepath.Abs(root)
	if err != nil || root == "" {
		return errors.New("AIP requires a valid project workspace")
	}

	budget := adapter.NewNativeBudgetMeter(c.budgetLimit(), c.modelCallLimit())
	identityProvider, identityModel := c.Provider, c.Model
	if strings.TrimSpace(c.SyntheticProvider) != "" {
		if strings.TrimSpace(identityProvider) == "" {
			identityProvider = c.SyntheticProvider
		}
		if strings.TrimSpace(identityModel) == "" {
			identityModel = "synthetic"
		}
	}
	if err := budget.SetModelIdentity(identityProvider, identityModel, c.Endpoint); err != nil {
		return fmt.Errorf("freeze AIP model identity: %w", err)
	}
	if strings.TrimSpace(c.SyntheticProvider) != "" {
		budget.MarkSynthetic(c.SyntheticProvider)
	}
	store, err := aipruntime.NewSessionStore(c.linkedRunHome(req.SessionPath), originalRawInput, root)
	if err != nil {
		return err
	}
	runJournal := graph.NewFileRunJournal(filepath.Join(store.Dir, "run-journal"))
	req.RawInput = taskInput
	req.Input = taskInput
	if err := store.SetExperienceHome(c.experienceHome(store.Home)); err != nil {
		return err
	}
	if err := store.LinkParent(req.SessionPath); err != nil {
		return err
	}
	feedbackStore, _, feedbackStoreErr := store.FeedbackStore()
	if feedbackStoreErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "feedback-store", feedbackStoreErr.Error(), false)
	}
	if candidate, pending, candidateErr := feedbackStore.PendingRevisionCandidate(); candidateErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "feedback-revision", candidateErr.Error(), false)
	} else if pending && feedbackRevisionContinuation(req.RawInput) {
		if _, resolutionErr := feedbackStore.AppendRevisionResolution(feedback.RevisionResolution{
			ID:          "feedback-revision-confirmed-" + shortID(candidate.ID+"\n"+store.Status.SessionID),
			CandidateID: candidate.ID, Decision: "confirmed", RunID: store.Status.SessionID,
		}); resolutionErr != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "feedback-revision", resolutionErr.Error(), false)
		}
		original := req.RawInput
		req.RawInput = feedbackRevisionInput(candidate, original)
		req.Input = req.RawInput
		_, _ = store.WriteJSON("feedback-revision-context.json", struct {
			Candidate        feedback.RevisionCandidate `json:"candidate"`
			UserConfirmation string                     `json:"user_confirmation"`
		}{Candidate: candidate, UserConfirmation: original})
		_ = store.Record("feedback.revision.confirmed", "feedback-revision-context.json", candidate.ID)
	}
	defer func() { _, _ = store.WriteJSON("model-calls.json", budget.CallManifest()) }()
	var taskCapabilityLease *graph.CapabilityLease
	var taskCapabilityResolution *capabilityLeaseResolution
	defer func() { finalizeTaskCapabilityLease(store, taskCapabilityLease) }()
	preparationReceipts := make([]graph.NodeReceipt, 0, 10)
	recordPreparationReceipt := func(receipt graph.NodeReceipt) error {
		sequence := len(preparationReceipts) + 1
		path := fmt.Sprintf("graph-receipt-%02d-%s.json", sequence, receipt.NodeID)
		if _, err := store.WriteJSON(path, receipt); err != nil {
			return err
		}
		if _, err := store.WriteJSON("graph-receipt-"+receipt.NodeID+".json", receipt); err != nil {
			return err
		}
		if err := store.Record("graph.node."+string(receipt.Status), path, receipt.StopReason); err != nil {
			return err
		}
		preparationReceipts = append(preparationReceipts, receipt)
		return nil
	}
	persistPreparationState := func(state graph.GraphInstance) error {
		_, writeErr := store.WriteJSON("graph-state.json", state)
		return writeErr
	}
	_, requestGraphTemplate, graphErr := buildGraphArtifacts(
		contract.IntentDraft{ID: "request-" + shortID(req.RawInput), Goal: req.RawInput, Requirements: []contract.IntentRequirement{{ID: "request", Description: req.RawInput}}},
		contract.AcceptanceBundle{Criteria: []contract.AcceptanceCriterion{{ID: "request", RequirementIDs: []string{"request"}, Description: req.RawInput}}},
		contract.ScopeProposal{}, false,
	)
	if graphErr != nil {
		return graphErr
	}
	requestGraph, graphErr := graph.Start(requestGraphTemplate, graph.GraphSeed{Request: req.RawInput, WorkspaceRoot: root, ParentSessionID: req.SessionPath, Route: string(route.Kind)})
	if graphErr != nil {
		return graphErr
	}
	if _, graphErr = runJournal.Commit(ctx, graph.RunSnapshot{Graph: requestGraph}, nil); graphErr != nil {
		return fmt.Errorf("persist initial graph snapshot: %w", graphErr)
	}
	if _, graphErr := store.WriteJSON("graph-instance.json", requestGraph); graphErr != nil {
		return graphErr
	}
	if _, graphErr := store.WriteJSON("graph-state.json", requestGraph); graphErr != nil {
		return graphErr
	}
	if _, graphErr := store.WriteJSON("graph-template.json", requestGraphTemplate); graphErr != nil {
		return graphErr
	}
	if _, graphErr := store.WriteJSON("graph-seed.json", requestGraph); graphErr != nil {
		return graphErr
	}
	c.mu.Lock()
	c.status = contract.AIPRunStatus{
		Version: contract.Version, RunID: store.Status.SessionID, ParentSessionID: req.SessionPath,
		Role: "user", Risk: contract.ScopeLow, Budget: budget.Status(),
	}
	c.mu.Unlock()
	if err := c.transition(store, budget, contract.StateAligning, "aligning", "alignment.started", "", false); err != nil {
		return err
	}

	var inspection aipruntime.ProjectInspection
	var repositoryIndex aipruntime.RepositoryIndex
	var observationStarts map[string]observation.StartSpec
	var observers map[semantic.InteractionTarget]observation.RuntimeObserver
	var selectedWorker aipruntime.Worker
	var pythonToolchains []aipruntime.PythonToolchainReceipt
	bootstrapContract, bootstrapEnabled, bootstrapContractErr := bootstrapExperimentContractFromRequest(req.RawInput)
	if bootstrapContractErr != nil {
		return bootstrapContractErr
	}
	explicitReadPaths, explicitReadRestricted, explicitReadErr := explicitReadPathsFromRequest(root, req.RawInput)
	restrictedReadPaths := explicitReadPaths
	if bootstrapEnabled {
		restrictedReadPaths = bootstrapContract.ReadPaths
	}
	restrictedInspection := bootstrapEnabled || explicitReadRestricted
	inspectStage := "inspect"
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "inspect", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		var inspectErr error
		if explicitReadErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: explicitReadErr.Error()}, explicitReadErr
		}
		if restrictedInspection {
			inspection, inspectErr = aipruntime.InspectProjectPaths(root, restrictedReadPaths)
		} else {
			inspection, inspectErr = aipruntime.InspectProject(root)
		}
		if inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		inspection, inspectErr = applyBootstrapVerificationContract(inspection, req.RawInput)
		if inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		if c.sandboxDisabled() {
			for i := range inspection.Commands {
				inspection.Commands[i].EnforceSandbox = false
			}
		}
		inspection.Commands, pythonToolchains, inspectErr = aipruntime.PinManagedPythonCommands(inspection.Commands, c.managedToolchainsDir(root))
		if inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		if _, inspectErr = store.WriteJSON("project-inspection.json", inspection); inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		if len(pythonToolchains) > 0 {
			if _, inspectErr = store.WriteJSON("python-toolchain-preflight.json", pythonToolchains); inspectErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
			}
		}
		if restrictedInspection {
			repositoryIndex, inspectErr = aipruntime.BuildRepositoryIndexForPaths(restrictedReadPaths)
		} else {
			repositoryIndex, inspectErr = aipruntime.BuildRepositoryIndex(ctx, root)
		}
		if inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: "repository-index: " + inspectErr.Error()}, inspectErr
		}
		if _, inspectErr = store.WriteJSON("repository-index.json", repositoryIndex); inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		inspectStage = "observer-preflight"
		observationStarts, observers, inspectErr = c.runtimeObservationBackends(root, req.RawInput)
		if inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		// All sandbox, command, observer, and worker preflights complete before
		// the Aligner can spend a token. Windows has no OS-level Bash sandbox,
		// so an explicitly enabled host fallback proves command startup only in a
		// disposable source copy and records that weaker boundary.
		inspectStage = "preflight"
		if c.windowsIsolatedFallbackEnabled() {
			preflightDestination := filepath.Join(store.Dir, "preflight-workspace")
			var preflightWorkspace aipruntime.Workspace
			var preflightErr error
			if restrictedInspection {
				preflightDestination = filepath.Join(store.Dir, "preflight-restricted-workspace")
				preflightWorkspace, preflightErr = aipruntime.PrepareReusableRestrictedIsolatedWorkspace(root, preflightDestination, restrictedReadPaths)
			} else {
				preflightWorkspace, preflightErr = aipruntime.PrepareReusableIsolatedWorkspace(root, preflightDestination)
			}
			if preflightErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: preflightErr.Error()}, preflightErr
			}
			if preflightWorkspace.SourceSnapshot.SHA256 != inspection.Snapshot.SHA256 {
				preflightErr = errors.New("project-snapshot-changed")
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: preflightErr.Error()}, preflightErr
			}
			if preflightErr = aipruntime.PreflightIsolatedWorkspaceCommands(ctx, preflightWorkspace.Root, inspection.Commands); preflightErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: preflightErr.Error()}, preflightErr
			}
			if _, preflightErr = store.WriteJSON("windows-isolated-preflight.json", struct {
				Mode           string   `json:"mode"`
				SourceRoot     string   `json:"source_root"`
				WorkspaceRoot  string   `json:"workspace_root"`
				SnapshotSHA256 string   `json:"snapshot_sha256"`
				CommandIDs     []string `json:"command_ids"`
			}{
				Mode: "windows-isolated-workspace-fallback", SourceRoot: root, WorkspaceRoot: preflightWorkspace.Root,
				SnapshotSHA256: preflightWorkspace.SourceSnapshot.SHA256, CommandIDs: commandIDs(inspection.Commands),
			}); preflightErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: preflightErr.Error()}, preflightErr
			}
		} else {
			if inspectErr = verificationPreflight(inspection.Commands, true); inspectErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
			}
			if inspectErr = aipruntime.PreflightCommands(ctx, root, inspection.Commands); inspectErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
			}
		}
		if len(observationStarts) > 0 {
			inspectStage = "observer-preflight"
			if inspectErr = aipruntime.PreflightObservationCapabilities(ctx, root, filepath.Join(store.Dir, "evidence", "observer-preflight"), observationStarts, observers); inspectErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
			}
		}
		inspectStage = "worker-preflight"
		selectedWorker, inspectErr = c.worker(store, budget)
		if inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		if aiderWorker, ok := selectedWorker.(*adapter.AiderWorker); ok {
			config.LoadProviderCredentialsForRoot(root)
			receipt, preflightErr := aiderWorker.Preflight(ctx)
			_, _ = store.WriteJSON("worker-preflight.json", receipt)
			if preflightErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: preflightErr.Error()}, preflightErr
			}
		}
		artifacts := []string{"project-inspection.json", "repository-index.json"}
		if c.windowsIsolatedFallbackEnabled() {
			artifacts = append(artifacts, "windows-isolated-preflight.json")
		}
		if len(pythonToolchains) > 0 {
			artifacts = append(artifacts, "python-toolchain-preflight.json")
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			StopReason: "project-and-runtime-preflight-passed",
			Artifacts:  artifacts,
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, inspectStage, graphErr.Error(), false)
	}
	_, _ = store.WriteJSON("graph-state.json", requestGraph)

	var evidencePaths []string
	var brief contract.IdeaBrief
	var draft contract.IntentDraft
	var preReflection *adapter.ReflectionResult
	var meaningFrame semantic.MeaningFrame
	understandStopState := contract.StateNeedsHumanReview
	understandStopStage := "understand"
	understandStopReason := ""
	understandNeedsInput := false
	failUnderstand := func(node graph.NodeTemplate, state contract.State, stage, reason string, needsInput bool, cause error) (graph.NodeReceipt, error) {
		understandStopState = state
		understandStopStage = stage
		understandStopReason = reason
		understandNeedsInput = needsInput
		if cause == nil {
			cause = errors.New(reason)
		}
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: reason}, cause
	}
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "understand", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		evidencePaths = alignmentEvidence(inspection, req.RawInput)
		bootstrap, bootstrapEnabled, bootstrapErr := bootstrapExperimentContractFromRequest(req.RawInput)
		if bootstrapErr != nil {
			return failUnderstand(node, contract.StateNeedsHumanReview, "aligning", bootstrapErr.Error(), false, bootstrapErr)
		}
		var alignErr error
		if bootstrapEnabled {
			// Exact bootstrap contracts already carry host-validated scope and a
			// verifier command. Project their semantics once instead of asking L1
			// to repeat the whole contract into every downstream role context.
			brief = bootstrapIdeaBrief(req.RawInput, evidencePaths, bootstrap)
		} else {
			brief = fallbackBrief(req.RawInput, evidencePaths, nil)
			candidate, candidateErr := adapter.AlignIdeaBrief(ctx, req.RawInput, root, evidencePaths, adapter.ReasonixOptions{
				Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "aligner"),
				Budget: budget, Factory: c.Factory,
			})
			alignErr = candidateErr
			if candidate.Transcript != "" {
				_, _ = store.Write("alignment-transcript.jsonl", []byte(candidate.Transcript))
			}
			if alignErr != nil {
				brief = fallbackBrief(req.RawInput, evidencePaths, alignErr)
				_, _ = store.WriteJSON("alignment-error.json", struct {
					Error     string `json:"error"`
					SessionID string `json:"session_id"`
				}{Error: alignErr.Error(), SessionID: candidate.SessionID})
			} else {
				brief = candidate.Brief
				brief.ID = "idea-" + shortID(req.RawInput)
				brief.RawRequest = req.RawInput
				brief = contract.NormalizeBrief(brief)
			}
		}
		if _, writeErr := store.WriteJSON("idea-brief.json", brief); writeErr != nil {
			return failUnderstand(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
		}

		meaningFrame = meaningFrameFromBrief(brief, route, alignErr != nil)
		var technicalVerificationConstraints []semantic.MeaningRequirement
		meaningFrame, technicalVerificationConstraints = separateVerificationProcessRequirements(meaningFrame)
		if len(technicalVerificationConstraints) > 0 {
			_, _ = store.WriteJSON("technical-verification-constraints.json", technicalVerificationConstraints)
		}
		if _, writeErr := store.WriteJSON("meaning-frame.json", meaningFrame); writeErr != nil {
			return failUnderstand(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			StopReason: "meaning-frame-created",
			Artifacts:  []string{"idea-brief.json", "meaning-frame.json"},
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		if understandStopReason == "" {
			understandStopReason = graphErr.Error()
		}
		return c.stop(store, budget, understandStopState, understandStopStage, understandStopReason, understandNeedsInput)
	}

	guidanceRound := 0
	understandStopStage = "guiding"
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "guidance", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		guidanceRound++
		agenda, agendaErr := semantic.BuildDecisionAgenda(meaningFrame, 5)
		if agendaErr != nil {
			return failUnderstand(node, contract.StateNeedsHumanReview, "guiding", agendaErr.Error(), false, agendaErr)
		}
		unknown, hasQuestion := semantic.NextDecisionQuestion(agenda)
		if hasQuestion {
			if transitionErr := c.transition(store, budget, contract.StateGuiding, "guiding", "intent.guidance.requested", unknown.ID, false); transitionErr != nil {
				return failUnderstand(node, contract.StateNeedsHumanReview, "guiding", transitionErr.Error(), false, transitionErr)
			}
			if !req.Interactive || req.Ask == nil {
				reason := "unresolved-high-impact-intent:" + unknown.ID
				return failUnderstand(node, contract.StateNeedsInput, "guiding", reason, true, nil)
			}
			selected, askErr := askGuidance(ctx, req.Ask, unknown)
			if askErr != nil {
				return failUnderstand(node, contract.StateRejected, "guiding", askErr.Error(), false, askErr)
			}
			updated, decision, guidanceErr := applyMeaningGuidanceSelection(meaningFrame, unknown, selected, "user")
			if guidanceErr != nil {
				return failUnderstand(node, contract.StateRejected, "guiding", guidanceErr.Error(), false, guidanceErr)
			}
			meaningFrame = updated
			_, _ = store.WriteJSON(fmt.Sprintf("guidance-%02d.json", guidanceRound), decision)
			_, _ = store.WriteJSON("meaning-frame.json", meaningFrame)
			nextAgenda, nextErr := semantic.BuildDecisionAgenda(meaningFrame, 5)
			if nextErr != nil {
				return failUnderstand(node, contract.StateNeedsHumanReview, "guiding", nextErr.Error(), false, nextErr)
			}
			if _, moreQuestions := semantic.NextDecisionQuestion(nextAgenda); moreQuestions {
				if guidanceRound >= 5 {
					understandStopState = contract.StateNeedsInput
					understandStopStage = "guiding"
					understandStopReason = "intent-alignment-limit"
					understandNeedsInput = true
					return graph.NodeReceipt{
						NodeID: node.ID, Role: node.Role, Status: graph.Blocked,
						StopReason: understandStopReason,
						Artifacts:  []string{fmt.Sprintf("guidance-%02d.json", guidanceRound), "meaning-frame.json"},
					}, nil
				}
				return graph.NodeReceipt{
					NodeID: node.ID, Role: node.Role, Status: graph.Running,
					StopReason: "guidance-answer-recorded",
					Artifacts:  []string{fmt.Sprintf("guidance-%02d.json", guidanceRound), "meaning-frame.json"},
				}, nil
			}
		}
		if agenda, agendaErr := semantic.BuildDecisionAgenda(meaningFrame, 5); agendaErr != nil {
			return failUnderstand(node, contract.StateNeedsHumanReview, "guiding", agendaErr.Error(), false, agendaErr)
		} else if _, hasQuestion := semantic.NextDecisionQuestion(agenda); hasQuestion {
			return failUnderstand(node, contract.StateNeedsInput, "guiding", "intent-alignment-limit", true, nil)
		}
		if validateErr := semantic.ValidateMeaningFrame(meaningFrame); validateErr != nil {
			return failUnderstand(node, contract.StateNeedsInput, "meaning-frame", validateErr.Error(), true, validateErr)
		}
		currentState := c.Status().State
		if currentState != contract.StateGuiding {
			currentState = contract.StateAligning
		}
		if transitionErr := c.transition(store, budget, currentState, "semantic-checking", "spec-check.started", "", false); transitionErr != nil {
			return failUnderstand(node, contract.StateNeedsHumanReview, "semantic-checking", transitionErr.Error(), false, transitionErr)
		}
		specChecker := &adapter.ReasonixSpecChecker{Options: adapter.ReasonixOptions{
			Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "spec-checker"),
			Budget: budget, Factory: c.Factory, ModelCallTimeout: specCheckerModelCallTimeout,
		}}
		specCheck, specTranscript, specErr := specChecker.Review(ctx, meaningFrame, root, evidencePaths)
		if specTranscript != "" {
			_, _ = store.Write("spec-check-transcript.jsonl", []byte(specTranscript))
		}
		if specErr != nil {
			_, _ = store.WriteJSON("spec-check-error.json", struct {
				Error string `json:"error"`
			}{Error: specErr.Error()})
			return failUnderstand(node, contract.StateNeedsHumanReview, "semantic-checking", specErr.Error(), false, specErr)
		}
		if _, writeErr := store.WriteJSON("spec-check-result.json", specCheck); writeErr != nil {
			return failUnderstand(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
		}
		if specCheckRequiresSemanticRepair(specCheck) {
			repairedCandidate, repairErr := adapter.RepairIdeaBriefFromSpecCheck(ctx, req.RawInput, root, evidencePaths, meaningFrame, specCheck, adapter.ReasonixOptions{
				Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "aligner-semantic-repair"),
				Budget: budget, Factory: c.Factory, ModelCallTimeout: specCheckerModelCallTimeout,
			})
			if repairedCandidate.Transcript != "" {
				_, _ = store.Write("semantic-repair-transcript.jsonl", []byte(repairedCandidate.Transcript))
			}
			if repairErr != nil {
				_, _ = store.WriteJSON("semantic-repair-error.json", struct {
					Error     string `json:"error"`
					SessionID string `json:"session_id"`
				}{Error: repairErr.Error(), SessionID: repairedCandidate.SessionID})
				return failUnderstand(node, contract.StateNeedsInput, "semantic-checking", "spec-check-needs-input", true, repairErr)
			}
			brief = repairedCandidate.Brief
			brief.ID = "idea-" + shortID(req.RawInput)
			brief.RawRequest = req.RawInput
			brief = contract.NormalizeBrief(brief)
			if _, writeErr := store.WriteJSON("semantic-repair-idea-brief.json", brief); writeErr != nil {
				return failUnderstand(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
			}
			meaningFrame = meaningFrameFromBrief(brief, route, false)
			var repairedTechnical []semantic.MeaningRequirement
			meaningFrame, repairedTechnical = separateVerificationProcessRequirements(meaningFrame)
			if validateErr := semantic.ValidateMeaningFrame(meaningFrame); validateErr != nil {
				return failUnderstand(node, contract.StateNeedsInput, "semantic-checking", "semantic-repair-invalid", true, validateErr)
			}
			if len(repairedTechnical) > 0 {
				_, _ = store.WriteJSON("technical-verification-constraints.json", repairedTechnical)
			}
			if _, writeErr := store.WriteJSON("meaning-frame-repair-01.json", meaningFrame); writeErr != nil {
				return failUnderstand(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
			}
			_, _ = store.WriteJSON("meaning-frame.json", meaningFrame)

			recheck := &adapter.ReasonixSpecChecker{Options: adapter.ReasonixOptions{
				Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "spec-checker-after-semantic-repair"),
				Budget: budget, Factory: c.Factory, ModelCallTimeout: specCheckerModelCallTimeout,
			}}
			specCheck, specTranscript, specErr = recheck.Review(ctx, meaningFrame, root, evidencePaths)
			if specTranscript != "" {
				_, _ = store.Write("spec-check-recheck-transcript.jsonl", []byte(specTranscript))
			}
			if specErr != nil {
				return failUnderstand(node, contract.StateNeedsHumanReview, "semantic-checking", specErr.Error(), false, specErr)
			}
			if _, writeErr := store.WriteJSON("spec-check-result-repair-01.json", specCheck); writeErr != nil {
				return failUnderstand(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
			}
			_, _ = store.WriteJSON("spec-check-result.json", specCheck)
			if specCheck.Verdict == semantic.SpecCheckNeedsInput {
				return failUnderstand(node, contract.StateNeedsInput, "semantic-checking", "spec-check-needs-input-after-repair", true, nil)
			}
		}
		if specCheck.Verdict != semantic.SpecCheckPass {
			return failUnderstand(node, contract.StateNeedsHumanReview, "semantic-checking", "spec-check-blocked", false, nil)
		}
		var compileErr error
		draft, compileErr = semantic.CompileIntent(meaningFrame, specCheck)
		if compileErr != nil {
			return failUnderstand(node, contract.StateNeedsHumanReview, "semantic-checking", compileErr.Error(), false, compileErr)
		}
		if _, writeErr := store.WriteJSON("intent-draft.json", draft); writeErr != nil {
			return failUnderstand(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			StopReason: "intent-and-spec-check-passed",
			Artifacts:  []string{"meaning-frame.json", "spec-check-result.json", "intent-draft.json"},
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		if understandStopReason == "" {
			understandStopReason = graphErr.Error()
		}
		return c.stop(store, budget, understandStopState, understandStopStage, understandStopReason, understandNeedsInput)
	}
	requestGraph, graphErr = graph.FreezeTask(requestGraph, frozenTaskSemantics(draft))
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "freeze-task", graphErr.Error(), false)
	}
	requestGraph, graphErr = advancePreparedGraphNodePersisted(ctx, requestGraph, "freeze-task", graph.Passed, "task-semantics-frozen", recordPreparationReceipt, persistPreparationState, runJournal, "frozen-task-semantics.json")
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "graph.freeze-task", graphErr.Error(), false)
	}
	_, _ = store.WriteJSON("frozen-task-semantics.json", frozenTaskSemantics(draft))
	_, _ = store.WriteJSON("graph-instance.json", requestGraph)
	_, _ = store.WriteJSON("graph-state.json", requestGraph)
	if err := c.transition(store, budget, contract.StateAwaitingScope, "awaiting_scope", "scope.derivation.started", route.Reason, false); err != nil {
		return err
	}

	var discovery aipruntime.Discovery
	var workspace aipruntime.Workspace
	var proposal contract.ScopeProposal
	var approval contract.ScopeApproval
	scopeStopState := contract.StateNeedsHumanReview
	scopeStopStage := "awaiting_scope"
	scopeStopReason := ""
	scopeNeedsInput := false
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "scope", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		var scopeErr error
		discovery, scopeErr = deriveScopeForFrozenIntent(inspection, draft)
		if scopeErr != nil {
			scopeStopState = contract.StateNeedsInput
			scopeStopReason = "needs-scope"
			scopeNeedsInput = true
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		if scopeErr = aipruntime.AttachObservationCommands(&discovery, observationStarts); scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		preview, proposeErr := scope.Propose(discovery.Trusted, discovery.Candidate)
		if proposeErr != nil {
			scopeStopReason = proposeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, proposeErr
		}
		if _, scopeErr = store.WriteJSON("scope-preview.json", preview); scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		c.mu.Lock()
		c.status.Risk = preview.Risk
		c.mu.Unlock()
		if preview.Risk == contract.ScopeHigh || len(preview.BlockedReasons) > 0 {
			scopeStopReason = "high-risk-scope:" + strings.Join(preview.BlockedReasons, ",")
			scopeErr = errors.New(scopeStopReason)
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		if preview.Risk == contract.ScopeMedium {
			if bootstrapScopeExplicitlyAuthorized(req.RawInput, preview) {
				// The user supplied every read path, every newly-created file, and
				// the one verification command in this request. The resulting
				// receipt remains bound to the current snapshot below.
			} else if !req.Interactive || req.Ask == nil {
				scopeStopState = contract.StateNeedsInput
				scopeStopReason = "scope-approval-required"
				scopeNeedsInput = true
				scopeErr = errors.New(scopeStopReason)
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
			} else if scopeErr = askScope(ctx, req.Ask, preview); scopeErr != nil {
				scopeStopState = contract.StateRejected
				scopeStopReason = scopeErr.Error()
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
			}
		}

		// Scope owns isolation: no workspace exists until intent and exact
		// permissions are stable, and the source remains untouched.
		scopeStopStage = "isolation"
		if restrictedInspection {
			workspace, scopeErr = aipruntime.PrepareRestrictedIsolatedWorkspace(root, filepath.Join(store.Dir, "workspace"), restrictedReadPaths)
		} else {
			workspace, scopeErr = aipruntime.PrepareIsolatedWorkspace(root, filepath.Join(store.Dir, "workspace"))
		}
		if scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		if workspace.SourceSnapshot.SHA256 != inspection.Snapshot.SHA256 {
			scopeStopReason = "project-snapshot-changed"
			scopeErr = errors.New(scopeStopReason)
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		scopeStopStage = "awaiting_scope"
		discovery.Trusted.ProjectRoot = workspace.Root
		discovery.Snapshot.Root = workspace.Root
		if c.sandboxDisabled() {
			for i := range discovery.Commands {
				discovery.Commands[i].EnforceSandbox = false
			}
		}
		proposal, scopeErr = scope.Propose(discovery.Trusted, discovery.Candidate)
		if scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		approval, scopeErr = scope.Approve(proposal, "reasonix-user", fmt.Sprintf("%d", time.Now().UnixNano()))
		if scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		_, _ = store.WriteJSON("source-snapshot.json", workspace.SourceSnapshot)
		_, _ = store.WriteJSON("scope-proposal.json", proposal)
		_, _ = store.WriteJSON("scope-approval.json", approval)
		_, _ = store.WriteJSON("verification-commands.json", discovery.Commands)
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			StopReason: "scope-approved-and-isolated",
			Artifacts:  []string{"scope-proposal.json", "scope-approval.json", "source-snapshot.json", "verification-commands.json"},
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		if scopeStopReason == "" {
			scopeStopReason = graphErr.Error()
		}
		return c.stop(store, budget, scopeStopState, scopeStopStage, scopeStopReason, scopeNeedsInput)
	}
	_, _ = store.WriteJSON("graph-state.json", requestGraph)

	acceptance, err := acceptanceFromIntent(draft, proposal, discovery.Commands)
	if err != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "acceptance", err.Error(), false)
	}
	capabilityTask, _, capabilityTaskErr := buildGraphArtifacts(draft, acceptance, proposal, false)
	if capabilityTaskErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "capability-lease", capabilityTaskErr.Error(), false)
	}
	complexity := AssessComplexity(len(draft.Requirements), len(proposal.WritePaths), len(proposal.CreatePaths), len(draft.Unknowns), len(proposal.WritePaths)+len(proposal.CreatePaths) > 1)
	if _, err := store.WriteJSON("complexity-assessment.json", complexity); err != nil {
		return err
	}
	assuranceAssessment := assessTaskAssurance(req.RawInput, draft, proposal, discovery.Commands)
	taskVector := assuranceAssessment.Vector
	assurance, assuranceResolution, assuranceErr := resolveUserAssurancePreference(taskVector, userAssurance)
	if assuranceErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "assurance", assuranceErr.Error(), false)
	}
	assuranceAssessment.UserPreference = userAssurance
	assuranceAssessment.Resolution = assuranceResolution
	if userAssurance.Explicit {
		assuranceAssessment.Signals = append(assuranceAssessment.Signals, "user-execution-mode:"+userAssurance.Mode, "user-assurance-resolution:"+assuranceResolution)
	}
	if _, err := store.WriteJSON("task-vector.json", taskVector); err != nil {
		return err
	}
	if _, err := store.WriteJSON("task-assurance-assessment.json", assuranceAssessment); err != nil {
		return err
	}
	if _, err := store.WriteJSON("assurance-level.json", struct {
		Level      graph.AssuranceLevel `json:"level"`
		Requested  graph.AssuranceLevel `json:"requested,omitempty"`
		UserMode   string               `json:"user_mode,omitempty"`
		Resolution string               `json:"resolution"`
	}{Level: assurance, Requested: userAssurance.Requested, UserMode: userAssurance.Mode, Resolution: assuranceResolution}); err != nil {
		return err
	}
	// L2 is not another product or model. It is a responsibility-scoped view
	// of Reasonix which may request only a bounded reflection lane. Mechanical
	// A0/A1 work is deliberately not made slower by another model call.
	var methodGraphResult *adapter.MethodGraphResult
	if graph.AtLeast(assurance, graph.AssuranceA2) {
		requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "method-graph", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
			planner := &adapter.ReasonixMethodPlanner{Options: adapter.ReasonixOptions{
				Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "method-planner"),
				Budget: budget, Factory: c.Factory,
			}}
			result, planErr := planner.Propose(ctx, frozenTaskSemantics(draft), taskVector, root, evidencePaths)
			if result.Transcript != "" {
				_, _ = store.Write("method-graph-transcript.jsonl", []byte(result.Transcript))
			}
			if planErr != nil {
				_, _ = store.WriteJSON("method-graph-error.json", struct {
					Error string `json:"error"`
				}{Error: planErr.Error()})
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: planErr.Error()}, planErr
			}
			methodGraphResult = &result
			stopReason := "bounded-method-graph-proposed"
			signals := map[string]string{
				"requested_assurance": string(result.Proposal.Assurance),
				"alternatives":        fmt.Sprintf("%d", result.Proposal.Alternatives),
				"reflection_nodes":    fmt.Sprintf("%d", len(result.Proposal.Delta.AddNodes)),
				"degraded":            "false",
			}
			if result.Degraded {
				stopReason = "host-method-graph-fallback-after-format-failure"
				signals["degraded"] = "true"
				signals["degradation_reason"] = result.DegradationReason
			}
			return graph.NodeReceipt{
				NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: stopReason,
				Artifacts: []string{"method-graph-proposal.json"},
				Signals:   signals,
			}, nil
		}, recordPreparationReceipt, persistPreparationState, runJournal)
		if graphErr != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "method-graph", graphErr.Error(), false)
		}
		if methodGraphResult == nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "method-graph", "method-graph-result-missing", false)
		}
		if _, err := store.WriteJSON("method-graph-proposal.json", methodGraphResult); err != nil {
			return err
		}
		if graph.AtLeast(methodGraphResult.Proposal.Assurance, assurance) && methodGraphResult.Proposal.Assurance != assurance {
			assurance = methodGraphResult.Proposal.Assurance
			assuranceResolution = "model-raised-assurance"
			assuranceAssessment.Signals = append(assuranceAssessment.Signals, "model-raised-assurance:"+string(assurance))
		}
		// A requested dynamic reflection node is evidence that the task needs
		// the A3 reflection lane. This is a host-side escalation, never a model
		// downgrade or a shortcut around the fixed verifier/critic gates.
		if len(methodGraphResult.Proposal.Delta.AddNodes) > 0 && !graph.AtLeast(assurance, graph.AssuranceA3) {
			assurance = graph.AssuranceA3
			assuranceResolution = "model-requested-reflection"
			assuranceAssessment.Signals = append(assuranceAssessment.Signals, "model-requested-reflection")
		}
		requestGraph, graphErr = graph.ApplyMethodProposal(requestGraph, methodGraphResult.Proposal, "method-graph", "reflection")
		if graphErr != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "method-graph", graphErr.Error(), false)
		}
		if _, err := store.WriteJSON("graph-template.json", requestGraph.Template); err != nil {
			return err
		}
		if err := persistPreparationState(requestGraph); err != nil {
			return err
		}
	} else {
		_, _ = store.WriteJSON("method-graph-skipped.json", struct {
			Assurance graph.AssuranceLevel `json:"assurance"`
			Reason    string               `json:"reason"`
		}{Assurance: assurance, Reason: "assurance-below-a2"})
		requestGraph, graphErr = advancePreparedGraphNodePersisted(ctx, requestGraph, "method-graph", graph.Skipped, "assurance-below-a2", recordPreparationReceipt, persistPreparationState, runJournal, "method-graph-skipped.json")
		if graphErr != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "method-graph", graphErr.Error(), false)
		}
	}
	assuranceAssessment.Resolution = assuranceResolution
	if _, err := store.WriteJSON("task-assurance-assessment.json", assuranceAssessment); err != nil {
		return err
	}
	if _, err := store.WriteJSON("assurance-level.json", struct {
		Level      graph.AssuranceLevel `json:"level"`
		Requested  graph.AssuranceLevel `json:"requested,omitempty"`
		UserMode   string               `json:"user_mode,omitempty"`
		Resolution string               `json:"resolution"`
	}{Level: assurance, Requested: userAssurance.Requested, UserMode: userAssurance.Mode, Resolution: assuranceResolution}); err != nil {
		return err
	}
	// A concrete external-capability gap is itself a bounded research event.
	// The Host still decides whether a candidate can be materialized, but the
	// model must not request a task-local reference and then silently skip the
	// only isolated Research lane that could evaluate it.
	requiresReflection := requiresReflectionLane(assurance, methodGraphResult)
	if requiresReflection {
		requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "reflection", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
			switch node.ID {
			case "method-alternatives":
				if methodGraphResult == nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: "method-graph-result-missing"}, errors.New("method graph result is missing")
				}
				if _, writeErr := store.WriteJSON("method-alternatives.json", struct {
					Reason       string   `json:"reason"`
					Alternatives []string `json:"alternatives"`
				}{Reason: methodGraphResult.Proposal.Delta.Reason, Alternatives: methodGraphResult.Rationale}); writeErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
				}
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: "alternatives-recorded-as-advisory", Artifacts: []string{"method-alternatives.json"}}, nil
			case "method-meta-check":
				if methodGraphResult == nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: "method-graph-result-missing"}, errors.New("method graph result is missing")
				}
				if _, checkErr := methodGraphResult.Proposal.Vector.ResolveAssurance(methodGraphResult.Proposal.Assurance); checkErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: checkErr.Error()}, checkErr
				}
				if _, writeErr := store.WriteJSON("method-graph-meta-check.json", struct {
					FrozenTaskHash string `json:"frozen_task_hash"`
					TemplateHash   string `json:"template_hash"`
					Result         string `json:"result"`
				}{FrozenTaskHash: requestGraph.FrozenTaskHash, TemplateHash: requestGraph.TemplateHash, Result: "proposal-remained-within-reflection-lane"}); writeErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
				}
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: "method-proposal-governance-checked", Artifacts: []string{"method-graph-meta-check.json"}}, nil
			case "method-capability-research":
				if methodGraphResult == nil || strings.TrimSpace(methodGraphResult.CapabilityNeed) == "" {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: "capability-need-missing"}, errors.New("capability research request is missing")
				}
				taskHash, hashErr := capabilityTask.Hash()
				if hashErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: hashErr.Error()}, hashErr
				}
				leaseRequest, requestErr := graph.NewCapabilityLeaseRequest(
					taskHash,
					capabilityTask.RevisionHash,
					methodGraphResult.CapabilityNeed,
					capabilityTask.WritePaths,
					[]string{"method-graph-proposal"},
				)
				if requestErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: requestErr.Error()}, requestErr
				}
				leaseResolution, resolutionErr := c.resolveTaskCapabilityLease(ctx, store, leaseRequest)
				if resolutionErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: resolutionErr.Error()}, resolutionErr
				}
				taskCapabilityLease = leaseResolution.Lease
				taskCapabilityResolution = &leaseResolution
				if _, writeErr := store.WriteJSON("capability-need.json", struct {
					Need string `json:"need"`
					Mode string `json:"mode"`
				}{Need: methodGraphResult.CapabilityNeed, Mode: "host-managed-task-lease-preflight"}); writeErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
				}
				if _, writeErr := store.WriteJSON("capability-lease-request.json", leaseRequest); writeErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
				}
				if _, writeErr := store.WriteJSON("capability-lease-resolution.json", leaseResolution); writeErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
				}
				artifacts := []string{"capability-need.json", "capability-lease-request.json", "capability-lease-resolution.json"}
				if leaseResolution.Lease != nil {
					if _, writeErr := store.WriteJSON("capability-lease.json", leaseResolution.Lease); writeErr != nil {
						return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
					}
					artifacts = append(artifacts, "capability-lease.json")
				}
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: "capability-lease-" + leaseResolution.Status, Artifacts: artifacts}, nil
			}
			researchSignals := researchSignals(req.RawInput)
			reflectionRequest := req.RawInput
			if methodGraphResult != nil && strings.TrimSpace(methodGraphResult.CapabilityNeed) != "" {
				researchSignals.UnfamiliarApproach = true
				reflectionRequest += "\n\nL2 advisory capability research need (read-only; not authorization to install or enable): " + methodGraphResult.CapabilityNeed
			}
			if reference, available, referenceErr := activeTaskCapabilityReference(taskCapabilityResolution); referenceErr != nil {
				if taskCapabilityResolution != nil {
					taskCapabilityResolution.Status = "active-reference-invalidated"
					taskCapabilityResolution.Reason = referenceErr.Error()
					if taskCapabilityResolution.Lease != nil {
						if revoked, revokeErr := taskCapabilityResolution.Lease.Expire(graph.CapabilityLeaseRevoked); revokeErr == nil {
							taskCapabilityResolution.Lease = &revoked
							taskCapabilityLease = &revoked
						}
					}
				}
				_, _ = store.WriteJSON("capability-reference-error.json", struct {
					Error string `json:"error"`
				}{Error: referenceErr.Error()})
			} else if available {
				reflectionRequest += reference.promptBlock()
				if _, writeErr := store.WriteJSON("capability-reference.json", struct {
					CandidateID string `json:"candidate_id"`
					Repository  string `json:"repository"`
					Commit      string `json:"commit"`
					SHA256      string `json:"sha256"`
					Truncated   bool   `json:"truncated"`
					Use         string `json:"use"`
				}{
					CandidateID: reference.CandidateID, Repository: reference.Repository, Commit: reference.Commit,
					SHA256: reference.SHA256, Truncated: reference.Truncated,
					Use: "isolated-reflection-reference-only",
				}); writeErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
				}
			}
			researchTrigger := reflection.AssessResearch(researchSignals)
			reflector := &adapter.ReasonixReflector{Options: adapter.ReasonixOptions{
				Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "pre-reflector"),
				Budget: budget, Factory: c.Factory,
				// Complex-task Critic work is governed by L1's graph decisions and
				// task-level budget/loop limits. Give one such bounded analysis the
				// same bounded reflection ceiling as the other complex reasoning roles instead of treating it
				// like a terse read-only lookup.
				ModelCallTimeout: complexReflectionModelCallTimeout,
			}}
			result, reflectErr := reflector.PreReflect(ctx, reflectionRequest, root, evidencePaths, researchTrigger)
			if result.Transcript != "" {
				_, _ = store.Write("pre-reflection-transcript.jsonl", []byte(result.Transcript))
			}
			if reflectErr != nil {
				_, _ = store.WriteJSON("pre-reflection-error.json", struct {
					Error string `json:"error"`
				}{Error: reflectErr.Error()})
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: reflectionFailureReason(researchTrigger, reflectErr)}, reflectErr
			}
			if _, writeErr := store.WriteJSON("pre-reflection.json", result.Report); writeErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
			}
			if _, writeErr := store.WriteJSON("research-trigger.json", researchTrigger); writeErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
			}
			preReflection = &result
			c.emitReflectionNotice(result.Report)
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: "pre-reflection-recorded", Artifacts: []string{"pre-reflection.json", "research-trigger.json"}}, nil
		}, recordPreparationReceipt, persistPreparationState, runJournal)
	} else {
		_, _ = store.WriteJSON("reflection-skipped.json", struct {
			Assurance graph.AssuranceLevel `json:"assurance"`
			Reason    string               `json:"reason"`
		}{Assurance: assurance, Reason: "assurance-below-a3"})
		requestGraph, graphErr = advancePreparedGraphNodePersisted(ctx, requestGraph, "reflection", graph.Skipped, "assurance-below-a3", recordPreparationReceipt, persistPreparationState, runJournal, "reflection-skipped.json")
	}
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "reflection", graphErr.Error(), false)
	}
	// A bootstrap experiment has no pre-existing tests by design. Its exact
	// test create paths are trusted verifier targets just like existing test
	// files, while non-test creation paths remain unavailable to the verifier.
	verifierTestPaths := append(trustedVerifierTestPaths(discovery.Trusted.ReadPaths), trustedVerifierTestPaths(discovery.Trusted.CreatePaths)...)
	for _, path := range append(append([]string{}, proposal.WritePaths...), proposal.CreatePaths...) {
		verifierTestPaths = append(verifierTestPaths, repositoryIndex.AdjacentTests[filepath.ToSlash(path)]...)
	}
	verifierTestPaths = contract.NormalizeStrings(verifierTestPaths)
	if len(verifierTestPaths) == 0 {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "verifier", "verification-unavailable:no-trusted-test-path", false)
	}
	verifierAgent := &adapter.ReasonixVerifier{Options: adapter.ReasonixOptions{
		Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "verifier"),
		Budget: budget, Factory: c.Factory,
		// A Verifier must produce a structured, mechanically applicable patch;
		// allow a little more than the short read-only roles, but keep it bounded.
		ModelCallTimeout: verifierModelCallTimeout(assurance),
	}}
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "baseline", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		if resetErr := workspace.Reset(); resetErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: resetErr.Error()}, resetErr
		}
		baseline, runErr := aipruntime.RunCommands(ctx, workspace.Root, discovery.Commands)
		if runErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: runErr.Error()}, runErr
		}
		if _, writeErr := store.WriteJSON("graph-acceptance-baseline.json", baseline); writeErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			StopReason: "acceptance-baseline-recorded", Artifacts: []string{"graph-acceptance-baseline.json"},
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "graph.baseline", graphErr.Error(), false)
	}
	var preparedAcceptance aipruntime.AcceptancePreparationResult
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "verifier", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		var prepareErr error
		preparedAcceptance, prepareErr = aipruntime.PrepareAcceptance(ctx, aipruntime.AcceptancePreparationRequest{
			Intent: draft, Scope: proposal, Workspace: workspace, Commands: discovery.Commands,
			Verifier: verifierAgent, AllowedTestPaths: verifierTestPaths,
			RequireObservation: len(observationStarts) > 0,
			ArtifactsDir:       filepath.Join(store.Dir, "evidence", "verifier"),
			ObservationStarts:  observationStarts, Observers: observers,
		})
		if prepareErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: prepareErr.Error()}, prepareErr
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			StopReason: "acceptance-plan-and-public-failure-test-frozen",
			Artifacts:  []string{"evidence/verifier/acceptance-preparation.json"},
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "verifier", graphErr.Error(), false)
	}
	acceptance.BehaviorCases = append([]contract.BehaviorCase(nil), preparedAcceptance.Plan.Cases...)
	acceptance.InteractionCases = append([]contract.InteractionCase(nil), preparedAcceptance.Plan.InteractionCases...)
	acceptance.ObservationPlans = append([]contract.ObservationPlan(nil), preparedAcceptance.Plan.ObservationPlans...)
	acceptance.PublicTestSHA256 = preparedAcceptance.Plan.PublicTestPatchSHA256
	acceptance = contract.NormalizeAcceptanceBundle(acceptance)
	hiddenOverlay := aipruntime.FrozenHiddenOverlay{}
	acceptanceCriticDeferred := false
	requiresAcceptanceReview, acceptanceReviewRoute := requiresAcceptanceCritic(assurance, preparedAcceptance.Plan)
	if requiresAcceptanceReview {
		criticAgent := &adapter.ReasonixCritic{Options: adapter.ReasonixOptions{
			Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "critic"),
			Budget: budget, Factory: c.Factory,
			// Acceptance Critic has the same bounded analytical responsibility as
			// the other complex-task reflection roles. L1 and the Host still own
			// graph, budget, and no-progress stopping; the role itself must not be
			// cut off by the short read-only lookup timeout.
			ModelCallTimeout: complexReflectionModelCallTimeout,
		}}
		var criticPreparation aipruntime.HiddenOverlayPreparationResult
		criticPrepared := false
		requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "acceptance-critic", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
			var criticErr error
			criticPreparation, criticErr = aipruntime.PrepareHiddenOverlay(ctx, aipruntime.HiddenOverlayPreparationRequest{
				Intent: draft, Scope: proposal, Acceptance: acceptance, Plan: preparedAcceptance.Plan,
				Workspace: workspace, PublicPatch: preparedAcceptance.PublicPatch,
				AllowedTestPaths: verifierTestPaths, Critic: criticAgent,
				ArtifactsDir:      filepath.Join(store.Dir, "evidence", "critic"),
				ObservationStarts: observationStarts, Observers: observers,
			})
			if criticErr != nil {
				if mayDeferAcceptanceCritic(assurance, criticErr) {
					acceptanceCriticDeferred = true
					// SessionStore deliberately accepts only a basename. The critic's
					// nested evidence directory is for critic-owned artifacts, while
					// this GraphRunner deferral receipt belongs at the session root.
					artifact := acceptanceCriticDeferredArtifact
					if _, writeErr := store.WriteJSON(artifact, struct {
						Assurance graph.AssuranceLevel `json:"assurance"`
						Reason    string               `json:"reason"`
						NextGate  string               `json:"next_gate"`
					}{
						Assurance: assurance,
						Reason:    criticErr.Error(),
						NextGate:  "harness-and-l2-outcome-critic",
					}); writeErr != nil {
						return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
					}
					return graph.NodeReceipt{
						NodeID: node.ID, Role: node.Role, Status: graph.Skipped,
						StopReason: "acceptance-critic-deferred:model-call-timeout",
						Artifacts:  []string{artifact},
					}, nil
				}
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: criticErr.Error()}, criticErr
			}
			criticPrepared = true
			return graph.NodeReceipt{
				NodeID: node.ID, Role: node.Role, Status: graph.Passed,
				StopReason: "hidden-counterexample-frozen", Artifacts: []string{"evidence/critic/hidden-overlay.json"},
				Signals: map[string]string{"route": acceptanceReviewRoute},
			}, nil
		}, recordPreparationReceipt, persistPreparationState, runJournal)
		if graphErr != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "critic", graphErr.Error(), false)
		}
		hiddenOverlay = applyAcceptanceCriticPreparation(&preparedAcceptance, criticPreparation, criticPrepared)
		acceptance.HiddenOverlaySHA256 = hiddenOverlay.SHA256
		acceptance = contract.NormalizeAcceptanceBundle(acceptance)
	} else {
		requestGraph, graphErr = advancePreparedGraphNodePersisted(ctx, requestGraph, "acceptance-critic", graph.Skipped, acceptanceReviewRoute, recordPreparationReceipt, persistPreparationState, runJournal)
		if graphErr != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "graph.critic", graphErr.Error(), false)
		}
	}
	// Compile the host-owned graph only after the task, scope and acceptance are
	// frozen. This becomes the authority for the execution projection; the
	// worker still receives only its role-specific task view.
	frozenTask, _, graphErr := buildGraphArtifacts(draft, acceptance, proposal, requiresReflection)
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "graph-compile", graphErr.Error(), false)
	}
	// The fixed shell must remain intact, but L2 may already have inserted
	// audited reflection nodes through graph.ApplyMethodProposal. That is an
	// intentional pre-acceptance template revision, not a task change.
	graphTemplate := requestGraph.Template
	graphInstance, graphErr := graph.FreezeAcceptance(requestGraph, frozenTask)
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "graph-compile", graphErr.Error(), false)
	}
	graphInstance, graphErr = advancePreparedGraphNodePersisted(ctx, graphInstance, "freeze-acceptance", graph.Passed, "scope-and-acceptance-frozen", recordPreparationReceipt, persistPreparationState, runJournal, "frozen-task.json", "acceptance-plan.json")
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "graph.freeze-acceptance", graphErr.Error(), false)
	}
	if _, err := store.WriteJSON("frozen-task.json", frozenTask); err != nil {
		return err
	}
	if _, err := store.WriteJSON("graph-template.json", graphTemplate); err != nil {
		return err
	}
	if _, err := store.WriteJSON("graph-instance.json", graphInstance); err != nil {
		return err
	}
	var experienceContext experience.ContextProjection
	var experienceReview experience.MemoryReview
	var historicalSuggestions []graph.HistoricalExperienceSuggestion
	var historicalAuditSuggestions []graph.HistoricalExperienceSuggestion
	var historyConfirmation historicalExperienceConfirmation
	var historyConfirmationRequired bool
	historyRequest, historyRequested := historicalExperienceRequestFromUser(originalRawInput, frozenTask)
	// Archived experience remains durable evidence, but it is not a default
	// source of instructions. AIP only reconstructs it when the current
	// top-level user message explicitly asks for prior experience.
	graphInstance, graphErr = executePreparationGraphNodePersisted(ctx, graphInstance, "memory-recall", func(_ context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		if !historyRequested {
			artifact, writeErr := store.WriteJSON("memory-access-policy.json", struct {
				CurrentRun   graph.MemoryAccessPolicy `json:"current_run"`
				ProjectFacts graph.MemoryAccessPolicy `json:"project_facts"`
				History      graph.MemoryAccessPolicy `json:"historical_experience"`
				Private      graph.MemoryAccessPolicy `json:"private_context"`
			}{
				CurrentRun: graph.MemoryAutomatic, ProjectFacts: graph.MemoryAutomatic,
				History: graph.MemoryExplicitRequestOnly, Private: graph.MemoryNever,
			})
			if writeErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
			}
			return graph.NodeReceipt{
				NodeID: node.ID, Role: node.Role, Status: graph.Skipped,
				StopReason: "historical-experience-requires-explicit-user-request", Artifacts: []string{filepath.Base(artifact)},
				Signals: map[string]string{"memory_candidates": "0", "memory_context_records": "0", "history_policy": string(graph.MemoryExplicitRequestOnly)},
			}, nil
		}
		review, projection, suggestions, recallErr := reconstructRequestedExperience(store, frozenTask, inspection.Snapshot.SHA256, historyRequest)
		if recallErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: recallErr.Error()}, recallErr
		}
		experienceReview = review
		experienceContext = projection
		historicalSuggestions = reusableHistoricalSuggestions(suggestions)
		historicalAuditSuggestions = append([]graph.HistoricalExperienceSuggestion(nil), suggestions...)
		if historyRequest.Mode == graph.HistoricalSuggest && len(suggestions) > 0 {
			if !req.Interactive || req.Ask == nil {
				historyConfirmationRequired = true
				historyConfirmation = historicalExperienceConfirmation{
					RequestID: historyRequest.ID, TaskHash: historyRequest.TaskHash, RevisionHash: historyRequest.RevisionHash,
					CandidateCount: len(suggestions), Decision: "awaiting-user-confirmation",
				}
			} else {
				confirmation, confirmationErr := confirmHistoricalExperienceUse(ctx, req.Ask, historyRequest, suggestions)
				if confirmationErr != nil {
					historyConfirmationRequired = true
					historyConfirmation = historicalExperienceConfirmation{
						RequestID: historyRequest.ID, TaskHash: historyRequest.TaskHash, RevisionHash: historyRequest.RevisionHash,
						CandidateCount: len(suggestions), Decision: "confirmation-unanswered",
					}
				} else {
					historyConfirmation = confirmation
					if confirmation.ReuseConfirmed {
						reuseRequest := historyRequest
						reuseRequest.ID = historyRequest.ID + "-confirmed-reuse"
						reuseRequest.Mode = graph.HistoricalReuse
						review, projection, suggestions, reuseErr := reconstructRequestedExperience(store, frozenTask, inspection.Snapshot.SHA256, reuseRequest)
						if reuseErr != nil {
							return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: reuseErr.Error()}, reuseErr
						}
						for index := range suggestions {
							suggestions[index].EvidenceIDs = append(suggestions[index].EvidenceIDs, "historical-experience-confirmation")
						}
						experienceReview = review
						experienceContext = projection
						historicalSuggestions = reusableHistoricalSuggestions(suggestions)
						historicalAuditSuggestions = append([]graph.HistoricalExperienceSuggestion(nil), suggestions...)
					} else {
						// The user saw the L1 suggestion and declined it. Keep the audit
						// artifacts, but do not leave a residual historical prompt item.
						experienceContext = experience.ContextProjection{Version: experience.Version}
						historicalSuggestions = nil
					}
				}
			}
		}
		if _, writeErr := store.WriteJSON("historical-experience-request.json", historyRequest); writeErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
		}
		if historyConfirmation.Decision != "" {
			if _, writeErr := store.WriteJSON("historical-experience-confirmation.json", historyConfirmation); writeErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
			}
		}
		if _, writeErr := store.WriteJSON("historical-experience-suggestions.json", historicalAuditSuggestions); writeErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
		}
		if _, writeErr := store.WriteJSON("memory-review.json", experienceReview); writeErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
		}
		if _, writeErr := store.WriteJSON("memory-context.json", experienceContext); writeErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
		}
		artifacts := []string{"historical-experience-request.json", "historical-experience-suggestions.json", "memory-review.json", "memory-context.json"}
		if historyConfirmation.Decision != "" {
			artifacts = append(artifacts, "historical-experience-confirmation.json")
		}
		if historyConfirmationRequired {
			return graph.NodeReceipt{
				NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: "historical-experience-awaiting-user-confirmation",
				Artifacts: artifacts,
				Signals:   map[string]string{"memory_candidates": fmt.Sprintf("%d", len(experienceReview.Candidates)), "memory_context_records": "0", "history_mode": string(historyRequest.Mode), "history_confirmation": "required"},
			}, nil
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: "explicit-historical-experience-reconstructed",
			Artifacts: artifacts,
			Signals: map[string]string{
				"memory_candidates": fmt.Sprintf("%d", len(experienceReview.Candidates)), "memory_context_records": fmt.Sprintf("%d", len(experienceContext.Records)),
				"history_mode": string(historyRequest.Mode), "history_suggestions": fmt.Sprintf("%d", len(historicalAuditSuggestions)), "history_confirmation": firstNonEmpty(historyConfirmation.Decision, "not-required"),
			},
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "memory-recall", graphErr.Error(), false)
	}
	if historyConfirmationRequired {
		return c.stop(store, budget, contract.StateNeedsInput, "history-confirmation", "historical-experience-awaiting-user-confirmation", true)
	}
	evidenceGraph := graph.NewEvidenceGraph()
	_ = evidenceGraph.Add(graph.Evidence{ID: "frozen-task", Kind: graph.EvidenceFact, Summary: frozenTask.Goal, Source: "aip-harness", Accepted: true})
	_ = evidenceGraph.Add(graph.Evidence{ID: "graph-compiled", Kind: graph.EvidenceArtifact, Summary: "host-owned execution graph compiled", Source: "aip-harness", Related: []string{"frozen-task"}, Accepted: true})
	for i, receipt := range preparationReceipts {
		receiptHash, _ := graph.HashJSON(receipt)
		_ = evidenceGraph.Add(graph.Evidence{
			ID: fmt.Sprintf("node-preparation-%02d-%s", i+1, receipt.NodeID), Kind: graph.EvidenceArtifact,
			Summary: receipt.NodeID + " completed as " + string(receipt.Status), Source: "graph-runner",
			Related: []string{"graph-compiled"}, Accepted: receipt.Status == graph.Passed || receipt.Status == graph.Skipped,
			Metadata: map[string]string{"receipt_sha256": receiptHash, "stop_reason": receipt.StopReason},
		})
	}
	if err := evidenceGraph.WriteJSONL(filepath.Join(store.Dir, "evidence", "graph.jsonl")); err != nil {
		return err
	}
	if err := evidenceGraph.WriteProjections(filepath.Join(store.Dir, "evidence", "graph")); err != nil {
		return err
	}

	var checkerAgent aipruntime.CheckPort = c.Checker
	if checkerAgent == nil {
		checkerAgent = &adapter.ReasonixChecker{Options: adapter.ReasonixOptions{
			Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "checker"),
			Budget: budget, Factory: c.Factory, ModelCallTimeout: checkerModelCallTimeout(assurance),
		}}
	}
	workerScope := builderScopeWithReadOnlyPublicTests(proposal, preparedAcceptance.PublicTestPaths)
	executionScope, err := scopeWithPublicTests(workerScope, workspace.SourceRoot, preparedAcceptance.PublicTestPaths)
	if err != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "verifier", err.Error(), false)
	}
	var canonical semantic.CompileResult
	var program contract.Program
	var projection aipruntime.ProjectionManifest
	var taskView aipruntime.WorkerTaskView
	var programPath string
	graphInstance, graphErr = executePreparationGraphNodePersisted(ctx, graphInstance, "plan", func(_ context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		var compileErr error
		canonical, program, projection, compileErr = compileCanonicalExecution(draft, acceptance, workerScope)
		if compileErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: compileErr.Error()}, compileErr
		}
		taskView, compileErr = aipruntime.NewWorkerTaskView(canonical, preparedAcceptance.Plan, workerScope)
		if compileErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: compileErr.Error()}, compileErr
		}
		programPath, compileErr = store.WriteJSON("canonical-program.json", canonical.Program)
		if compileErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: compileErr.Error()}, compileErr
		}
		_, _ = store.WriteJSON("execution-projection.json", program)
		_, _ = store.WriteJSON("worker-task-view.json", taskView)
		_, _ = store.WriteJSON("acceptance-bundle.json", acceptance)
		_, _ = store.WriteJSON("acceptance-plan.json", preparedAcceptance.Plan)
		_, _ = store.WriteJSON("program-compile-manifest.json", canonical)
		_, _ = store.WriteJSON("execution-projection-manifest.json", projection)
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			StopReason: "execution-projection-compiled", Artifacts: []string{"canonical-program.json", "worker-task-view.json"},
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "graph.plan", graphErr.Error(), false)
	}
	responsibilities, responsibilityErr := buildResponsibilityContexts(frozenTask, c.profileForIntent(draft), requiresReflection)
	if responsibilityErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "responsibility-context", responsibilityErr.Error(), false)
	}
	if _, responsibilityErr := store.WriteJSON("responsibility-contexts.json", responsibilities); responsibilityErr != nil {
		return responsibilityErr
	}
	preferences, preferenceErr := feedbackStore.EffectivePreferences()
	if preferenceErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "feedback-memory", preferenceErr.Error(), false)
	}
	arbitration, arbitrationErr := arbitrateResponsibilitiesWithHistory(frozenTask, taskVector, assurance, methodGraphResult, experienceReview, historicalSuggestions, taskCapabilityResolution, preferences...)
	if arbitrationErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "context-arbitration", arbitrationErr.Error(), false)
	}
	if preferenceUseErr := recordPreferenceContextUse(feedbackStore, store.Status.SessionID, arbitration); preferenceUseErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "preference-use", preferenceUseErr.Error(), false)
	}
	if _, arbitrationErr = store.WriteJSON("context-l1.json", arbitration.L1); arbitrationErr != nil {
		return arbitrationErr
	}
	if _, arbitrationErr = store.WriteJSON("context-l2.json", arbitration.L2); arbitrationErr != nil {
		return arbitrationErr
	}
	if _, arbitrationErr = store.WriteJSON("context-l3.json", arbitration.L3); arbitrationErr != nil {
		return arbitrationErr
	}
	if _, arbitrationErr = store.WriteJSON("context-arbitration-l1.json", arbitration.L1Receipt); arbitrationErr != nil {
		return arbitrationErr
	}
	if _, arbitrationErr = store.WriteJSON("context-arbitration-l2.json", arbitration.L2Receipt); arbitrationErr != nil {
		return arbitrationErr
	}
	if _, arbitrationErr = store.WriteJSON("context-arbitration-l3.json", arbitration.L3Receipt); arbitrationErr != nil {
		return arbitrationErr
	}
	// A collaboration burst is a short-lived, Host-owned coordination record.
	// It binds dynamic responsibility activation to this frozen graph without
	// copying any role transcript into another role's context.
	collaborationBurst, burstErr := buildTaskCollaborationBurst(graphInstance, frozenTask, assurance, userAssurance.Explicit, methodGraphResult)
	if burstErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "collaboration-burst", burstErr.Error(), false)
	}
	burstPacketsByRole, burstContextByRole, burstErr := burstPackets(collaborationBurst, frozenTask, burstContextHashes{L1: arbitration.L1.Hash, L2: arbitration.L2.Hash, L3: arbitration.L3.Hash})
	if burstErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "collaboration-burst", burstErr.Error(), false)
	}
	burstRegistry := newBurstAuditRegistry(
		graphInstance,
		frozenTask,
		assurance,
		collaborationBurst,
		c.Model,
		burstContextHashes{L1: arbitration.L1.Hash, L2: arbitration.L2.Hash, L3: arbitration.L3.Hash},
		burstContextByRole,
	)
	if _, burstErr = store.WriteJSON("collaboration-burst.json", collaborationBurst); burstErr != nil {
		return burstErr
	}
	if _, burstErr = store.WriteJSON("burst-packets.json", burstPacketsByRole); burstErr != nil {
		return burstErr
	}
	burstReceiptSequence := 0
	burstCreatedSequence := 0
	var burstReceiptMu sync.Mutex
	recordBurstReceipt := func(nodeID string, receipt graph.NodeReceipt, sessionID string, attempt int, checkerFailure bool) error {
		burstReceiptMu.Lock()
		defer burstReceiptMu.Unlock()
		entry, recorded, created, packets, recordErr := burstRegistry.Record(nodeID, receipt, sessionID, attempt, checkerFailure)
		if recordErr != nil {
			return recordErr
		}
		if created != nil {
			burstCreatedSequence++
			burstName := fmt.Sprintf("collaboration-burst-%02d-%s.json", burstCreatedSequence, created.Event.Reason)
			packetName := fmt.Sprintf("burst-packets-%02d-%s.json", burstCreatedSequence, created.Event.Reason)
			if _, err := store.WriteJSON(burstName, created); err != nil {
				return err
			}
			if _, err := store.WriteJSON(packetName, packets); err != nil {
				return err
			}
			if err := store.Record("collaboration-burst.activated", burstName, string(created.Event.Reason)); err != nil {
				return err
			}
			burstHash, hashErr := graph.HashJSON(created)
			if hashErr != nil {
				return hashErr
			}
			if err := evidenceGraph.Add(graph.Evidence{
				ID: fmt.Sprintf("collaboration-burst-%02d", burstCreatedSequence), Kind: graph.EvidenceArtifact,
				Summary: "Host activated an evidence-triggered collaboration burst", Source: "aip-harness",
				Related: []string{"collaboration-burst"}, Accepted: true,
				Metadata: map[string]string{"burst_sha256": burstHash, "activation_reason": string(created.Event.Reason), "expires_after_node": created.ExpiresAfterNode},
			}); err != nil {
				return err
			}
			if err := evidenceGraph.WriteJSONL(filepath.Join(store.Dir, "evidence", "graph.jsonl")); err != nil {
				return err
			}
			if err := evidenceGraph.WriteProjections(filepath.Join(store.Dir, "evidence", "graph")); err != nil {
				return err
			}
		}
		if !recorded {
			return nil
		}
		burstReceiptSequence++
		if _, err := store.WriteJSON(burstReceiptFileName(burstReceiptSequence, entry.Role), entry); err != nil {
			return err
		}
		if _, err := store.WriteJSON("burst-receipts.json", burstRegistry.Receipts()); err != nil {
			return err
		}
		return nil
	}
	for _, receipt := range preparationReceipts {
		if receipt.Status != graph.Passed {
			continue
		}
		sessionID := ""
		switch receipt.NodeID {
		case "method-graph":
			if methodGraphResult != nil {
				sessionID = methodGraphResult.SessionID
			}
		case "reflection":
			if preReflection != nil {
				sessionID = preReflection.SessionID
			}
		case "verifier":
			sessionID = adapter.SessionDir(store.Dir, "verifier")
		case "acceptance-critic":
			sessionID = adapter.SessionDir(store.Dir, "critic")
		}
		if err := recordBurstReceipt(receipt.NodeID, receipt, sessionID, 0, false); err != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "burst-receipt", err.Error(), false)
		}
	}
	l3DecisionContext, arbitrationErr := contract.CanonicalJSON(arbitration.L3)
	if arbitrationErr != nil {
		return arbitrationErr
	}
	l2DecisionContext, arbitrationErr := contract.CanonicalJSON(arbitration.L2)
	if arbitrationErr != nil {
		return arbitrationErr
	}
	l1DecisionContext, arbitrationErr := contract.CanonicalJSON(arbitration.L1)
	if arbitrationErr != nil {
		return arbitrationErr
	}
	_ = evidenceGraph.Add(graph.Evidence{
		ID: "responsibility-contexts", Kind: graph.EvidenceArtifact,
		Summary: "L1, L2 and L3 task-scoped evidence boundaries recorded", Source: "aip-harness",
		Related: []string{"graph-compiled"}, Accepted: true,
	})
	_ = evidenceGraph.Add(graph.Evidence{
		ID: "context-arbitration", Kind: graph.EvidenceArtifact,
		Summary: "shared AIP memory was assembled into independently hashed L1, L2 and L3 decision contexts", Source: "aip-harness",
		Related: []string{"responsibility-contexts"}, Accepted: true,
		Metadata: map[string]string{"l1_context_hash": arbitration.L1.Hash, "l2_context_hash": arbitration.L2.Hash, "l3_context_hash": arbitration.L3.Hash},
	})
	_ = evidenceGraph.Add(graph.Evidence{
		ID: "collaboration-burst", Kind: graph.EvidenceArtifact,
		Summary: "Host activated an event-scoped collaboration burst with independent role contexts", Source: "aip-harness",
		Related: []string{"context-arbitration"}, Accepted: true,
		Metadata: map[string]string{"burst_id": collaborationBurst.ID, "template_hash": collaborationBurst.TemplateHash, "expires_after_node": collaborationBurst.ExpiresAfterNode},
	})
	_ = evidenceGraph.WriteJSONL(filepath.Join(store.Dir, "evidence", "graph.jsonl"))
	_ = evidenceGraph.WriteProjections(filepath.Join(store.Dir, "evidence", "graph"))
	if len(preparationReceipts) > 0 {
		receipt := preparationReceipts[len(preparationReceipts)-1]
		if receipt.NodeID == "plan" {
			receiptHash, _ := graph.HashJSON(receipt)
			_ = evidenceGraph.Add(graph.Evidence{
				ID: "node-plan", Kind: graph.EvidenceArtifact,
				Summary: "plan completed as " + string(receipt.Status), Source: "graph-runner",
				Related: []string{"graph-compiled"}, Accepted: receipt.Status == graph.Passed,
				Metadata: map[string]string{"receipt_sha256": receiptHash, "stop_reason": receipt.StopReason},
			})
			_ = evidenceGraph.WriteJSONL(filepath.Join(store.Dir, "evidence", "graph.jsonl"))
			_ = evidenceGraph.WriteProjections(filepath.Join(store.Dir, "evidence", "graph"))
		}
	}
	if err := c.transition(store, budget, contract.StateCompiled, "compiled", "program.compiled", filepath.Base(programPath), false); err != nil {
		return err
	}
	if err := c.transition(store, budget, contract.StatePrecheck, "precheck", "precheck.started", "", false); err != nil {
		return err
	}
	if _, err := store.WriteJSON("graph-state.json", graphInstance); err != nil {
		return err
	}
	var researchContext []reflection.ResearchRecord
	if preReflection != nil {
		researchContext = append([]reflection.ResearchRecord(nil), preReflection.Report.Research...)
		if _, writeErr := store.WriteJSON("research-context.json", researchContext); writeErr != nil {
			return writeErr
		}
	}
	executionRequest := aipruntime.ExecutionRequest{
		Brief: brief, Intent: draft, Acceptance: acceptance, AcceptancePlan: &preparedAcceptance.Plan,
		Program: program, TaskView: taskView, Scope: executionScope, AcceptanceScope: proposal, AuthorityScope: workerScope,
		Workspace: workspace, Commands: discovery.Commands, Worker: selectedWorker, Checker: checkerAgent,
		DecisionContext:  string(l3DecisionContext),
		CheckerSessionID: "checker-" + shortID(store.Status.SessionID), Budget: budget, Complexity: complexity.Level,
		FrozenPublicPatch: preparedAcceptance.PublicPatch, FrozenBaseline: preparedAcceptance.FrozenBaseline,
		FrozenTestPaths:   preparedAcceptance.PublicTestPaths,
		HiddenOverlay:     hiddenOverlay,
		ObservationStarts: observationStarts, Observers: observers, ObserveLive: c.ObserveLive,
		ArtifactsDir:             filepath.Join(store.Dir, "evidence"),
		RequireManualDelivery:    assurance == graph.AssuranceA4,
		OutcomeReviewRequired:    assurance == graph.AssuranceA3 || assurance == graph.AssuranceA4,
		AcceptanceCriticDeferred: acceptanceCriticDeferred,
	}
	executionRequest.Experience = experienceContext
	executionRequest.Research = researchContext
	var deliveryForecast *reflection.ModelForecast
	if preReflection != nil {
		deliveryForecast = &preReflection.Report.Forecast
	}
	deliveryContext := buildL1DeliveryContext(frozenTask, workerScope, deliveryForecast)
	coupledRoles := coupledRolePorts{WorkspaceRoot: workspace.Root, L2Context: string(l2DecisionContext), L1Context: string(l1DecisionContext), DeliveryContext: deliveryContext, Interactive: req.Interactive, Ask: req.Ask}
	// Scripted fixtures validate host control flow without pretending a model
	// produced a real role judgment. Real Reasonix runs use fresh sessions of
	// the same configured model for L2 Critic, L1 arbitration, and L1 delivery.
	if strings.TrimSpace(c.SyntheticProvider) == "" {
		options := adapter.ReasonixOptions{Model: c.Model, MaxSteps: c.MaxSteps, Budget: budget, Factory: c.Factory}
		coupledRoles.OutcomeCritic = &adapter.ReasonixOutcomeCritic{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, SessionDir: adapter.SessionDir(store.Dir, "l2-outcome-critic"), ModelCallTimeout: complexReflectionModelCallTimeout}}
		coupledRoles.L2Replanner = &adapter.ReasonixL2Replanner{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, SessionDir: adapter.SessionDir(store.Dir, "l2-replan"), ModelCallTimeout: complexReflectionModelCallTimeout}}
		coupledRoles.OutcomeResearch = &adapter.ReasonixOutcomeResearcher{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, SessionDir: adapter.SessionDir(store.Dir, "outcome-research")}}
		coupledRoles.L1Arbiter = &adapter.ReasonixL1Arbiter{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, SessionDir: adapter.SessionDir(store.Dir, "l1-arbiter"), ModelCallTimeout: l1ArbitrationModelCallTimeout}}
		coupledRoles.L1Delivery = &adapter.ReasonixL1DeliveryReporter{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, SessionDir: adapter.SessionDir(store.Dir, "l1-delivery"), ModelCallTimeout: l1DeliveryModelCallTimeout}, Context: deliveryContext}
	}
	graphExecutor := newGraphExecutionAdapter(executionRequest, coupledRoles)
	defer graphExecutor.Close()
	workerStarted := time.Now().UTC()
	executionReceiptSequence := 0
	var executionReceiptMu sync.Mutex
	var lastExecutionReceipt graph.NodeReceipt
	finalGraph, graphRunErr := (graph.Runner{
		Executor: graphExecutor,
		Journal:  runJournal,
		OnReceipt: func(receipt graph.NodeReceipt) error {
			executionReceiptMu.Lock()
			defer executionReceiptMu.Unlock()
			lastExecutionReceipt = receipt
			executionReceiptSequence++
			path := fmt.Sprintf("graph-receipt-execution-%02d-%s.json", executionReceiptSequence, receipt.NodeID)
			if _, err := store.WriteJSON(path, receipt); err != nil {
				return err
			}
			if _, err := store.WriteJSON("graph-receipt-"+receipt.NodeID+".json", receipt); err != nil {
				return err
			}
			checkerFailure := graphExecutor.publication.CheckerVerdict != "" && graphExecutor.publication.CheckerVerdict != "pass"
			if err := recordBurstReceipt(receipt.NodeID, receipt, graphExecutor.BurstSessionID(receipt.NodeID), graphExecutor.publication.Attempt, checkerFailure); err != nil {
				return err
			}
			if artifact := graphExecutor.CoupledArtifact(receipt.NodeID); artifact != nil {
				if _, err := store.WriteJSON(receipt.NodeID+".json", artifact); err != nil {
					return err
				}
			}
			if err := store.Record("graph.node."+string(receipt.Status), path, receipt.StopReason); err != nil {
				return err
			}
			receiptHash, hashErr := graph.HashJSON(receipt)
			if hashErr != nil {
				return hashErr
			}
			if err := evidenceGraph.Add(graph.Evidence{
				ID: fmt.Sprintf("node-execution-%02d-%s", executionReceiptSequence, receipt.NodeID), Kind: graph.EvidenceArtifact,
				Summary: receipt.NodeID + " completed as " + string(receipt.Status), Source: "graph-runner",
				Related: []string{"graph-compiled"}, Accepted: receipt.Status == graph.Passed,
				Metadata: map[string]string{"receipt_sha256": receiptHash, "stop_reason": receipt.StopReason},
			}); err != nil {
				return err
			}
			if err := evidenceGraph.WriteJSONL(filepath.Join(store.Dir, "evidence", "graph.jsonl")); err != nil {
				return err
			}
			if err := evidenceGraph.WriteProjections(filepath.Join(store.Dir, "evidence", "graph")); err != nil {
				return err
			}
			switch receipt.NodeID {
			case "precheck":
				if err := c.transition(store, budget, contract.StatePrecheck, "precheck", "graph.precheck.completed", receipt.StopReason, false); err != nil {
					return err
				}
			case "builder":
				if err := c.transition(store, budget, contract.StateExecuting, "executing", "graph.builder.completed", receipt.StopReason, false); err != nil {
					return err
				}
			case "harness":
				if err := c.transition(store, budget, contract.StateVerifying, "verifying", "graph.harness.completed", receipt.StopReason, false); err != nil {
					return err
				}
			case "checker":
				if err := c.transition(store, budget, contract.StatePostcheck, "postcheck", "graph.checker.completed", receipt.StopReason, false); err != nil {
					return err
				}
			}
			return nil
		},
		OnState: func(state graph.GraphInstance) error {
			_, err := store.WriteJSON("graph-state.json", state)
			return err
		},
	}).Run(ctx, graphInstance)
	if graphRunErr != nil {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		graphExecutor.stopAndCapture(stopCtx)
		stopCancel()
	}
	result := graphExecutor.result
	result = finalizeGraphFailure(executionRequest, result, finalGraph, lastExecutionReceipt, graphRunErr)
	writeTerminalDelivery := func() {
		report := buildTerminalL1DeliveryReport(deliveryContext, result, graphExecutor.publication, finalGraph, lastExecutionReceipt, graphRunErr)
		graphExecutor.delivery = report
		if _, writeErr := store.WriteJSON("l1-terminal-delivery-report.json", report); writeErr != nil {
			_ = store.Record("l1.delivery.terminal.failed", "", writeErr.Error())
		} else {
			_ = store.Record("l1.delivery.terminal", "l1-terminal-delivery-report.json", result.StopReason)
		}
		if reportHash, hashErr := graph.HashJSON(report); hashErr == nil {
			_ = evidenceGraph.Add(graph.Evidence{
				ID: "l1-terminal-delivery", Kind: graph.EvidenceArtifact,
				Summary: "terminal L1 delivery report", Source: "aip-l1-host",
				Related: []string{"graph-compiled"}, Accepted: false,
				Metadata: map[string]string{"report_sha256": reportHash, "stop_reason": result.StopReason},
			})
			_ = evidenceGraph.WriteJSONL(filepath.Join(store.Dir, "evidence", "graph.jsonl"))
			_ = evidenceGraph.WriteProjections(filepath.Join(store.Dir, "evidence", "graph"))
		}
		c.emitL1DeliveryReport(report)
	}
	resultPath, err := persistExecutionArtifacts(store, executionRequest, result)
	if err != nil {
		return err
	}
	workerManifest := buildWorkerRunManifest(store.Status.SessionID, selectedWorker, taskView, result, budget.Status(), c.SyntheticProvider, workerStarted, time.Now().UTC())
	_, _ = store.WriteJSON("worker-run-manifest.json", workerManifest)
	if graphRunErr != nil {
		writeTerminalDelivery()
		_ = store.UpdateBudget(budget.Status())
		_ = store.UpdateResult(result.CurrentNode, result.StopReason, canonical.SemanticSHA256, result.FinalSHA256, 0)
		persistRunExperience(store, frozenTask, inspection.Snapshot.SHA256, evidenceGraph.List(), experienceContext, result)
		c.recordCapability(store, result, canonical.SemanticSHA256, "repository-change", proposal, complexity, deliveryOutcome{})
		stopErr := c.stop(store, budget, contract.StateNeedsHumanReview, result.CurrentNode, result.StopReason, false)
		_ = c.writeRunSnapshot(store, budget, contract.DeliveryKeep)
		return stopErr
	}
	capabilityKey := "repository-change"
	if preReflection != nil {
		postReflector := &adapter.ReasonixReflector{Options: adapter.ReasonixOptions{
			Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "post-reflector"),
			Budget: budget, Factory: c.Factory, ModelCallTimeout: complexReflectionModelCallTimeout,
		}}
		postReflection, postReflectErr := postReflector.PostReflect(ctx, workspace.Root, canonical.Program, result.Receipt, "pre-reflection.json")
		if postReflection.Transcript != "" {
			_, _ = store.Write("post-reflection-transcript.jsonl", []byte(postReflection.Transcript))
		}
		if postReflectErr != nil {
			_, _ = store.WriteJSON("post-reflection-error.json", struct {
				Error string `json:"error"`
			}{Error: postReflectErr.Error()})
			disposition := decidePostReflectionFailure(result.State, postReflectErr)
			result.State = disposition.State
			_, _ = store.WriteJSON("post-reflection-advisory.json", disposition)
		} else if _, err := store.WriteJSON("post-reflection.json", postReflection.Report); err != nil {
			return err
		} else {
			c.emitReflectionNotice(postReflection.Report)
		}
		capabilityKey = strings.TrimSpace(preReflection.Report.Forecast.CapabilityKey)
		if capabilityKey == "" {
			capabilityKey = "repository-change"
		}
		prediction := forecast.IntervalPrediction{
			CapabilityKey: capabilityKey, Model: preReflection.Report.Forecast.Model,
			Low: preReflection.Report.Forecast.Low, High: preReflection.Report.Forecast.High,
			Basis: preReflection.Report.Forecast.Basis, Assumptions: preReflection.Report.Forecast.Assumptions,
			RecordedBeforeRun: preReflection.Report.Forecast.RecordedBeforeRun,
		}
		if comparison, comparisonErr := forecast.CompareInterval(prediction, result.Receipt.HarnessVerified); comparisonErr == nil {
			_, _ = store.WriteJSON("forecast-outcome.json", comparison)
		} else {
			_, _ = store.WriteJSON("forecast-outcome-error.json", struct {
				Error string `json:"error"`
			}{Error: comparisonErr.Error()})
		}
	} else {
		_, _ = store.WriteJSON("post-reflection-advisory.json", postReflectionDisposition{State: result.State, Advisory: true, Warning: "reflection skipped below assurance A3"})
	}
	_ = store.UpdateBudget(budget.Status())
	_ = store.UpdateResult(result.CurrentNode, result.StopReason, canonical.SemanticSHA256, result.FinalSHA256, 0)
	persistRunExperience(store, frozenTask, inspection.Snapshot.SHA256, evidenceGraph.List(), experienceContext, result)
	if result.State != contract.StateReady {
		writeTerminalDelivery()
		c.recordCapability(store, result, canonical.SemanticSHA256, capabilityKey, proposal, complexity, deliveryOutcome{})
		stage := result.CurrentNode
		if result.StopReason == "manual-observation-required" {
			stage = "manual-review"
		}
		stopErr := c.stop(store, budget, contract.StateNeedsHumanReview, stage, result.StopReason, false)
		_ = c.writeRunSnapshot(store, budget, contract.DeliveryKeep)
		return stopErr
	}
	if store.Status.State != contract.StateReady {
		if err := c.advanceToReady(store, budget, filepath.Base(resultPath)); err != nil {
			return err
		}
	}
	c.setStatus(contract.StateReady, "ready", "verified patch is isolated; awaiting user acceptance", false, budget)
	c.emitL1DeliveryReport(graphExecutor.delivery)
	delivery, deliveryErr := c.awaitDelivery(ctx, req, store, budget, workspace, discovery.Commands, result.FinalDiff)
	// Feedback is deliberately non-blocking. A completed task remains ready or
	// accepted according to Harness and the user's delivery decision; the offer
	// merely gives the next normal L1 turn an auditable entry point.
	if offer, offerErr := feedbackStore.AppendOffer(feedback.PendingFeedbackOffer{
		ID: "feedback-offer-" + store.Status.SessionID, TaskHash: canonical.SemanticSHA256,
		RevisionHash: frozenTask.RevisionHash, DeliveryID: string(delivery.Decision),
		SourceGoal: frozenTask.Goal, SourceRequirements: frozenTask.Requirements, SourceNonGoals: frozenTask.NonGoals,
	}); offerErr != nil {
		_, _ = store.WriteJSON("feedback-offer-error.json", struct {
			Error string `json:"error"`
		}{Error: offerErr.Error()})
		_ = store.Record("feedback.offer.failed", "feedback-offer-error.json", offerErr.Error())
	} else {
		_, _ = store.WriteJSON("feedback-offer.json", offer)
		_ = store.Record("feedback.offer.created", "feedback-offer.json", offer.ID)
		if c.Sink != nil && req.Interactive {
			c.Sink.Emit(event.Event{Kind: event.Notice, Text: "这次结果还有哪里不满意或需要调整？也可以告诉我哪些做法希望保留，或直接跳过。", Source: "aip-l1"})
		}
	}
	c.recordCapability(store, result, canonical.SemanticSHA256, capabilityKey, proposal, complexity, delivery)
	_ = c.writeRunSnapshot(store, budget, delivery.Decision)
	return deliveryErr
}

func specCheckRequiresSemanticRepair(result semantic.SpecCheckResult) bool {
	if len(result.Findings) == 0 {
		return false
	}
	return result.Verdict == semantic.SpecCheckNeedsInput || result.Verdict == semantic.SpecCheckBlocked
}

func boundedTaskRoot(projectRoot, taskRoot string) string {
	projectRoot = strings.TrimSpace(projectRoot)
	taskRoot = strings.TrimSpace(taskRoot)
	if taskRoot == "" || projectRoot == "" {
		return projectRoot
	}
	projectAbs, projectErr := filepath.Abs(projectRoot)
	taskAbs, taskErr := filepath.Abs(taskRoot)
	if projectErr != nil || taskErr != nil {
		return projectRoot
	}
	rel, err := filepath.Rel(projectAbs, taskAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return projectRoot
	}
	return taskAbs
}

func (c *Coordinator) managedToolchainsDir(root string) string {
	if configured := strings.TrimSpace(c.ToolchainsDir); configured != "" {
		return configured
	}
	if configured := strings.TrimSpace(os.Getenv("AIP_TOOLCHAINS_HOME")); configured != "" {
		return configured
	}
	if current, err := filepath.Abs(strings.TrimSpace(root)); err == nil {
		firstExisting := ""
		for {
			candidate := filepath.Join(current, ".toolchains")
			if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
				if firstExisting == "" {
					firstExisting = candidate
				}
				if hasManagedPython(candidate) {
					return candidate
				}
			}
			parent := filepath.Dir(current)
			if parent == current {
				break
			}
			current = parent
		}
		if firstExisting != "" {
			return firstExisting
		}
	}
	return filepath.Join(filepath.Dir(root), ".toolchains")
}

func hasManagedPython(toolchainsDir string) bool {
	pythonName := "python"
	if runtime.GOOS == "windows" {
		pythonName += ".exe"
	}
	matches, err := filepath.Glob(filepath.Join(toolchainsDir, "python-*-standalone", "python", pythonName))
	if err != nil {
		return false
	}
	for _, candidate := range matches {
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func (c *Coordinator) windowsIsolatedFallbackEnabled() bool {
	return runtime.GOOS == "windows" && c.WindowsIsolatedFallback
}

func (c *Coordinator) sandboxDisabled() bool {
	return c.DisableSandbox || c.windowsIsolatedFallbackEnabled()
}

func commandIDs(commands []aipruntime.CommandSpec) []string {
	ids := make([]string, 0, len(commands))
	for _, command := range commands {
		if id := strings.TrimSpace(command.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func (c *Coordinator) userProfile() graph.UserProfile {
	switch c.Profile {
	case graph.Concise, graph.Guided, graph.Foundational:
		return c.Profile
	default:
		return graph.Guided
	}
}

// profileForIntent keeps the role contexts aligned with the frozen
// user-facing explanation level. An explicit coordinator setting is reserved
// for controlled diagnostics; it never changes the frozen task or evidence.
func (c *Coordinator) profileForIntent(draft contract.IntentDraft) graph.UserProfile {
	if c.Profile == graph.Concise || c.Profile == graph.Guided || c.Profile == graph.Foundational {
		return c.Profile
	}
	switch draft.ExplanationLevel {
	case contract.ExplanationConcise:
		return graph.Concise
	case contract.ExplanationFoundational:
		return graph.Foundational
	default:
		return graph.Guided
	}
}

type postReflectionDisposition struct {
	State    contract.State `json:"execution_state"`
	Advisory bool           `json:"advisory"`
	Warning  string         `json:"warning"`
}

func decidePostReflectionFailure(executionState contract.State, err error) postReflectionDisposition {
	warning := ""
	if err != nil {
		warning = err.Error()
	}
	return postReflectionDisposition{State: executionState, Advisory: true, Warning: warning}
}

func (c *Coordinator) worker(store *aipruntime.SessionStore, budget *adapter.BudgetMeter) (aipruntime.Worker, error) {
	kind := strings.ToLower(strings.TrimSpace(c.WorkerKind))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(os.Getenv("AIP_WORKER")))
	}
	switch kind {
	case "", "reasonix":
		return &adapter.ReasonixWorker{Options: adapter.ReasonixOptions{
			Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "builder"),
			Budget: budget, Factory: c.Factory,
		}}, nil
	case "aider":
		bin := strings.TrimSpace(c.AiderBin)
		if bin == "" {
			bin = strings.TrimSpace(os.Getenv("AIP_AIDER_BIN"))
		}
		model := strings.TrimSpace(c.AiderModel)
		if model == "" {
			model = strings.TrimSpace(os.Getenv("AIP_AIDER_MODEL"))
		}
		reasonixModel := strings.TrimSpace(c.Model)
		if reasonixModel == "" {
			reasonixModel = "deepseek-v4-flash"
		}
		if model == "" && reasonixModel == "deepseek-v4-flash" {
			model = "deepseek/deepseek-v4-flash"
		}
		baseURL := strings.TrimSpace(os.Getenv("AIP_AIDER_BASE_URL"))
		if baseURL == "" {
			baseURL = "https://api.deepseek.com"
		}
		return &adapter.AiderWorker{
			Executable: bin, Version: adapter.AiderPinnedVersion, Model: model, Budget: budget,
			ModelIdentity: contract.ModelIdentity{
				Provider: "deepseek", Model: reasonixModel, BaseURL: baseURL, APIKeyEnv: "DEEPSEEK_API_KEY",
				ReasonixModelRef: reasonixModel, WorkerModelRef: model,
			},
		}, nil
	default:
		return nil, fmt.Errorf("unsupported AIP worker %q", kind)
	}
}

func (c *Coordinator) budgetLimit() contract.Money {
	limit := c.Budget
	if limit.Amount > 0 {
		return limit
	}
	if c.BudgetUSD > 0 {
		return contract.Money{Amount: c.BudgetUSD, Currency: "USD"}
	}
	return contract.Money{Amount: 0.10, Currency: "CNY"}
}

func (c *Coordinator) modelCallLimit() int {
	if c.MaxModelCalls > 0 {
		return c.MaxModelCalls
	}
	return 24
}

func (c *Coordinator) linkedRunHome(parentSession string) string {
	if root := strings.TrimSpace(c.StoreHome); root != "" {
		return root
	}
	base := strings.TrimSuffix(filepath.Base(strings.TrimSpace(parentSession)), filepath.Ext(parentSession))
	if base == "" || base == "." {
		base = "headless"
	}
	base = shortID(base)
	root := strings.TrimSpace(c.SessionDir)
	if root == "" {
		root = filepath.Join(os.TempDir(), "reasonix-aip")
	}
	return filepath.Join(root, "aip", base)
}

// experienceHome is intentionally stable across Reasonix conversations. Run
// artifacts remain grouped beneath linkedRunHome, while project experience is
// shared only through this host-owned root and the hashed project key.
func (c *Coordinator) experienceHome(fallback string) string {
	if root := strings.TrimSpace(c.StoreHome); root != "" {
		return root
	}
	if root := strings.TrimSpace(c.SessionDir); root != "" {
		return root
	}
	return fallback
}

func (c *Coordinator) transition(store *aipruntime.SessionStore, budget *adapter.BudgetMeter, state contract.State, stage, eventType, detail string, needsInput bool) error {
	if store.Status.State != state {
		if err := store.Transition(state, eventType, "", detail); err != nil {
			return err
		}
	} else if err := store.Record(eventType, "", detail); err != nil {
		return err
	}
	_ = store.UpdateBudget(budget.Status())
	c.setStatus(state, stage, "", needsInput, budget)
	return nil
}

func (c *Coordinator) stop(store *aipruntime.SessionStore, budget *adapter.BudgetMeter, state contract.State, stage, reason string, needsInput bool) error {
	if store.Status.State != state && aipruntime.CanTransition(store.Status.State, state) {
		_ = store.Transition(state, stage+".stopped", "", reason)
	} else {
		_ = store.Record(stage+".stopped", "", reason)
	}
	_ = store.UpdateBudget(budget.Status())
	_ = store.UpdateResult(stage, reason, "", "", 0)
	// GraphRunner writes a detailed terminal report after an execution result
	// exists. Earlier stops used to leave only a status record; add the same
	// evidence-bound L1 handoff without overwriting the richer graph report.
	terminalReportPath := filepath.Join(store.Dir, "l1-terminal-delivery-report.json")
	if _, statErr := os.Stat(terminalReportPath); os.IsNotExist(statErr) {
		evidencePath, evidenceErr := store.WriteJSON("terminal-stop-evidence.json", struct {
			State      contract.State `json:"state"`
			Stage      string         `json:"stage"`
			Reason     string         `json:"reason"`
			NeedsInput bool           `json:"needs_input"`
		}{State: state, Stage: stage, Reason: reason, NeedsInput: needsInput})
		if evidenceErr == nil {
			report := buildPreExecutionTerminalL1DeliveryReport(state, stage, reason, "terminal-stop-evidence", needsInput)
			if _, reportErr := store.WriteJSON("l1-terminal-delivery-report.json", report); reportErr == nil {
				_ = store.Record("l1.delivery.terminal", filepath.Base(evidencePath), reason)
				c.emitL1DeliveryReport(report)
			} else {
				_ = store.Record("l1.delivery.terminal.failed", "", reportErr.Error())
			}
		} else {
			_ = store.Record("l1.delivery.terminal.failed", "", evidenceErr.Error())
		}
	}
	c.setStatus(state, stage, reason, needsInput, budget)
	return errors.New("AIP stopped: " + reason)
}

func (c *Coordinator) nodeCallback(store *aipruntime.SessionStore, budget *adapter.BudgetMeter) func(aipruntime.NodeResult) {
	return func(node aipruntime.NodeResult) {
		_ = store.Record("node."+node.Status, "", fmt.Sprintf("%s attempt=%d", node.Kind, node.Attempt))
		switch {
		case node.Kind == "synthesize" && node.Status == "running":
			if store.Status.State == contract.StatePostcheck {
				_ = store.Transition(contract.StateRepair, "repair.started", "", fmt.Sprintf("attempt=%d", node.Attempt))
			}
			if store.Status.State == contract.StatePrecheck || store.Status.State == contract.StateRepair {
				_ = store.Transition(contract.StateExecuting, "execution.started", "", fmt.Sprintf("attempt=%d", node.Attempt))
			}
		case node.Kind == "run" && node.Status == "running" && store.Status.State == contract.StateExecuting:
			_ = store.Transition(contract.StateVerifying, "verification.started", "", fmt.Sprintf("attempt=%d", node.Attempt))
		case node.Kind == "review" && node.Status == "running" && store.Status.State == contract.StateVerifying:
			_ = store.Transition(contract.StatePostcheck, "postcheck.started", "", fmt.Sprintf("attempt=%d", node.Attempt))
		case node.Kind == "deliver" && node.Status == "passed" && store.Status.State == contract.StatePostcheck:
			_ = store.Transition(contract.StateReady, "delivery.ready", "delivery.diff", "verified")
		}
		_ = store.UpdateBudget(budget.Status())
		stage := node.Kind
		if node.Kind == "observe" && node.Status == "running" {
			stage = "observing"
		}
		c.setStatus(store.Status.State, stage, "", false, budget)
	}
}

func (c *Coordinator) advanceToReady(store *aipruntime.SessionStore, budget *adapter.BudgetMeter, artifact string) error {
	for _, state := range []contract.State{contract.StateExecuting, contract.StateVerifying, contract.StatePostcheck, contract.StateReady} {
		if store.Status.State == state {
			continue
		}
		if !aipruntime.CanTransition(store.Status.State, state) {
			continue
		}
		if err := store.Transition(state, string(state)+".completed", artifact, "verified"); err != nil {
			return err
		}
	}
	_ = store.UpdateBudget(budget.Status())
	return nil
}

func (c *Coordinator) awaitDeliveryLegacy(ctx context.Context, req control.AIPRunRequest, store *aipruntime.SessionStore, budget *adapter.BudgetMeter, workspace aipruntime.Workspace, commands []aipruntime.CommandSpec, patch []byte) (deliveryOutcome, error) {
	if _, enabled, err := bootstrapExperimentContractFromRequest(req.RawInput); err != nil {
		return deliveryOutcome{}, err
	} else if enabled {
		// A bootstrap experiment is intentionally an isolated artifact. Its
		// source platform is a compatibility reference, never a delivery target.
		return deliveryOutcome{Decision: contract.DeliveryKeep}, nil
	}
	if !req.Interactive || req.Ask == nil {
		return deliveryOutcome{Decision: contract.DeliveryKeep}, nil
	}
	answers, err := req.Ask(ctx, []event.AskQuestion{{
		ID: "aip-result", Header: "AIP 验收", Prompt: "隔离环境中的修改已通过验证，如何处理？",
		Options: []event.AskOption{
			{Label: "保留隔离结果", Description: "不修改源项目，保留补丁和证据。"},
			{Label: "接受并写回", Description: "重新核对源文件哈希，写回后再运行可信验证。"},
			{Label: "拒绝结果", Description: "不修改源项目。"},
		},
	}})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 {
		return deliveryOutcome{}, errors.New("AIP result acceptance was not answered")
	}
	switch answers[0].Selected[0] {
	case "保留隔离结果":
		return deliveryOutcome{Decision: contract.DeliveryKeep}, nil
	case "拒绝结果":
		if err := store.Transition(contract.StateRejected, "delivery.rejected", "", "user rejected result"); err != nil {
			return deliveryOutcome{}, err
		}
		c.setStatus(contract.StateRejected, "rejected", "user rejected result", false, budget)
		return deliveryOutcome{Decision: contract.DeliveryReject, UserAcceptanceKnown: true}, nil
	case "接受并写回":
		receipt, applyErr := aipruntime.ApplyDelivery(ctx, workspace.SourceRoot, workspace.SourceSnapshot, patch, commands, filepath.Join(store.Dir, "delivery-backup"))
		if applyErr != nil {
			return deliveryOutcome{}, c.stop(store, budget, contract.StateNeedsHumanReview, "delivery", applyErr.Error(), false)
		}
		_, _ = store.WriteJSON("delivery-receipt.json", receipt)
		if err := store.Transition(contract.StateAccepted, "delivery.accepted", "delivery-receipt.json", "verified after writeback"); err != nil {
			return deliveryOutcome{}, err
		}
		c.setStatus(contract.StateAccepted, "accepted", "", false, budget)
		return deliveryOutcome{Decision: contract.DeliveryAccept, UserAcceptanceKnown: true, UserAccepted: true}, nil
	default:
		return deliveryOutcome{}, errors.New("unknown AIP delivery decision")
	}
}

func askGuidanceLegacy(ctx context.Context, ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error), unknown contract.IntentUnknown) (string, error) {
	options := make([]event.AskOption, 0, len(unknown.Options))
	for _, option := range unknown.Options {
		description := option.Outcome + " 代价：" + option.Tradeoff
		if option.Recommended {
			description = "推荐。" + description
		}
		options = append(options, event.AskOption{Label: option.Label, Description: description})
	}
	answers, err := ask(ctx, []event.AskQuestion{{ID: unknown.ID, Header: "AIP 需求确认", Prompt: unknown.Question, Options: options}})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 {
		return "", errors.New("intent guidance was not answered")
	}
	return answers[0].Selected[0], nil
}

func askScopeLegacy(ctx context.Context, ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error), proposal contract.ScopeProposal) error {
	prompt := fmt.Sprintf("是否批准修改 %s，并运行验证命令 %s？", strings.Join(proposal.WritePaths, ", "), strings.Join(proposal.CommandIDs, ", "))
	answers, err := ask(ctx, []event.AskQuestion{{
		ID: "aip-scope", Header: "AIP 范围", Prompt: prompt,
		Options: []event.AskOption{
			{Label: "批准精确范围", Description: "只允许列出的文件和验证命令。"},
			{Label: "保留隔离结果", Description: "不启动 Builder。"},
			{Label: "拒绝请求", Description: "停止本次任务。"},
		},
	}})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 || answers[0].Selected[0] != "批准精确范围" {
		return errors.New("scope was not approved")
	}
	return nil
}

func alignmentEvidence(inspection aipruntime.ProjectInspection, request string) []string {
	// A bounded bootstrap contract is already validated by the host. Its exact
	// read list is the complete L1 evidence view; falling back to repository
	// heuristics here would both hide requested platform facts and widen the
	// alignment role's authority.
	if bootstrap, enabled, err := bootstrapExperimentContractFromRequest(request); enabled && err == nil {
		return bootstrap.ReadPaths
	}
	if discovery, err := aipruntime.DeriveScope(inspection, request); err == nil {
		return discovery.EvidencePaths
	}
	var selected, codeEvidence []string
	for _, file := range inspection.Snapshot.Files {
		base := strings.ToLower(filepath.Base(file.Path))
		if strings.HasPrefix(base, "readme") || base == "go.mod" || base == "package.json" || base == "pyproject.toml" || base == "requirements.txt" {
			selected = append(selected, file.Path)
		}
		switch strings.ToLower(filepath.Ext(file.Path)) {
		case ".go", ".py", ".js", ".mjs", ".ts", ".tsx", ".rs", ".java", ".cs", ".cpp", ".c", ".h":
			codeEvidence = append(codeEvidence, file.Path)
		}
	}
	// A small repository can be inspected completely without granting write
	// authority. Larger repositories keep the bounded manifest/document view
	// until the repository index identifies a narrower candidate set.
	if len(codeEvidence) <= 8 {
		selected = append(selected, codeEvidence...)
	}
	return contract.NormalizeStrings(selected)
}

func intentScopeQuery(draft contract.IntentDraft) string {
	parts := []string{draft.RawRequest, draft.Goal}
	parts = append(parts, intentRequirementText(draft)...)
	parts = append(parts, draft.EvidenceRefs...)
	return strings.Join(contract.NormalizeStrings(parts), "\n")
}

// deriveScopeForFrozenIntent normally relies only on the frozen task and its
// recorded evidence. A zero-codebase user can legitimately describe behavior
// without naming the single stub file that the inspected project exposes. In
// that narrow case, project facts identify one exact implementation target;
// otherwise the existing needs-scope stop remains in force.
func deriveScopeForFrozenIntent(inspection aipruntime.ProjectInspection, draft contract.IntentDraft) (aipruntime.Discovery, error) {
	if bootstrap, enabled, bootstrapErr := bootstrapExperimentDiscovery(inspection, draft); enabled {
		return bootstrap, bootstrapErr
	}
	query := intentScopeQuery(draft)
	discovery, err := aipruntime.DeriveScope(inspection, query)
	if err == nil || !errors.Is(err, aipruntime.ErrNeedsScope) {
		return discovery, err
	}
	path, ok := aipruntime.SingleWritableCodePath(inspection)
	if !ok {
		return aipruntime.Discovery{}, err
	}
	return aipruntime.DeriveScope(inspection, query+"\n"+path)
}

func intentRequirementText(draft contract.IntentDraft) []string {
	values := make([]string, 0, len(draft.Requirements))
	for _, requirement := range draft.Requirements {
		values = append(values, requirement.Description)
	}
	return values
}

func trustedVerifierTestPaths(paths []string) []string {
	trusted := []string{}
	for _, path := range paths {
		clean := filepath.ToSlash(strings.TrimSpace(path))
		lower := strings.ToLower(clean)
		base := strings.ToLower(filepath.Base(clean))
		if strings.Contains(lower, "/test/") || strings.HasPrefix(lower, "test/") || strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") {
			trusted = append(trusted, clean)
		}
	}
	return contract.NormalizeStrings(trusted)
}

func shortID(value string) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > 24 {
		value = string(runes[:24])
	}
	value = strings.NewReplacer(" ", "-", "\\", "-", "/", "-", ":", "-").Replace(value)
	if value == "" {
		return "aip"
	}
	return value
}
