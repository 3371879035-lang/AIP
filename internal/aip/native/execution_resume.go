package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/control"
)

const executionResumeVersion = "aip.execution-resume/v1"

// durableExecutionRequest contains only Host-owned values. Runtime ports,
// callbacks and tool registries are deliberately reconstructed when the Run is
// resumed, so a checkpoint cannot revive stale process authority.
type durableExecutionRequest struct {
	Brief                    contract.IdeaBrief               `json:"brief"`
	Intent                   contract.IntentDraft             `json:"intent"`
	Acceptance               contract.AcceptanceBundle        `json:"acceptance"`
	AcceptancePlan           *contract.AcceptancePlan         `json:"acceptance_plan,omitempty"`
	FrozenPublicPatch        []byte                           `json:"frozen_public_patch,omitempty"`
	FrozenBaseline           []aipruntime.CommandResult       `json:"frozen_baseline,omitempty"`
	FrozenTestPaths          []string                         `json:"frozen_test_paths,omitempty"`
	Program                  contract.Program                 `json:"program"`
	TaskView                 aipruntime.WorkerTaskView        `json:"task_view"`
	DecisionContext          string                           `json:"decision_context,omitempty"`
	Research                 []reflection.ResearchRecord      `json:"research,omitempty"`
	Scope                    contract.ScopeProposal           `json:"scope"`
	AcceptanceScope          contract.ScopeProposal           `json:"acceptance_scope"`
	AuthorityScope           contract.ScopeProposal           `json:"authority_scope"`
	AuthorityEnvelope        contract.AuthorityEnvelope       `json:"authority_envelope"`
	Workspace                aipruntime.Workspace             `json:"workspace"`
	Commands                 []aipruntime.CommandSpec         `json:"commands"`
	DynamicExecutables       []string                         `json:"dynamic_executables,omitempty"`
	CheckerMode              aipruntime.CheckerMode           `json:"checker_mode"`
	HiddenOverlay            aipruntime.FrozenHiddenOverlay   `json:"hidden_overlay"`
	HiddenPatch              []byte                           `json:"hidden_patch,omitempty"`
	Complexity               contract.ComplexityLevel         `json:"complexity"`
	CheckerSessionID         string                           `json:"checker_session_id"`
	ObservationStarts        map[string]observation.StartSpec `json:"observation_starts,omitempty"`
	ObserveLive              bool                             `json:"observe_live"`
	RequireManualDelivery    bool                             `json:"require_manual_delivery"`
	OutcomeReviewRequired    bool                             `json:"outcome_review_required"`
	AcceptanceCriticDeferred bool                             `json:"acceptance_critic_deferred"`
}

type executionResumeManifest struct {
	Version         string                  `json:"version"`
	RunID           string                  `json:"run_id"`
	ExecutionHash   string                  `json:"execution_hash"`
	Execution       durableExecutionRequest `json:"execution"`
	DeliveryContext graph.L1DeliveryContext `json:"delivery_context"`
	FrozenTask      graph.FrozenTask        `json:"frozen_task"`
	RepositoryHash  string                  `json:"repository_hash"`
	Canonical       semantic.CompileResult  `json:"canonical"`
	Assurance       graph.AssuranceLevel    `json:"assurance"`
	L1Context       string                  `json:"l1_context,omitempty"`
	L2Context       string                  `json:"l2_context,omitempty"`
	MethodPlan      graph.MethodPlan        `json:"method_plan"`
	CreatedAt       string                  `json:"created_at"`
}

type executionRunInput struct {
	Request            control.AIPRunRequest
	Store              *aipruntime.SessionStore
	Budget             *adapter.BudgetMeter
	Graph              graph.GraphInstance
	Journal            *graph.FileRunJournal
	ExecutionRequest   aipruntime.ExecutionRequest
	Roles              coupledRolePorts
	DeliveryContext    graph.L1DeliveryContext
	Evidence           *graph.EvidenceGraph
	Worker             aipruntime.Worker
	TaskView           aipruntime.WorkerTaskView
	FrozenTask         graph.FrozenTask
	RepositoryHash     string
	Canonical          semantic.CompileResult
	Workspace          aipruntime.Workspace
	Commands           []aipruntime.CommandSpec
	Assurance          graph.AssuranceLevel
	RecordBurstReceipt func(string, graph.NodeReceipt, string, int, bool) error
	ResumeSnapshot     *graph.RunSnapshot
}

func durableExecutionRequestFrom(request aipruntime.ExecutionRequest) durableExecutionRequest {
	return durableExecutionRequest{
		Brief: request.Brief, Intent: request.Intent, Acceptance: request.Acceptance, AcceptancePlan: request.AcceptancePlan,
		FrozenPublicPatch: append([]byte(nil), request.FrozenPublicPatch...), FrozenBaseline: append([]aipruntime.CommandResult(nil), request.FrozenBaseline...),
		FrozenTestPaths: append([]string(nil), request.FrozenTestPaths...), Program: request.Program, TaskView: request.TaskView,
		DecisionContext: request.DecisionContext, Research: append([]reflection.ResearchRecord(nil), request.Research...),
		Scope: request.Scope, AcceptanceScope: request.AcceptanceScope, AuthorityScope: request.AuthorityScope,
		AuthorityEnvelope: contract.NormalizeAuthorityEnvelope(request.AuthorityEnvelope), Workspace: request.Workspace,
		Commands: append([]aipruntime.CommandSpec(nil), request.Commands...), DynamicExecutables: append([]string(nil), request.DynamicExecutables...),
		CheckerMode: request.CheckerMode, HiddenOverlay: request.HiddenOverlay, HiddenPatch: append([]byte(nil), request.HiddenOverlay.Patch...),
		Complexity: request.Complexity, CheckerSessionID: request.CheckerSessionID,
		ObservationStarts: request.ObservationStarts, ObserveLive: request.ObserveLive,
		RequireManualDelivery: request.RequireManualDelivery, OutcomeReviewRequired: request.OutcomeReviewRequired,
		AcceptanceCriticDeferred: request.AcceptanceCriticDeferred,
	}
}

func (value durableExecutionRequest) restore(store *aipruntime.SessionStore, budget *adapter.BudgetMeter) aipruntime.ExecutionRequest {
	hidden := value.HiddenOverlay
	hidden.Patch = append([]byte(nil), value.HiddenPatch...)
	return aipruntime.ExecutionRequest{
		Brief: value.Brief, Intent: value.Intent, Acceptance: value.Acceptance, AcceptancePlan: value.AcceptancePlan,
		FrozenPublicPatch: append([]byte(nil), value.FrozenPublicPatch...), FrozenBaseline: append([]aipruntime.CommandResult(nil), value.FrozenBaseline...),
		FrozenTestPaths: append([]string(nil), value.FrozenTestPaths...), Program: value.Program, TaskView: value.TaskView,
		DecisionContext: value.DecisionContext, Research: append([]reflection.ResearchRecord(nil), value.Research...),
		Scope: value.Scope, AcceptanceScope: value.AcceptanceScope, AuthorityScope: value.AuthorityScope,
		AuthorityEnvelope: contract.NormalizeAuthorityEnvelope(value.AuthorityEnvelope), Workspace: value.Workspace,
		Commands: append([]aipruntime.CommandSpec(nil), value.Commands...), DynamicExecutables: append([]string(nil), value.DynamicExecutables...),
		CheckerMode: value.CheckerMode, HiddenOverlay: hidden, Complexity: value.Complexity,
		CheckerSessionID: value.CheckerSessionID, Budget: budget, ArtifactsDir: filepath.Join(store.Dir, "evidence"),
		ObservationStarts: value.ObservationStarts, ObserveLive: value.ObserveLive,
		RequireManualDelivery: value.RequireManualDelivery, OutcomeReviewRequired: value.OutcomeReviewRequired,
		AcceptanceCriticDeferred: value.AcceptanceCriticDeferred,
	}
}

func persistExecutionResumeManifest(store *aipruntime.SessionStore, instance graph.GraphInstance, request aipruntime.ExecutionRequest, deliveryContext graph.L1DeliveryContext, frozenTask graph.FrozenTask, repositoryHash string, canonical semantic.CompileResult, assurance graph.AssuranceLevel, roles coupledRolePorts) error {
	manifest := executionResumeManifest{
		Version: executionResumeVersion, RunID: store.Status.SessionID, ExecutionHash: instance.ExecutionHash,
		Execution: durableExecutionRequestFrom(request), DeliveryContext: deliveryContext, FrozenTask: frozenTask,
		RepositoryHash: repositoryHash, Canonical: canonical, Assurance: assurance,
		L1Context: roles.L1Context, L2Context: roles.L2Context, MethodPlan: roles.MethodPlan,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	_, err := store.WriteJSON(executionResumeArtifact, manifest)
	return err
}

func loadExecutionResumeManifest(store *aipruntime.SessionStore, snapshot graph.RunSnapshot) (executionResumeManifest, error) {
	var manifest executionResumeManifest
	if err := readRunJSON(store.Dir, executionResumeArtifact, &manifest); err != nil {
		return manifest, err
	}
	if manifest.Version != executionResumeVersion || manifest.RunID != store.Status.SessionID {
		return manifest, errors.New("execution resume manifest does not belong to this AIP Run")
	}
	if strings.TrimSpace(manifest.ExecutionHash) == "" || manifest.ExecutionHash != snapshot.Graph.ExecutionHash {
		return manifest, errors.New("execution resume manifest does not match the committed graph revision")
	}
	if strings.TrimSpace(manifest.Execution.Workspace.Root) == "" || strings.TrimSpace(manifest.Execution.TaskView.ProgramID) == "" {
		return manifest, errors.New("execution resume manifest is incomplete")
	}
	if !sameFilesystemPath(manifest.Execution.AuthorityEnvelope.ProjectRoot, store.Status.ProjectRoot) {
		return manifest, errors.New("execution resume Authority does not match the Run workspace")
	}
	if _, err := os.Stat(manifest.Execution.Workspace.Root); err != nil {
		return manifest, fmt.Errorf("resumable isolated workspace is unavailable: %w", err)
	}
	return manifest, nil
}

func (s RunSupervisor) resumeExecution(ctx context.Context, intake runIntakeResult) error {
	if intake.ExecutionResume == nil {
		return errors.New("execution resume requires a committed graph snapshot")
	}
	c := s.Coordinator
	manifest, err := loadExecutionResumeManifest(intake.Store, *intake.ExecutionResume)
	if err != nil {
		return c.block(intake.Store, intake.Budget, contract.StateNeedsHumanReview, "resume", err.Error(), false, contract.DeliveryStateCandidate, contract.VerificationStateUnverified)
	}
	executionRequest := manifest.Execution.restore(intake.Store, intake.Budget)
	worker, err := c.worker(intake.Store, intake.Budget, intake.Request.Runtime)
	if err != nil {
		return err
	}
	executionRequest.Worker = worker
	executionRequest.AuthorizeAction = aipActionAuthorizer(intake.Request.Interactive, intake.Request.Ask)
	executionRequest.Checker = resumedChecker(c, intake.Store, intake.Budget, executionRequest.CheckerMode, manifest.Assurance)
	starts, observers, err := c.runtimeObservationBackends(intake.Root, intake.OriginalRawInput)
	if err != nil {
		return c.block(intake.Store, intake.Budget, contract.StateNeedsInput, "resume", err.Error(), true, contract.DeliveryStateCandidate, contract.VerificationStateUnverified)
	}
	if !sameObservationStarts(starts, executionRequest.ObservationStarts) {
		return c.block(intake.Store, intake.Budget, contract.StateNeedsInput, "resume", "runtime observation capabilities changed while the Run was paused", true, contract.DeliveryStateCandidate, contract.VerificationStateUnverified)
	}
	executionRequest.Observers = observers
	evidence, err := openEvidenceGraph(filepath.Join(intake.Store.Dir, "evidence", "graph.jsonl"))
	if err != nil {
		return c.block(intake.Store, intake.Budget, contract.StateNeedsHumanReview, "resume", err.Error(), false, contract.DeliveryStateCandidate, contract.VerificationStateUnverified)
	}
	roles := resumedCoupledRoles(c, intake, manifest)
	return s.runExecutionGraph(ctx, executionRunInput{
		Request: intake.Request, Store: intake.Store, Budget: intake.Budget, Graph: intake.Graph, Journal: intake.Journal,
		ExecutionRequest: executionRequest, Roles: roles, DeliveryContext: manifest.DeliveryContext, Evidence: evidence,
		Worker: worker, TaskView: executionRequest.TaskView, FrozenTask: manifest.FrozenTask,
		RepositoryHash: manifest.RepositoryHash, Canonical: manifest.Canonical, Workspace: executionRequest.Workspace,
		Commands: executionRequest.Commands, Assurance: manifest.Assurance, ResumeSnapshot: intake.ExecutionResume,
	})
}

func resumedChecker(c *Coordinator, store *aipruntime.SessionStore, budget *adapter.BudgetMeter, mode aipruntime.CheckerMode, assurance graph.AssuranceLevel) aipruntime.CheckPort {
	if mode != aipruntime.CheckerModeFreshContext {
		return nil
	}
	if c.Checker != nil {
		return c.Checker
	}
	return &adapter.ReasonixChecker{Options: adapter.ReasonixOptions{
		Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(store.Dir, "checker"),
		Budget: budget, Factory: c.Factory, ModelCallTimeout: checkerModelCallTimeout(assurance),
	}}
}

func resumedCoupledRoles(c *Coordinator, intake runIntakeResult, manifest executionResumeManifest) coupledRolePorts {
	roles := coupledRolePorts{
		WorkspaceRoot: manifest.Execution.Workspace.Root, L2Context: manifest.L2Context, L1Context: manifest.L1Context,
		DeliveryContext: manifest.DeliveryContext, Interactive: intake.Request.Interactive, Ask: intake.Request.Ask,
		MethodTask: manifest.FrozenTask, MethodPlan: manifest.MethodPlan, MethodContext: manifest.L2Context,
	}
	configureCoupledRolePorts(c, intake.Store, intake.Budget, intake.Request.Runtime, &roles)
	return roles
}

func configureCoupledRolePorts(c *Coordinator, store *aipruntime.SessionStore, budget *adapter.BudgetMeter, runtimePort control.RuntimePort, roles *coupledRolePorts) {
	if strings.TrimSpace(c.SyntheticProvider) != "" {
		roles.MethodWork = syntheticMethodWorkRunner{}
		return
	}
	options := adapter.ReasonixOptions{Model: c.Model, MaxSteps: c.MaxSteps, Budget: budget, Factory: c.Factory, Runtime: runtimePort}
	roles.OutcomeCritic = &adapter.ReasonixOutcomeCritic{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, SessionDir: adapter.SessionDir(store.Dir, "l2-outcome-critic"), ModelCallTimeout: complexReflectionModelCallTimeout}}
	roles.L2Replanner = &adapter.ReasonixL2Replanner{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, SessionDir: adapter.SessionDir(store.Dir, "l2-replan"), ModelCallTimeout: complexReflectionModelCallTimeout}}
	roles.OutcomeResearch = &adapter.ReasonixOutcomeResearcher{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, SessionDir: adapter.SessionDir(store.Dir, "outcome-research")}}
	roles.L1Arbiter = &adapter.ReasonixL1Arbiter{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, Runtime: options.Runtime, SessionDir: adapter.SessionDir(store.Dir, "l1-arbiter"), ModelCallTimeout: l1ArbitrationModelCallTimeout}}
	roles.L1Delivery = &adapter.ReasonixL1DeliveryReporter{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, Runtime: options.Runtime, SessionDir: adapter.SessionDir(store.Dir, "l1-delivery"), ModelCallTimeout: l1DeliveryModelCallTimeout}, Context: roles.DeliveryContext}
	roles.MethodWork = &adapter.ReasonixMethodWorkRunner{Options: adapter.ReasonixOptions{Model: options.Model, MaxSteps: options.MaxSteps, Budget: options.Budget, Factory: options.Factory, SessionDir: adapter.SessionDir(store.Dir, "method-work")}}
}

func sameObservationStarts(left, right map[string]observation.StartSpec) bool {
	leftHash, leftErr := contract.SHA256(left)
	rightHash, rightErr := contract.SHA256(right)
	return leftErr == nil && rightErr == nil && leftHash == rightHash
}

func openEvidenceGraph(path string) (*graph.EvidenceGraph, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open AIP evidence registry: %w", err)
	}
	defer file.Close()
	evidence, err := graph.ReadJSONL(file)
	if err != nil {
		return nil, fmt.Errorf("restore AIP evidence registry: %w", err)
	}
	return evidence, nil
}

func (s RunSupervisor) runExecutionGraph(ctx context.Context, input executionRunInput) error {
	c := s.Coordinator
	graphExecutor := newRunNodeExecutor(input.ExecutionRequest, input.Roles)
	defer graphExecutor.Close()
	executorRegistry := graph.NewExecutorRegistry()
	executorRegistry.SetFallback(graphExecutor)
	executionReceiptSequence, lastExecutionReceipt := existingExecutionReceipts(input.Store.Dir)
	var executionReceiptMu sync.Mutex
	instance := input.Graph
	runner := graph.Runner{
		Executor: executorRegistry, Journal: input.Journal, Snapshot: graphExecutor.runSnapshot, BeforeExecute: graphExecutor.PrepareNode,
		OnReceipt: func(receipt graph.NodeReceipt) error {
			executionReceiptMu.Lock()
			defer executionReceiptMu.Unlock()
			lastExecutionReceipt = receipt
			executionReceiptSequence++
			path := fmt.Sprintf("graph-receipt-execution-%02d-%s.json", executionReceiptSequence, receipt.NodeID)
			if _, err := input.Store.WriteJSON(path, receipt); err != nil {
				return err
			}
			if _, err := input.Store.WriteJSON("graph-receipt-"+receipt.NodeID+".json", receipt); err != nil {
				return err
			}
			checkerFailure := graphExecutor.publication.CheckerVerdict != "" && !checkerVerdictPassesGate(graphExecutor.publication.CheckerVerdict)
			if input.RecordBurstReceipt != nil {
				if err := input.RecordBurstReceipt(receipt.NodeID, receipt, graphExecutor.BurstSessionID(receipt.NodeID), graphExecutor.publication.Attempt, checkerFailure); err != nil {
					return err
				}
			}
			if artifact := graphExecutor.CoupledArtifact(receipt.NodeID); artifact != nil {
				if _, err := input.Store.WriteJSON(receipt.NodeID+".json", artifact); err != nil {
					return err
				}
			}
			if err := input.Store.Record("graph.node."+string(receipt.Status), path, receipt.StopReason); err != nil {
				return err
			}
			receiptHash, err := graph.HashJSON(receipt)
			if err != nil {
				return err
			}
			if err := input.Evidence.Add(graph.Evidence{
				ID: fmt.Sprintf("node-execution-%02d-%s", executionReceiptSequence, receipt.NodeID), Kind: graph.EvidenceArtifact,
				Summary: receipt.NodeID + " completed as " + string(receipt.Status), Source: "graph-runner",
				Related: []string{"graph-compiled"}, Accepted: receipt.Status == graph.Passed,
				Metadata: map[string]string{"receipt_sha256": receiptHash, "stop_reason": receipt.StopReason},
			}); err != nil {
				return err
			}
			if err := input.Evidence.WriteJSONL(filepath.Join(input.Store.Dir, "evidence", "graph.jsonl")); err != nil {
				return err
			}
			if err := input.Evidence.WriteProjections(filepath.Join(input.Store.Dir, "evidence", "graph")); err != nil {
				return err
			}
			switch receipt.NodeID {
			case "precheck":
				return c.projectGraphState(input.Store, input.Budget, contract.StatePrecheck, "precheck", "graph.precheck.completed", receipt.StopReason)
			case "builder":
				return c.projectGraphState(input.Store, input.Budget, contract.StateExecuting, "executing", "graph.builder.completed", receipt.StopReason)
			case "harness":
				return c.projectGraphState(input.Store, input.Budget, contract.StateVerifying, "verifying", "graph.harness.completed", receipt.StopReason)
			case "checker":
				return c.projectGraphState(input.Store, input.Budget, contract.StatePostcheck, "postcheck", "graph.checker.completed", receipt.StopReason)
			}
			return nil
		},
		OnState: func(state graph.GraphInstance) error {
			_, err := input.Store.WriteJSON("graph-state.json", state)
			return err
		},
	}
	if input.ResumeSnapshot != nil {
		commit, err := input.Journal.Load(ctx)
		if err != nil {
			return c.stop(input.Store, input.Budget, contract.StateNeedsHumanReview, "resume", err.Error(), false)
		}
		if err := graphExecutor.RestoreRunSnapshot(commit.Snapshot); err != nil {
			return c.stop(input.Store, input.Budget, contract.StateNeedsHumanReview, "resume", err.Error(), false)
		}
		resumed, err := runner.Resume(ctx, input.Graph)
		if err != nil {
			return c.stop(input.Store, input.Budget, contract.StateNeedsHumanReview, "resume", err.Error(), false)
		}
		if resumed.StateHash != commit.Snapshot.StateHash {
			if err := graphExecutor.RestoreRunSnapshot(resumed); err != nil {
				return c.stop(input.Store, input.Budget, contract.StateNeedsHumanReview, "resume", err.Error(), false)
			}
		}
		instance = resumed.Graph
		if err := input.Store.Record("run.resume.restored", executionResumeArtifact, "GraphRunner checkpoint restored"); err != nil {
			return err
		}
	} else {
		snapshot, err := graphExecutor.runSnapshot(instance)
		if err != nil {
			return err
		}
		if _, err := input.Journal.Commit(ctx, snapshot, nil); err != nil {
			return fmt.Errorf("persist initial execution checkpoint: %w", err)
		}
	}

	workerStarted := time.Now().UTC()
	finalGraph, runErr := runner.Run(ctx, instance)
	if runErr != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		graphExecutor.stopAndCapture(stopCtx)
		cancel()
	}
	result := graphExecutor.result
	return (RunFinalizer{Coordinator: c}).Finalize(runFinalization{
		Context: ctx, Request: input.Request, Store: input.Store, Budget: input.Budget, ExecutionRequest: input.ExecutionRequest,
		Result: result, FinalGraph: finalGraph, LastReceipt: lastExecutionReceipt, RunError: runErr,
		DeliveryContext: input.DeliveryContext, Executor: graphExecutor, Evidence: input.Evidence,
		Worker: input.Worker, TaskView: input.TaskView, WorkerStarted: workerStarted, FrozenTask: input.FrozenTask,
		RepositoryHash: input.RepositoryHash, Canonical: input.Canonical, Workspace: input.Workspace, Commands: input.Commands,
		Assurance: input.Assurance,
	})
}

func existingExecutionReceipts(dir string) (int, graph.NodeReceipt) {
	paths, _ := filepath.Glob(filepath.Join(dir, "graph-receipt-execution-*.json"))
	sort.Strings(paths)
	var last graph.NodeReceipt
	if len(paths) > 0 {
		_ = readRunJSON(dir, filepath.Base(paths[len(paths)-1]), &last)
	}
	return len(paths), last
}
