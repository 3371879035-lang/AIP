package native

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/control"
)

type runFinalization struct {
	Context          context.Context
	Request          control.AIPRunRequest
	Store            *aipruntime.SessionStore
	Budget           *adapter.BudgetMeter
	ExecutionRequest aipruntime.ExecutionRequest
	Result           aipruntime.ExecutionResult
	FinalGraph       graph.GraphInstance
	LastReceipt      graph.NodeReceipt
	RunError         error
	DeliveryContext  graph.L1DeliveryContext
	Executor         *runNodeExecutor
	Evidence         *graph.EvidenceGraph
	Worker           aipruntime.Worker
	TaskView         aipruntime.WorkerTaskView
	WorkerStarted    time.Time
	FrozenTask       graph.FrozenTask
	RepositoryHash   string
	Canonical        semantic.CompileResult
	Workspace        aipruntime.Workspace
	Commands         []aipruntime.CommandSpec
	Assurance        graph.AssuranceLevel
}

type RunFinalizer struct {
	Coordinator *Coordinator
}

func verifiedNoSourceResult(result aipruntime.ExecutionResult) bool {
	return result.NoSourceChanges && len(result.FinalDiff) == 0 && result.FinalSHA256 == "" && executionFullyVerified(result)
}

func requiresUserDeliveryAcceptance(assurance graph.AssuranceLevel) bool {
	return assurance == graph.AssuranceA4
}

func executionDeliveryState(result aipruntime.ExecutionResult) contract.DeliveryState {
	if len(result.FinalDiff) > 0 || result.FinalSHA256 != "" || len(result.CandidateCheckpoints) > 0 {
		return contract.DeliveryStateCandidate
	}
	return contract.DeliveryStateNone
}

func executionVerificationState(result aipruntime.ExecutionResult) contract.VerificationState {
	if executionFullyVerified(result) {
		return contract.VerificationStateVerified
	}
	if result.Receipt.HarnessVerified || hasPartialVerificationEvidence(result) {
		return contract.VerificationStatePartiallyVerified
	}
	return contract.VerificationStateUnverified
}

func executionFullyVerified(result aipruntime.ExecutionResult) bool {
	return result.Receipt.HarnessVerified && checkerPassed(result)
}

func hasPartialVerificationEvidence(result aipruntime.ExecutionResult) bool {
	for _, attempt := range result.Attempts {
		if !attempt.ScopeValid {
			continue
		}
		for _, command := range attempt.Commands {
			if command.ExitCode == 0 && !command.TimedOut {
				return true
			}
		}
		for _, receipt := range attempt.Observations {
			if receipt.Passed {
				return true
			}
		}
	}
	return false
}

func resumableExecutionState(state contract.State) bool {
	switch state {
	case contract.StateNeedsInput, contract.StateRepair, contract.StateVerifying, contract.StateNeedsHumanReview:
		return true
	default:
		return false
	}
}

const isolatedDeliveryNotice = "交付状态：以上修改已在隔离工作区完成验证，源项目尚未写回。"

func (f RunFinalizer) Finalize(input runFinalization) error {
	c := f.Coordinator
	result := finalizeGraphFailure(input.ExecutionRequest, input.Result, input.FinalGraph, input.LastReceipt, input.RunError)
	writeTerminalDelivery := func() error {
		repairScope := graph.RepairScope("")
		if assessment := input.Executor.critic.Assessment; assessment != nil {
			repairScope = assessment.RepairScope
		}
		report := buildTerminalL1DeliveryReport(input.DeliveryContext, result, input.Executor.publication, input.FinalGraph, input.LastReceipt, input.RunError, repairScope)
		input.Executor.delivery = report
		if _, err := input.Store.WriteJSON("l1-terminal-delivery-report.json", report); err != nil {
			return err
		}
		if err := input.Store.Record("l1.delivery.terminal", "l1-terminal-delivery-report.json", result.StopReason); err != nil {
			return err
		}
		reportHash, err := graph.HashJSON(report)
		if err != nil {
			return err
		}
		if err := input.Evidence.Add(graph.Evidence{
			ID: "l1-terminal-delivery", Kind: graph.EvidenceArtifact,
			Summary: "terminal L1 delivery report", Source: "aip-l1-host",
			Related: []string{"graph-compiled"}, Accepted: false,
			Metadata: map[string]string{"report_sha256": reportHash, "stop_reason": result.StopReason},
		}); err != nil {
			return err
		}
		if err := input.Evidence.WriteJSONL(filepath.Join(input.Store.Dir, "evidence", "graph.jsonl")); err != nil {
			return err
		}
		if err := input.Evidence.WriteProjections(filepath.Join(input.Store.Dir, "evidence", "graph")); err != nil {
			return err
		}
		c.emitL1DeliveryReport(report, input.DeliveryContext.DeliveryStyle)
		return nil
	}

	resultPath, err := persistExecutionArtifacts(input.Store, input.ExecutionRequest, result)
	if err != nil {
		return err
	}
	manifest := buildWorkerRunManifest(input.Store.Status.SessionID, input.Worker, input.TaskView, result, input.Budget.Status(), c.SyntheticProvider, input.WorkerStarted, time.Now().UTC())
	if _, err := input.Store.WriteJSON("worker-run-manifest.json", manifest); err != nil {
		return err
	}
	if err := input.Store.UpdateBudget(input.Budget.Status()); err != nil {
		return err
	}
	if err := input.Store.UpdateResult(result.CurrentNode, result.StopReason, input.Canonical.SemanticSHA256, result.FinalSHA256, 0); err != nil {
		return err
	}
	if err := persistRunExperience(input.Store, input.FrozenTask, input.RepositoryHash, input.Evidence.List(), result); err != nil {
		return err
	}

	if input.RunError != nil || !executionFullyVerified(result) {
		deliveryState := executionDeliveryState(result)
		verificationState := executionVerificationState(result)
		if resumableExecutionState(result.State) {
			stage := firstNonEmpty(result.CurrentNode, "execution")
			needsInput := result.State == contract.StateNeedsInput || aipruntime.IsHumanPrerequisiteStop(result.StopReason)
			if needsInput {
				stage = "human-prerequisite"
			}
			if result.StopReason == "manual-observation-required" {
				stage = "manual-review"
			}
			blockErr := c.block(input.Store, input.Budget, result.State, stage, result.StopReason, needsInput, deliveryState, verificationState)
			snapshotErr := c.writeRunSnapshot(input.Store, input.Budget, contract.DeliveryKeep)
			return errors.Join(blockErr, snapshotErr)
		}
		if err := writeTerminalDelivery(); err != nil {
			return err
		}
		stage := result.CurrentNode
		stopState := contract.StateNeedsHumanReview
		needsInput := false
		if result.State == contract.StateNeedsInput || aipruntime.IsHumanPrerequisiteStop(result.StopReason) {
			stopState = contract.StateNeedsInput
			needsInput = true
			stage = "human-prerequisite"
		}
		if result.StopReason == "manual-observation-required" {
			stage = "manual-review"
		}
		stopErr := c.stopWithAxes(input.Store, input.Budget, stopState, stage, result.StopReason, needsInput, runStatusAxes{
			Run: contract.RunStateFailed, Delivery: deliveryState, Verification: verificationState,
		})
		if err := c.writeRunSnapshot(input.Store, input.Budget, contract.DeliveryKeep); err != nil {
			return err
		}
		return stopErr
	}
	if input.Store.Status.State != contract.StateReady {
		if err := c.advanceToReady(input.Store, input.Budget, filepath.Base(resultPath)); err != nil {
			return err
		}
	}
	if verifiedNoSourceResult(result) {
		c.setStatusWithAxes(contract.StateReady, "ready", "verified task; source project unchanged", false, input.Budget, runStatusAxes{
			Run: contract.RunStateCompleted, Delivery: contract.DeliveryStateDelivered, Verification: contract.VerificationStateVerified,
		})
		c.emitL1DeliveryReport(input.Executor.delivery, input.DeliveryContext.DeliveryStyle)
		return c.writeRunSnapshot(input.Store, input.Budget, contract.DeliveryKeep)
	}
	if !requiresUserDeliveryAcceptance(input.Assurance) {
		c.setStatusWithAxes(contract.StateReady, "ready", "verified patch is isolated; source writeback remains user-controlled", false, input.Budget, runStatusAxes{
			Run: contract.RunStateCompleted, Delivery: contract.DeliveryStateCandidate, Verification: contract.VerificationStateVerified,
		})
		c.emitL1DeliveryReportWithNotice(input.Executor.delivery, isolatedDeliveryNotice, input.DeliveryContext.DeliveryStyle)
		return c.writeRunSnapshot(input.Store, input.Budget, contract.DeliveryKeep)
	}
	if err := c.projectBlocked(input.Store, input.Budget, contract.StateNeedsHumanReview, "delivery", "user-delivery-decision-required", true, contract.DeliveryStateCandidate, contract.VerificationStateVerified); err != nil {
		return err
	}
	c.emitL1DeliveryReport(input.Executor.delivery, input.DeliveryContext.DeliveryStyle)
	delivery, deliveryErr := c.awaitDelivery(input.Context, input.Request, input.Store, input.Budget, input.Workspace, input.Commands, result.FinalDiff)
	if deliveryErr == nil && delivery.Decision == contract.DeliveryKeep {
		if err := c.advanceToReady(input.Store, input.Budget, filepath.Base(resultPath)); err != nil {
			return err
		}
		c.setStatusWithAxes(contract.StateReady, "ready", "verified candidate kept isolated", false, input.Budget, runStatusAxes{
			Run: contract.RunStateCompleted, Delivery: contract.DeliveryStateCandidate, Verification: contract.VerificationStateVerified,
		})
	}
	if err := c.writeRunSnapshot(input.Store, input.Budget, delivery.Decision); err != nil {
		return err
	}
	return deliveryErr
}
