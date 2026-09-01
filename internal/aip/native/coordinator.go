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
	// Worker is an optional composition-root override. Production leaves it
	// nil and selects a configured adapter below; ownership tests and alternate
	// distributions can replace Reasonix without changing AIP governance.
	Worker aipruntime.Worker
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
	// workbenchDir points at the current parent-session AIP artifact directory.
	// It is only a locator for the read-only desktop projection; SessionStore and
	// GraphRunner remain authoritative for the underlying state.
	workbenchDir     string
	publishL1Message func(context.Context, string)
}

const (
	// L1 may need bounded read-only evidence inspection to explain a complex
	// request accurately. Keep the call finite, but do not force it through the
	// terse two-minute window used by lightweight roles.
	alignerModelCallTimeout           = 5 * time.Minute
	complexReflectionModelCallTimeout = 10 * time.Minute
	// Method planning can synthesize a bounded work graph, exact scope proposal,
	// and verification approach for an A2/A3 task. It is not a terse lookup, so
	// do not apply the short read-only timeout used for lightweight roles.
	methodPlannerModelCallTimeout = 10 * time.Minute
	specCheckerModelCallTimeout   = 10 * time.Minute
	l1ArbitrationModelCallTimeout = 10 * time.Minute
	l1DeliveryModelCallTimeout    = 5 * time.Minute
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

var _ control.AIPTurnHost = (*Coordinator)(nil)

// HandleTurn is the one top-level AIP admission point. Normal mode begins with
// one read-only parent-model turn. Chat and exploration are therefore observed
// outcomes; Execute begins only when the model explicitly requests admission.
func (c *Coordinator) HandleTurn(ctx context.Context, req control.AIPTurnRequest) (control.TurnReceipt, error) {
	receipt := control.TurnReceipt{TurnID: req.TurnID}
	authority := req.Run.Authority
	var authorityErr error
	if strings.TrimSpace(authority.ProjectRoot) == "" {
		authority, authorityErr = authorityEnvelopeFromProfile(req.Run.WorkspaceRoot, req.Run.AuthorityProfile, req.Run.Inputs)
	} else {
		authority, authorityErr = normalizeAuthorityEnvelope(authority)
	}
	if authorityErr != nil {
		return receipt, authorityErr
	}
	req.Run.Authority = authority
	if req.Run.Mode == control.AIPModeNormal || req.Run.Mode == control.AIPModePlan {
		if req.Run.Runtime == nil {
			return receipt, errors.New("AIP turn has no parent conversation runtime")
		}
		result, err := req.Run.Runtime.RunConversation(ctx, control.ConversationRequest{
			Prompt: req.Run.Input, RawUserInput: req.Run.RawInput,
			Display: req.Run.Display, WorkspaceRoot: req.Run.WorkspaceRoot, Authority: authority,
			PlanMode: req.Run.Mode == control.AIPModePlan,
		})
		if result.Explored {
			receipt.Disposition = control.TurnDispositionExplore
		} else {
			receipt.Disposition = control.TurnDispositionChat
		}
		if err != nil {
			return receipt, err
		}
		if req.Run.Mode == control.AIPModePlan {
			receipt.Disposition = control.TurnDispositionExplore
			if strings.TrimSpace(result.Response) == "" {
				return receipt, nil
			}
			if req.Run.RequestPlanApproval == nil {
				return receipt, errors.New("AIP plan turn has no approval boundary")
			}
			approved, approvalErr := req.Run.RequestPlanApproval(ctx, result.Response)
			if approvalErr != nil || !approved {
				return receipt, approvalErr
			}
			if req.Run.ExitPlanMode != nil {
				req.Run.ExitPlanMode()
			}
			if result.Admission == nil {
				runRequired := true
				stateChangeRequired := true
				result.Admission = &contract.IdeaBrief{
					Version: contract.Version, RawRequest: req.Run.RawInput,
					IntentSummary: req.Run.RawInput, RunRequired: &runRequired, StateChangeRequired: &stateChangeRequired, Requirements: []string{req.Run.RawInput},
					EvidenceRefs: []string{"source:user-request", "source:user-approved-plan"},
				}
			}
		} else if result.Admission == nil {
			return receipt, nil
		}
		req.Run.UserRecorded = true
		brief := contract.NormalizeBrief(*result.Admission)
		req.Run.AdmissionBrief = &brief
	}
	if req.RunExecution == nil {
		return receipt, errors.New("AIP task turn has no execution runtime")
	}
	err := req.RunExecution(ctx, req.Run, c.Run)
	status := c.Status()
	disposition := control.TurnDispositionExecute
	if status.Stage == "explore" {
		disposition = control.TurnDispositionExplore
	}
	return control.TurnReceipt{
		TurnID: req.TurnID, Disposition: disposition, RunID: status.RunID,
		TerminalState: status.State, ResumeRequired: status.RunState == contract.RunStateBlocked,
	}, err
}

// routeForRequest keeps admission and execution on the same route decision.
// Programming admission is based on the user's request, not on a legacy
// implementation-path annotation. Technical scope is established later by L2
// inside the user-approved AuthorityEnvelope.
func routeForRequest(input string) (scope.RouteDecision, error) {
	_, _, splitErr := splitUserAssurancePreference(input)
	if splitErr != nil {
		return scope.RouteDecision{}, splitErr
	}
	return scope.RouteDecision{Kind: scope.RouteExecute, Reason: "explicit-aip-run-command"}, nil
}

// methodSupportRequired is the structural activation gate for L2. Normal and
// Goal turns reach the continuous Worker directly; choosing Plan is the user's
// explicit request for the separate read-only method view. Task vocabulary and
// Assurance change neither the route nor whether the Worker may start.
func methodSupportRequired(mode control.AIPInteractionMode, route scope.RouteDecision) bool {
	if route.Kind == scope.RouteExplore {
		return true
	}
	return mode == control.AIPModePlan
}

// methodPlanCompilationRequired keeps an explicitly activated L2 useful. A
// user can request planning or research for an otherwise A0/A1 task; once L2
// has produced a bounded MethodPlan, the Host must compile that plan instead
// of silently reducing it to an implementation-path hint. Clear low-risk work
// still reaches this point with no plan and therefore skips L2 entirely.
func methodPlanCompilationRequired(_ graph.AssuranceLevel, methodPlanAvailable bool) bool {
	return methodPlanAvailable
}

// proposeMethodWithCapabilityReplan gives a rejected execution candidate one
// fresh planning pass over the same frozen semantics and observed capability
// facts. A second rejection is final; this policy never mutates the task to
// make an unavailable implementation appear admissible.
func proposeMethodWithCapabilityReplan(
	propose func(sessionName, rejectedExecution string) (adapter.MethodGraphResult, error),
	recordRejection func(string) error,
) (adapter.MethodGraphResult, error) {
	result, err := propose("method-planner", "")
	if !errors.Is(err, adapter.ErrMethodRuntimeUnavailable) {
		return result, err
	}
	rejection := err.Error()
	if recordRejection != nil {
		if recordErr := recordRejection(rejection); recordErr != nil {
			return result, recordErr
		}
	}
	return propose("method-planner-runtime-replan", rejection)
}

func (c *Coordinator) Status() contract.AIPRunStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return normalizeRunStatusAxes(c.status)
}

func (c *Coordinator) setStatus(state contract.State, stage, stop string, needsInput bool, budget *adapter.BudgetMeter) {
	c.setStatusWithAxes(state, stage, stop, needsInput, budget, legacyRunStatusAxes(state, stop, needsInput))
}

func (c *Coordinator) setStatusWithAxes(state contract.State, stage, stop string, needsInput bool, budget *adapter.BudgetMeter, axes runStatusAxes) {
	c.mu.Lock()
	c.status.Version = contract.Version
	c.status.State = state
	c.status.RunState = axes.Run
	c.status.DeliveryState = axes.Delivery
	c.status.VerificationState = axes.Verification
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

func (s RunSupervisor) Run(ctx context.Context, req control.AIPRunRequest) (runErr error) {
	c := s.Coordinator
	intake, err := (RunIntake{Coordinator: c, Compiler: GraphCompiler{}}).Start(ctx, req)
	if err != nil {
		return err
	}
	req, userAssurance, route, root := intake.Request, intake.Assurance, intake.Route, intake.Root
	preferences := loadInteractionPreferences(c.MemoryStore)
	interactionPolicy := interactionPolicyFor(intake.OriginalRawInput, route, preferences...)
	// Persisted presentation preferences may constrain the cadence of L1 value
	// questions, but remain outside the frozen task and every technical role.
	req.Ask = interactionPolicy.paceAsk(req.Ask)
	budget, store, requestGraph, runJournal := intake.Budget, intake.Store, intake.Graph, intake.Journal
	// A cancellation can happen before GraphRunner owns an ExecutionResult
	// (for example while L1 is aligning a complex request). Convert that raw
	// context error into the same durable, user-facing terminal state used by
	// later graph failures so Desktop never ends on a bare "context canceled".
	defer func() {
		if errors.Is(runErr, context.Canceled) {
			runErr = c.stop(store, budget, contract.StateNeedsHumanReview, "interrupted", "user-cancelled", false)
		}
	}()
	defer func() {
		if _, err := store.WriteJSON("model-calls.json", budget.CallManifest()); err != nil && runErr == nil {
			runErr = fmt.Errorf("persist model call manifest: %w", err)
		}
	}()
	if intake.ExecutionResume != nil {
		return s.resumeExecution(ctx, intake)
	}
	var taskCapabilityLease *graph.CapabilityLease
	var taskCapabilityResolution *capabilityLeaseResolution
	defer func() {
		if err := finalizeTaskCapabilityLease(store, taskCapabilityLease); err != nil && runErr == nil {
			runErr = fmt.Errorf("finalize task capability lease: %w", err)
		}
	}()
	preparationReceipts := make([]graph.NodeReceipt, 0, intake.PreparationLimit)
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
	var graphErr error

	var inspection aipruntime.ProjectInspection
	var executionCapabilities aipruntime.ExecutionCapabilities
	var executionCommands []aipruntime.CommandSpec
	var dynamicExecutables []string
	var repositoryIndex aipruntime.RepositoryIndex
	var observationStarts map[string]observation.StartSpec
	var observers map[semantic.InteractionTarget]observation.RuntimeObserver
	var selectedWorker aipruntime.Worker
	var executableReceipts []aipruntime.ExecutableReceipt
	authorityEnvelope := req.Authority
	var authorityErr error
	if strings.TrimSpace(authorityEnvelope.ProjectRoot) == "" {
		authorityEnvelope, authorityErr = authorityEnvelopeFromProfile(root, req.AuthorityProfile, req.Inputs)
	} else {
		authorityEnvelope, authorityErr = normalizeAuthorityEnvelope(authorityEnvelope)
	}
	if authorityErr != nil {
		return authorityErr
	}
	var authorityMetadata []string
	inspectStage := "inspect"
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "inspect", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		var inspectErr error
		inspection, inspectErr = aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(authorityEnvelope))
		if inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		authorityMetadata = authorityMetadataPaths(inspection, authorityEnvelope)
		if _, inspectErr = store.WriteJSON("authority-envelope.json", authorityEnvelope); inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		if c.sandboxDisabled() {
			for i := range inspection.Commands {
				inspection.Commands[i].EnforceSandbox = false
			}
		}
		executionCapabilities = aipruntime.DiscoverExecutionCapabilities(c.toolchainsDir(root), inspection.Commands)
		executionCommands = aipruntime.RunnableProjectCommands(inspection.Commands, executionCapabilities)
		if _, inspectErr = store.WriteJSON("execution-capabilities.json", executionCapabilities); inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		if _, inspectErr = store.WriteJSON("project-inspection.json", inspection); inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		repositoryIndex, inspectErr = aipruntime.BuildRepositoryIndexForPaths(authorityMetadata)
		if inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: "repository-index: " + inspectErr.Error()}, inspectErr
		}
		if _, inspectErr = store.WriteJSON("repository-index.json", repositoryIndex); inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		if route.Kind == scope.RouteExplore {
			return graph.NodeReceipt{
				NodeID: node.ID, Role: node.Role, Status: graph.Passed,
				StopReason: "read-only-exploration-inspection-complete",
				Artifacts:  []string{"authority-envelope.json", "execution-capabilities.json", "project-inspection.json", "repository-index.json"},
			}, nil
		}
		inspectStage = "observer-preflight"
		observationStarts, observers, inspectErr = c.runtimeObservationBackends(root, req.RawInput)
		if inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		// Exact commands and files are not known until L2 proposes a method
		// scope. Preflighting a whole repository here used to copy forbidden
		// historical experiments into the AIP workspace. The Host defers command
		// preflight to the approved restricted workspace below.
		inspectStage = "preflight-deferred"
		if _, inspectErr = store.WriteJSON("preflight-deferred.json", struct {
			Reason string `json:"reason"`
		}{Reason: "awaiting-host-validated-method-scope"}); inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		if len(observationStarts) > 0 {
			inspectStage = "observer-preflight"
			if inspectErr = aipruntime.PreflightObservationCapabilities(ctx, root, filepath.Join(store.Dir, "evidence", "observer-preflight"), observationStarts, observers); inspectErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
			}
		}
		inspectStage = "worker-preflight"
		selectedWorker, inspectErr = c.worker(store, budget, req.Runtime)
		if inspectErr != nil {
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: inspectErr.Error()}, inspectErr
		}
		if aiderWorker, ok := selectedWorker.(*adapter.AiderWorker); ok {
			config.LoadProviderCredentialsForRoot(root)
			receipt, preflightErr := aiderWorker.Preflight(ctx)
			if _, writeErr := store.WriteJSON("worker-preflight.json", receipt); writeErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
			}
			if preflightErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: preflightErr.Error()}, preflightErr
			}
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			StopReason: "project-and-runtime-preflight-passed",
			Artifacts:  []string{"authority-envelope.json", "execution-capabilities.json", "project-inspection.json", "repository-index.json", "preflight-deferred.json"},
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, inspectStage, graphErr.Error(), false)
	}
	if _, err := store.WriteJSON("graph-state.json", requestGraph); err != nil {
		return err
	}

	freezeResult, err := (TaskFreezer{Coordinator: c}).Freeze(ctx, taskFreezeInput{
		Request: req, Assurance: userAssurance, Interaction: interactionPolicy, Root: root, Route: route, Inspection: inspection,
		Budget: budget, Store: store, Graph: requestGraph, Journal: runJournal,
		RecordReceipt: recordPreparationReceipt, PersistState: persistPreparationState,
	})
	if err != nil {
		return err
	}
	requestGraph = freezeResult.Graph
	evidencePaths, brief, draft := freezeResult.EvidencePaths, freezeResult.Brief, freezeResult.Draft
	runRequired := brief.RunRequired != nil && *brief.RunRequired
	if !runRequired {
		return c.completeExplore(store, budget, brief, draft, interactionPolicy)
	}
	authorityEnvelope, err = authorityForIdeaBrief(authorityEnvelope, brief)
	if err != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "authority", err.Error(), false)
	}
	req.Authority = authorityEnvelope
	if _, err := store.WriteJSON("authority-envelope.json", authorityEnvelope); err != nil {
		return err
	}
	var preReflection *adapter.ReflectionResult
	executionInspection := inspection
	executionInspection.Commands = executionCommands
	preScopeAssessment := assessUnscopedTaskAssurance(req.RawInput, draft, inspection)
	preScopeVector := preScopeAssessment.Vector
	var methodGraphResult *adapter.MethodGraphResult
	proposeMethodScope := func(ctx context.Context) error {
		if methodGraphResult != nil {
			return nil
		}
		propose := func(sessionName, rejectedExecution string) (adapter.MethodGraphResult, error) {
			planner := &adapter.ReasonixMethodPlanner{Options: adapter.ReasonixOptions{
				Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, sessionName),
				Budget: budget, Factory: c.Factory, ModelCallTimeout: methodPlannerModelCallTimeout,
			}, ProjectPaths: authorityMetadata, ProjectCommandIDs: commandIDs(executionCommands),
				Capabilities: executionCapabilities, RejectedExecution: rejectedExecution,
				AllowResearch: explicitResearchRequested(req.RawInput)}
			result, planErr := planner.Propose(ctx, frozenTaskSemantics(draft), preScopeVector, root, evidencePaths, authorityEnvelope)
			if result.Transcript != "" {
				artifact := "method-graph-transcript.jsonl"
				if strings.TrimSpace(rejectedExecution) != "" {
					artifact = "method-graph-runtime-replan-transcript.jsonl"
				}
				if _, writeErr := store.Write(artifact, []byte(result.Transcript)); writeErr != nil {
					return result, writeErr
				}
			}
			return result, planErr
		}
		result, planErr := proposeMethodWithCapabilityReplan(propose, func(rejection string) error {
			_, writeErr := store.WriteJSON("method-graph-rejected-execution.json", struct {
				Reason string `json:"reason"`
			}{Reason: rejection})
			return writeErr
		})
		if planErr != nil {
			if _, writeErr := store.WriteJSON("method-graph-error.json", struct {
				Error string `json:"error"`
			}{Error: planErr.Error()}); writeErr != nil {
				return writeErr
			}
			return planErr
		}
		methodGraphResult = &result
		if _, writeErr := store.WriteJSON("method-graph-proposal.json", methodGraphResult); writeErr != nil {
			return writeErr
		}
		return nil
	}

	var discovery aipruntime.Discovery
	var workspace aipruntime.Workspace
	var proposal contract.ScopeProposal
	var approval contract.ScopeApproval
	scopeApprovedBy := "authority-profile:" + string(authorityEnvelope.Profile)
	scopeStopState := contract.StateNeedsHumanReview
	scopeStopStage := "awaiting_scope"
	scopeStopReason := ""
	scopeNeedsInput := false
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "scope", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		var scopeErr error
		var proposedMethodScope contract.MethodScopeProposal
		methodSupport := methodSupportRequired(req.Mode, route)
		if !methodSupport {
			discovery, scopeErr = discoveryFromAuthorityEnvelope(root, authorityEnvelope, executionInspection)
			// Directory Authority is sufficient for a clear request. An actual
			// discovery failure may ask L2 for advice, but the absence of guessed
			// source files or a pre-existing verifier is not a failure.
			if scopeErr != nil {
				methodSupport = true
			}
		}
		if methodSupport {
			if scopeErr = proposeMethodScope(ctx); scopeErr != nil {
				scopeStopReason = "method-scope-planning-failed"
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
			}
			if prerequisite := strings.TrimSpace(methodGraphResult.ExecutionPrerequisite); prerequisite != "" {
				scopeStopState = contract.StateNeedsInput
				scopeStopStage = "human-prerequisite"
				scopeNeedsInput = true
				scopeStopReason = "execution-prerequisite: " + prerequisite
				scopeErr = fmt.Errorf("%w: %s", adapter.ErrMethodExecutionPrerequisite, prerequisite)
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason, Artifacts: []string{"method-graph-proposal.json", "execution-capabilities.json"}}, scopeErr
			}
			proposedMethodScope = methodGraphResult.Scope
			discovery, scopeErr = discoveryFromMethodScope(root, authorityEnvelope, proposedMethodScope, executionInspection)
		}
		if scopeErr != nil {
			scopeStopState = contract.StateNeedsHumanReview
			scopeStopReason = "method-scope-invalid: " + scopeErr.Error()
			if _, writeErr := store.WriteJSON("method-scope-validation-error.json", struct {
				Error string `json:"error"`
			}{Error: scopeErr.Error()}); writeErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
			}
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason, Artifacts: []string{"method-scope-validation-error.json"}}, scopeErr
		}
		dynamicExecutables, scopeErr = aipruntime.SelectedExecutableNames(discovery.Commands)
		if scopeErr != nil {
			scopeStopReason = "method-executable-invalid: " + scopeErr.Error()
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
		if len(preview.BlockedReasons) > 0 {
			scopeStopReason = "scope-authority-violation:" + strings.Join(preview.BlockedReasons, ",")
			scopeErr = errors.New(scopeStopReason)
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		if scopeErr = validateScopeRiskAgainstAuthority(preview, authorityEnvelope); scopeErr != nil {
			scopeStopState = contract.StateNeedsInput
			scopeStopStage = "authority"
			scopeNeedsInput = true
			scopeStopReason = scopeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		if authorityRequiresScopeDecision(authorityEnvelope.Profile, preview) {
			if !req.Interactive || req.Ask == nil {
				scopeStopState = contract.StateNeedsInput
				scopeStopStage = "scope-decision"
				scopeNeedsInput = true
				scopeStopReason = "AIP execution confirmation is required"
				scopeErr = errors.New(scopeStopReason)
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
			}
			approved, decisionErr := askScope(ctx, req.Ask, preview)
			if decisionErr != nil {
				scopeStopState = contract.StateNeedsInput
				scopeStopStage = "scope-decision"
				scopeNeedsInput = true
				scopeStopReason = decisionErr.Error()
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, decisionErr
			}
			if !approved {
				scopeStopState = contract.StateRejected
				scopeStopStage = "cancelled"
				scopeStopReason = "user declined execution"
				scopeErr = errors.New(scopeStopReason)
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
			}
			scopeApprovedBy = "user"
		}

		// Scope owns isolation: no workspace exists until intent and exact
		// permissions are stable, and the source remains untouched.
		scopeStopStage = "isolation"
		workspaceRoot := filepath.Join(store.Dir, "workspace")
		workspace, scopeErr = prepareExecutionWorkspace(root, workspaceRoot, authorityEnvelope, inspection, discovery)
		if scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			if aipruntime.IsHumanPrerequisiteStop(scopeStopReason) {
				scopeStopState = contract.StateNeedsInput
				scopeStopStage = "human-prerequisite"
				scopeNeedsInput = true
			}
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
		discovery.Commands, scopeErr = aipruntime.WrapVersionedPythonCommandsForWSL(discovery.Commands, workspace.Root)
		if scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		discovery.Commands, executableReceipts, scopeErr = aipruntime.PinSelectedCommandExecutables(discovery.Commands, c.toolchainsDir(root), executionCapabilities)
		if scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		if len(discovery.Commands) > 0 {
			if c.windowsIsolatedFallbackEnabled() {
				scopeErr = aipruntime.PreflightIsolatedWorkspaceCommands(ctx, workspace.Root, discovery.Commands)
				if scopeErr == nil {
					_, scopeErr = store.WriteJSON("windows-isolated-preflight.json", struct {
						Mode           string   `json:"mode"`
						WorkspaceRoot  string   `json:"workspace_root"`
						SnapshotSHA256 string   `json:"snapshot_sha256"`
						CommandIDs     []string `json:"command_ids"`
					}{Mode: "windows-restricted-workspace-fallback", WorkspaceRoot: workspace.Root, SnapshotSHA256: workspace.SourceSnapshot.SHA256, CommandIDs: commandIDs(discovery.Commands)})
				}
			} else {
				scopeErr = verificationPreflight(discovery.Commands, true)
				if scopeErr == nil {
					scopeErr = aipruntime.PreflightCommands(ctx, workspace.Root, discovery.Commands)
				}
			}
		}
		if scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			if aipruntime.IsHumanPrerequisiteStop(scopeStopReason) {
				scopeStopState = contract.StateNeedsInput
				scopeStopStage = "human-prerequisite"
				scopeNeedsInput = true
			}
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		proposal, scopeErr = scope.Propose(discovery.Trusted, discovery.Candidate)
		if scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		proposal, approval, scopeErr = approveScopeWithinAuthority(
			proposal,
			authorityEnvelope,
			scopeApprovedBy,
			fmt.Sprintf("%d", time.Now().UnixNano()),
		)
		if scopeErr != nil {
			scopeStopReason = scopeErr.Error()
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: scopeStopReason}, scopeErr
		}
		for _, artifact := range []struct {
			name  string
			value any
		}{
			{name: "source-snapshot.json", value: workspace.SourceSnapshot},
			{name: "scope-proposal.json", value: proposal},
			{name: "scope-approval.json", value: approval},
			{name: "verification-commands.json", value: discovery.Commands},
		} {
			if _, writeErr := store.WriteJSON(artifact.name, artifact.value); writeErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
			}
		}
		if len(executableReceipts) > 0 {
			if _, writeErr := store.WriteJSON("executable-preflight.json", executableReceipts); writeErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
			}
		}
		scopeMode := "authority-envelope"
		if methodSupport {
			scopeMode = "l2-method-scope"
		} else if proposedMethodScope.Reason != "" {
			scopeMode = "exact-direct-scope"
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			StopReason: "scope-approved-and-isolated",
			Artifacts:  []string{"scope-proposal.json", "scope-approval.json", "source-snapshot.json", "verification-commands.json"},
			Signals:    map[string]string{"scope_mode": scopeMode},
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		if scopeStopReason == "" {
			scopeStopReason = graphErr.Error()
		}
		return c.stop(store, budget, scopeStopState, scopeStopStage, scopeStopReason, scopeNeedsInput)
	}
	if _, err := store.WriteJSON("graph-state.json", requestGraph); err != nil {
		return err
	}

	acceptance, err := acceptanceFromIntent(draft, proposal, discovery.Commands)
	if err != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "acceptance", err.Error(), false)
	}
	capabilityTask, capabilityExecution, _, capabilityTaskErr := buildGraphArtifacts(draft, acceptance, proposal, false)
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
	// of Reasonix. For ambiguous work it already proposed the technical scope
	// before Host scope validation; this node records and compiles that bounded
	// method decision after the exact scope is frozen.
	if methodPlanCompilationRequired(assurance, methodGraphResult != nil) {
		requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "method-graph", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
			if methodGraphResult == nil {
				if planErr := proposeMethodScope(ctx); planErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: planErr.Error()}, planErr
				}
			}
			if methodGraphResult == nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: "method-graph-result-missing"}, errors.New("method graph result is missing")
			}
			resolved, resolveErr := hostResolvedMethodAssurance(taskVector, methodGraphResult.Proposal)
			if resolveErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: resolveErr.Error()}, resolveErr
			}
			methodGraphResult.Proposal.Assurance = resolved
			methodGraphResult.Plan.Assurance = resolved
			stopReason := "bounded-method-graph-proposed"
			signals := map[string]string{
				"requested_assurance": string(methodGraphResult.Proposal.Assurance),
				"alternatives":        fmt.Sprintf("%d", methodGraphResult.Proposal.Alternatives),
				"reflection_nodes":    fmt.Sprintf("%d", len(methodGraphResult.Proposal.Delta.AddNodes)),
				"degraded":            "false",
			}
			if methodGraphResult.Degraded {
				stopReason = "host-method-graph-fallback-after-format-failure"
				signals["degraded"] = "true"
				signals["degradation_reason"] = methodGraphResult.DegradationReason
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
		requestGraph, graphErr = graph.ApplyMethodProposalWithHostVector(requestGraph, methodGraphResult.Proposal, taskVector, "method-graph", "reflection")
		if graphErr != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "method-graph", graphErr.Error(), false)
		}
		requestGraph, graphErr = graph.CompileMethodPlan(requestGraph, methodGraphResult.Plan, "plan", "precheck", "builder", graph.DefaultMethodGraphPolicy())
		if graphErr != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "method-plan", graphErr.Error(), false)
		}
		if _, err := store.WriteJSON("method-plan.json", methodGraphResult.Plan); err != nil {
			return err
		}
		if _, err := store.WriteJSON("graph-template.json", requestGraph.Template); err != nil {
			return err
		}
		if err := persistPreparationState(requestGraph); err != nil {
			return err
		}
	} else {
		if _, writeErr := store.WriteJSON("method-graph-skipped.json", struct {
			Assurance graph.AssuranceLevel `json:"assurance"`
			Reason    string               `json:"reason"`
		}{Assurance: assurance, Reason: "l2-not-activated"}); writeErr != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "method-graph", writeErr.Error(), false)
		}
		requestGraph, graphErr = advancePreparedGraphNodePersisted(ctx, requestGraph, "method-graph", graph.Skipped, "l2-not-activated", recordPreparationReceipt, persistPreparationState, runJournal, "method-graph-skipped.json")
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
				if _, checkErr := hostResolvedMethodAssurance(taskVector, methodGraphResult.Proposal); checkErr != nil {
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
					contract.NormalizeStrings(append(append([]string{}, capabilityExecution.WritePaths...), capabilityExecution.CreatePaths...)),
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
				if _, writeErr := store.WriteJSON("capability-reference-error.json", struct {
					Error string `json:"error"`
				}{Error: referenceErr.Error()}); writeErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
				}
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
				if _, writeErr := store.Write("pre-reflection-transcript.jsonl", []byte(result.Transcript)); writeErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
				}
			}
			if reflectErr != nil {
				if _, writeErr := store.WriteJSON("pre-reflection-error.json", struct {
					Error string `json:"error"`
				}{Error: reflectErr.Error()}); writeErr != nil {
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
				}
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
		if _, writeErr := store.WriteJSON("reflection-skipped.json", struct {
			Assurance graph.AssuranceLevel `json:"assurance"`
			Reason    string               `json:"reason"`
		}{Assurance: assurance, Reason: "assurance-below-a3"}); writeErr != nil {
			return c.stop(store, budget, contract.StateNeedsHumanReview, "reflection", writeErr.Error(), false)
		}
		requestGraph, graphErr = advancePreparedGraphNodePersisted(ctx, requestGraph, "reflection", graph.Skipped, "assurance-below-a3", recordPreparationReceipt, persistPreparationState, runJournal, "reflection-skipped.json")
	}
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "reflection", graphErr.Error(), false)
	}
	// New experiments may create their first tests. Exact test create paths are
	// trusted verifier targets just like existing test files. A test file named
	// directly by an already-approved static verification command is also a
	// verifier-only candidate when it is new and inside the creation envelope.
	// Non-test creation paths remain unavailable to the verifier.
	verifierTestPaths := append(trustedVerifierTestPaths(discovery.Trusted.ReadPaths), trustedVerifierTestPaths(discovery.Trusted.CreatePaths)...)
	verifierTestPaths = append(verifierTestPaths, verifierTestPathsFromStaticCommands(root, authorityEnvelope, discovery.Commands)...)
	for _, path := range append(append([]string{}, proposal.WritePaths...), proposal.CreatePaths...) {
		verifierTestPaths = append(verifierTestPaths, repositoryIndex.AdjacentTests[filepath.ToSlash(path)]...)
	}
	verifierTestPaths = contract.NormalizeStrings(verifierTestPaths)
	directMechanicalAcceptance := false
	readOnlyRuntimeAcceptance := methodGraphResult != nil && readOnlyRuntimeMechanicalAcceptanceEligible(methodGraphResult.Plan, proposal, len(observationStarts), len(discovery.Commands))
	mechanicalAcceptance := directMechanicalAcceptance || readOnlyRuntimeAcceptance
	var verifierAgent aipruntime.VerifierPort
	manualVerification := len(discovery.Commands) == 0
	if manualVerification {
		verifierAgent = nil
	} else if directMechanicalAcceptance {
		verifierAgent = directMechanicalVerifier{}
	} else if readOnlyRuntimeAcceptance {
		verifierAgent = readOnlyRuntimeMechanicalVerifier{}
	} else {
		verifierAgent = &adapter.ReasonixVerifier{Options: adapter.ReasonixOptions{
			Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "verifier"),
			Budget: budget, Factory: c.Factory,
			// A Verifier must produce a structured, mechanically applicable patch;
			// allow a little more than the short read-only roles, but keep it bounded.
			ModelCallTimeout: verifierModelCallTimeout(assurance),
		}}
	}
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
	var verifierHumanPrerequisite string
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "verifier", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		if manualVerification {
			plan, planSHA, planErr := manualAcceptancePlan(draft)
			if planErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: planErr.Error()}, planErr
			}
			preparedAcceptance = aipruntime.AcceptancePreparationResult{Plan: plan, PlanSHA256: planSHA}
			artifactPath := filepath.Join(store.Dir, "evidence", "verifier", "acceptance-preparation.json")
			artifact, marshalErr := contract.CanonicalJSON(preparedAcceptance)
			if marshalErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: marshalErr.Error()}, marshalErr
			}
			if writeErr := aipruntime.WriteArtifact(artifactPath, artifact); writeErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
			}
			return graph.NodeReceipt{
				NodeID: node.ID, Role: node.Role, Status: graph.Passed,
				StopReason: "manual-acceptance-frozen-for-unverified-candidate",
				Artifacts:  []string{"evidence/verifier/acceptance-preparation.json"},
			}, nil
		}
		var prepareErr error
		preparedAcceptance, prepareErr = aipruntime.PrepareAcceptance(ctx, aipruntime.AcceptancePreparationRequest{
			Intent: draft, Scope: proposal, Workspace: workspace, Commands: discovery.Commands,
			Verifier: verifierAgent, AllowedTestPaths: verifierTestPaths,
			RequireObservation: len(observationStarts) > 0,
			ArtifactsDir:       filepath.Join(store.Dir, "evidence", "verifier"),
			ObservationStarts:  observationStarts, Observers: observers,
		})
		if prepareErr != nil {
			if aipruntime.IsHumanPrerequisiteStop(prepareErr.Error()) {
				verifierHumanPrerequisite = prepareErr.Error()
			}
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: prepareErr.Error()}, prepareErr
		}
		stopReason := "acceptance-plan-and-public-failure-test-frozen"
		if directMechanicalAcceptance {
			stopReason = "host-mechanical-existing-failure-acceptance-frozen"
		} else if readOnlyRuntimeAcceptance {
			stopReason = "host-mechanical-read-only-runtime-acceptance-frozen"
		}
		return graph.NodeReceipt{
			NodeID: node.ID, Role: node.Role, Status: graph.Passed,
			StopReason: stopReason,
			Artifacts:  []string{"evidence/verifier/acceptance-preparation.json"},
		}, nil
	}, recordPreparationReceipt, persistPreparationState, runJournal)
	if graphErr != nil {
		if verifierHumanPrerequisite != "" {
			return c.stop(store, budget, contract.StateNeedsInput, "human-prerequisite", verifierHumanPrerequisite, true)
		}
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
	// A Host-approved read-only runtime probe has no writable product or test
	// surface for a pre-work counterexample. Do not spend an isolated Critic
	// call asking it to manufacture a hidden patch that Host must reject; the
	// probe still runs through Harness and the final Checker.
	if manualVerification {
		requiresAcceptanceReview = false
		acceptanceReviewRoute = "manual-candidate-no-preexisting-oracle"
	} else if readOnlyRuntimeAcceptance {
		requiresAcceptanceReview = false
		acceptanceReviewRoute = "host-read-only-runtime-mechanical-route"
	}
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
	frozenTask, executionContract, _, graphErr := buildGraphArtifacts(draft, acceptance, proposal, requiresReflection)
	if graphErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "graph-compile", graphErr.Error(), false)
	}
	// The fixed shell must remain intact, but L2 may already have inserted
	// audited reflection nodes through graph.ApplyMethodProposal. That is an
	// intentional pre-acceptance template revision, not a task change.
	graphTemplate := requestGraph.Template
	graphInstance, graphErr := graph.FreezeAcceptance(requestGraph, frozenTask, executionContract)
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
	if _, err := store.WriteJSON("frozen-execution-contract.json", executionContract); err != nil {
		return err
	}
	if _, err := store.WriteJSON("graph-template.json", graphTemplate); err != nil {
		return err
	}
	if _, err := store.WriteJSON("graph-instance.json", graphInstance); err != nil {
		return err
	}
	evidenceGraph := graph.NewEvidenceGraph()
	if err := evidenceGraph.Add(graph.Evidence{ID: "frozen-task", Kind: graph.EvidenceFact, Summary: frozenTask.Goal, Source: "aip-harness", Accepted: true}); err != nil {
		return err
	}
	if err := evidenceGraph.Add(graph.Evidence{ID: "graph-compiled", Kind: graph.EvidenceArtifact, Summary: "host-owned execution graph compiled", Source: "aip-harness", Related: []string{"frozen-task"}, Accepted: true}); err != nil {
		return err
	}
	for i, receipt := range preparationReceipts {
		receiptHash, hashErr := graph.HashJSON(receipt)
		if hashErr != nil {
			return hashErr
		}
		if err := evidenceGraph.Add(graph.Evidence{
			ID: fmt.Sprintf("node-preparation-%02d-%s", i+1, receipt.NodeID), Kind: graph.EvidenceArtifact,
			Summary: receipt.NodeID + " completed as " + string(receipt.Status), Source: "graph-runner",
			Related: []string{"graph-compiled"}, Accepted: receipt.Status == graph.Passed || receipt.Status == graph.Skipped,
			Metadata: map[string]string{"receipt_sha256": receiptHash, "stop_reason": receipt.StopReason},
		}); err != nil {
			return err
		}
	}
	if err := evidenceGraph.WriteJSONL(filepath.Join(store.Dir, "evidence", "graph.jsonl")); err != nil {
		return err
	}
	if err := evidenceGraph.WriteProjections(filepath.Join(store.Dir, "evidence", "graph")); err != nil {
		return err
	}

	checkerMode := checkerModeFor(assurance, preparedAcceptance.Plan)
	var checkerAgent aipruntime.CheckPort
	if checkerMode == aipruntime.CheckerModeFreshContext {
		checkerAgent = c.Checker
	}
	if checkerMode == aipruntime.CheckerModeFreshContext && checkerAgent == nil {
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
		for _, artifact := range []struct {
			name  string
			value any
		}{
			{name: "execution-projection.json", value: program},
			{name: "worker-task-view.json", value: taskView},
			{name: "acceptance-bundle.json", value: acceptance},
			{name: "acceptance-plan.json", value: preparedAcceptance.Plan},
			{name: "program-compile-manifest.json", value: canonical},
			{name: "execution-projection-manifest.json", value: projection},
		} {
			if _, writeErr := store.WriteJSON(artifact.name, artifact.value); writeErr != nil {
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: writeErr.Error()}, writeErr
			}
		}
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
	arbitration, arbitrationErr := arbitrateResponsibilities(frozenTask, executionContract, taskVector, assurance, methodGraphResult, taskCapabilityResolution, preferences...)
	if arbitrationErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "context-arbitration", arbitrationErr.Error(), false)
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
	burstPacketsByRole, burstContextByRole, burstErr := burstPackets(collaborationBurst, frozenTask, executionContract, burstContextHashes{L1: arbitration.L1.Hash, L2: arbitration.L2.Hash, L3: arbitration.L3.Hash})
	if burstErr != nil {
		return c.stop(store, budget, contract.StateNeedsHumanReview, "collaboration-burst", burstErr.Error(), false)
	}
	burstRegistry := newBurstAuditRegistry(
		graphInstance,
		frozenTask,
		executionContract,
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
	if methodGraphResult != nil {
		methodPlanContext, methodErr := contract.CanonicalJSON(methodGraphResult.Plan)
		if methodErr != nil {
			return methodErr
		}
		l3DecisionContext = append(l3DecisionContext, []byte("\nMethodPlan (Host-bound; execute L3 packages serially within one candidate attempt):\n")...)
		l3DecisionContext = append(l3DecisionContext, methodPlanContext...)
	}
	l2DecisionContext, arbitrationErr := contract.CanonicalJSON(arbitration.L2)
	if arbitrationErr != nil {
		return arbitrationErr
	}
	l1DecisionContext, arbitrationErr := contract.CanonicalJSON(arbitration.L1)
	if arbitrationErr != nil {
		return arbitrationErr
	}
	if err := evidenceGraph.Add(graph.Evidence{
		ID: "responsibility-contexts", Kind: graph.EvidenceArtifact,
		Summary: "L1, L2 and L3 task-scoped evidence boundaries recorded", Source: "aip-harness",
		Related: []string{"graph-compiled"}, Accepted: true,
	}); err != nil {
		return err
	}
	if err := evidenceGraph.Add(graph.Evidence{
		ID: "context-arbitration", Kind: graph.EvidenceArtifact,
		Summary: "shared AIP memory was assembled into independently hashed L1, L2 and L3 decision contexts", Source: "aip-harness",
		Related: []string{"responsibility-contexts"}, Accepted: true,
		Metadata: map[string]string{"l1_context_hash": arbitration.L1.Hash, "l2_context_hash": arbitration.L2.Hash, "l3_context_hash": arbitration.L3.Hash},
	}); err != nil {
		return err
	}
	if err := evidenceGraph.Add(graph.Evidence{
		ID: "collaboration-burst", Kind: graph.EvidenceArtifact,
		Summary: "Host activated an event-scoped collaboration burst with independent role contexts", Source: "aip-harness",
		Related: []string{"context-arbitration"}, Accepted: true,
		Metadata: map[string]string{"burst_id": collaborationBurst.ID, "template_hash": collaborationBurst.TemplateHash, "expires_after_node": collaborationBurst.ExpiresAfterNode},
	}); err != nil {
		return err
	}
	if err := evidenceGraph.WriteJSONL(filepath.Join(store.Dir, "evidence", "graph.jsonl")); err != nil {
		return err
	}
	if err := evidenceGraph.WriteProjections(filepath.Join(store.Dir, "evidence", "graph")); err != nil {
		return err
	}
	if len(preparationReceipts) > 0 {
		receipt := preparationReceipts[len(preparationReceipts)-1]
		if receipt.NodeID == "plan" {
			receiptHash, hashErr := graph.HashJSON(receipt)
			if hashErr != nil {
				return hashErr
			}
			if err := evidenceGraph.Add(graph.Evidence{
				ID: "node-plan", Kind: graph.EvidenceArtifact,
				Summary: "plan completed as " + string(receipt.Status), Source: "graph-runner",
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
		AuthorityEnvelope: authorityEnvelopeForWorkspace(authorityEnvelope, workspace),
		AuthorizeAction:   aipActionAuthorizer(req.Interactive, req.Ask),
		Workspace:         workspace, Commands: discovery.Commands, DynamicExecutables: dynamicExecutables, Worker: selectedWorker, Checker: checkerAgent, CheckerMode: checkerMode,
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
	executionRequest.Research = researchContext
	var deliveryForecast *reflection.ModelForecast
	if preReflection != nil {
		deliveryForecast = &preReflection.Report.Forecast
	}
	deliveryPolicy := deliveryPolicyForTask(interactionPolicy, assurance, mechanicalAcceptance, workerScope)
	deliveryContext := buildL1DeliveryContext(frozenTask, workerScope, deliveryForecast, deliveryPolicy)
	coupledRoles := coupledRolePorts{WorkspaceRoot: workspace.Root, L2Context: string(l2DecisionContext), L1Context: string(l1DecisionContext), DeliveryContext: deliveryContext, Interactive: req.Interactive, Ask: req.Ask, MethodTask: frozenTask, MethodContext: string(l2DecisionContext)}
	if methodGraphResult != nil {
		coupledRoles.MethodPlan = methodGraphResult.Plan
	}
	// Scripted fixtures validate host control flow without pretending a model
	// produced a real role judgment. Real Reasonix runs use fresh sessions of
	// the same configured model for L2 Critic, L1 arbitration, and L1 delivery.
	configureCoupledRolePorts(c, store, budget, req.Runtime, &coupledRoles)
	if err := persistExecutionResumeManifest(store, graphInstance, executionRequest, deliveryContext, frozenTask, inspection.Snapshot.SHA256, canonical, assurance, coupledRoles); err != nil {
		return err
	}
	return s.runExecutionGraph(ctx, executionRunInput{
		Request: req, Store: store, Budget: budget, Graph: graphInstance, Journal: runJournal,
		ExecutionRequest: executionRequest, Roles: coupledRoles, DeliveryContext: deliveryContext, Evidence: evidenceGraph,
		Worker: selectedWorker, TaskView: taskView, FrozenTask: frozenTask,
		RepositoryHash: inspection.Snapshot.SHA256, Canonical: canonical, Workspace: workspace,
		Commands: discovery.Commands, Assurance: assurance, RecordBurstReceipt: recordBurstReceipt,
	})
}

// hostResolvedMethodAssurance is the only assurance authority after a Method
// Graph proposal enters the host. The model vector remains an auditable
// explanation, but cannot invalidate the host's bounded resolution later in
// the same graph.
func hostResolvedMethodAssurance(hostVector graph.TaskVector, proposal graph.MethodGraphProposal) (graph.AssuranceLevel, error) {
	return hostVector.ResolveAssurance(proposal.Assurance)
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

func (c *Coordinator) toolchainsDir(root string) string {
	if configured := strings.TrimSpace(c.ToolchainsDir); configured != "" {
		return configured
	}
	if configured := strings.TrimSpace(os.Getenv("AIP_TOOLCHAINS_HOME")); configured != "" {
		return configured
	}
	if current, err := filepath.Abs(strings.TrimSpace(root)); err == nil {
		for {
			candidate := filepath.Join(current, ".toolchains")
			if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
				return candidate
			}
			parent := filepath.Dir(current)
			if parent == current {
				break
			}
			current = parent
		}
	}
	return filepath.Join(filepath.Dir(root), ".toolchains")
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

func (c *Coordinator) worker(store *aipruntime.SessionStore, budget *adapter.BudgetMeter, runtimePort control.RuntimePort) (aipruntime.Worker, error) {
	if c.Worker != nil {
		return c.Worker, nil
	}
	kind := strings.ToLower(strings.TrimSpace(c.WorkerKind))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(os.Getenv("AIP_WORKER")))
	}
	switch kind {
	case "", "reasonix":
		return &adapter.ReasonixWorker{Options: adapter.ReasonixOptions{
			Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "builder"),
			Budget: budget, Factory: c.Factory, Runtime: runtimePort,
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
	if err := store.UpdateBudget(budget.Status()); err != nil {
		return err
	}
	c.setStatus(state, stage, "", needsInput, budget)
	return nil
}

func (c *Coordinator) projectGraphState(store *aipruntime.SessionStore, budget *adapter.BudgetMeter, state contract.State, stage, eventType, detail string) error {
	if err := store.ProjectState(state, eventType, "", detail); err != nil {
		return err
	}
	if err := store.UpdateBudget(budget.Status()); err != nil {
		return err
	}
	c.setStatus(state, stage, "", false, budget)
	return nil
}

func (c *Coordinator) block(
	store *aipruntime.SessionStore,
	budget *adapter.BudgetMeter,
	state contract.State,
	stage, reason string,
	needsInput bool,
	delivery contract.DeliveryState,
	verification contract.VerificationState,
) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "run-blocked"
	}
	return errors.Join(errors.New("AIP blocked: "+reason), c.projectBlocked(store, budget, state, stage, reason, needsInput, delivery, verification))
}

// projectBlocked persists a resumable AIP state without manufacturing a
// terminal error. Callers that are themselves stopping add the public blocked
// sentinel via block; synchronous user-decision boundaries can project first
// and continue within the same Turn.
func (c *Coordinator) projectBlocked(
	store *aipruntime.SessionStore,
	budget *adapter.BudgetMeter,
	state contract.State,
	stage, reason string,
	needsInput bool,
	delivery contract.DeliveryState,
	verification contract.VerificationState,
) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "run-blocked"
	}
	var errs []error
	if store.Status.State != state && aipruntime.CanTransition(store.Status.State, state) {
		if err := store.Transition(state, stage+".blocked", "", reason); err != nil {
			errs = append(errs, fmt.Errorf("persist blocked transition: %w", err))
		}
	} else if err := store.Record(stage+".blocked", "", reason); err != nil {
		errs = append(errs, fmt.Errorf("persist blocked event: %w", err))
	}
	if err := store.UpdateBudget(budget.Status()); err != nil {
		errs = append(errs, fmt.Errorf("persist blocked budget: %w", err))
	}
	if err := store.UpdateResult(stage, reason, "", "", 0); err != nil {
		errs = append(errs, fmt.Errorf("persist blocked result: %w", err))
	}
	c.setStatusWithAxes(state, stage, reason, needsInput, budget, runStatusAxes{
		Run:          contract.RunStateBlocked,
		Delivery:     delivery,
		Verification: verification,
	})
	return errors.Join(errs...)
}

func (c *Coordinator) stop(store *aipruntime.SessionStore, budget *adapter.BudgetMeter, state contract.State, stage, reason string, needsInput bool) error {
	axes := runStatusAxes{
		Run:          contract.RunStateFailed,
		Delivery:     contract.DeliveryStateNone,
		Verification: contract.VerificationStateUnverified,
	}
	return c.stopWithAxes(store, budget, state, stage, reason, needsInput, axes)
}

func (c *Coordinator) stopWithAxes(store *aipruntime.SessionStore, budget *adapter.BudgetMeter, state contract.State, stage, reason string, needsInput bool, axes runStatusAxes) error {
	reason = normalizeTerminalStopReason(reason)
	errs := []error{errors.New("AIP stopped: " + reason)}
	if store.Status.State != state && aipruntime.CanTransition(store.Status.State, state) {
		if err := store.Transition(state, stage+".stopped", "", reason); err != nil {
			errs = append(errs, fmt.Errorf("persist stopped transition: %w", err))
		}
	} else {
		if err := store.Record(stage+".stopped", "", reason); err != nil {
			errs = append(errs, fmt.Errorf("persist stopped event: %w", err))
		}
	}
	if err := store.UpdateBudget(budget.Status()); err != nil {
		errs = append(errs, fmt.Errorf("persist stopped budget: %w", err))
	}
	if err := store.UpdateResult(stage, reason, "", "", 0); err != nil {
		errs = append(errs, fmt.Errorf("persist stopped result: %w", err))
	}
	if axes.Run == "" {
		axes.Run = contract.RunStateFailed
	}
	if axes.Delivery == "" {
		axes.Delivery = contract.DeliveryStateNone
	}
	if axes.Verification == "" {
		axes.Verification = contract.VerificationStateUnverified
	}
	if reason == "user-cancelled" {
		axes.Run = contract.RunStateCancelled
	} else if needsInput || state == contract.StateNeedsInput || aipruntime.IsHumanPrerequisiteStop(reason) {
		axes.Run = contract.RunStateBlocked
	}
	c.setStatusWithAxes(state, stage, reason, needsInput, budget, axes)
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
				if recordErr := store.Record("l1.delivery.terminal", filepath.Base(evidencePath), reason); recordErr != nil {
					errs = append(errs, fmt.Errorf("persist terminal delivery event: %w", recordErr))
				} else {
					c.emitL1DeliveryReport(report)
				}
			} else {
				errs = append(errs, fmt.Errorf("persist terminal delivery report: %w", reportErr))
			}
		} else {
			errs = append(errs, fmt.Errorf("persist terminal stop evidence: %w", evidenceErr))
		}
	} else if statErr != nil {
		errs = append(errs, fmt.Errorf("inspect terminal delivery report: %w", statErr))
	}
	return errors.Join(errs...)
}

func normalizeTerminalStopReason(reason string) string {
	normalized := strings.ToLower(strings.TrimSpace(reason))
	if normalized == "context canceled" || normalized == "context cancelled" {
		return "user-cancelled"
	}
	return strings.TrimSpace(reason)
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
	return store.UpdateBudget(budget.Status())
}

func alignmentEvidence(inspection aipruntime.ProjectInspection, _ string) []string {
	// Metadata-only inspection deliberately has no content-derived scope. L1
	// receives a bounded repository manifest; L2 later proposes exact paths and
	// the Host validates them against the AuthorityEnvelope.
	if !inspection.MetadataOnly {
		if discovery, err := aipruntime.DeriveScope(inspection, ""); err == nil {
			return discovery.EvidencePaths
		}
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
