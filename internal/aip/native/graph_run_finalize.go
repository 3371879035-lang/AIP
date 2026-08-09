package native

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

// finalizeGraphFailure projects a graph-level stop into the runtime result.
// The graph owns orchestration, but the runtime result remains the durable
// authority consumed by manifests, memory, and delivery diagnostics.
func finalizeGraphFailure(request aipruntime.ExecutionRequest, result aipruntime.ExecutionResult, instance graph.GraphInstance, receipt graph.NodeReceipt, runErr error) aipruntime.ExecutionResult {
	if runErr == nil {
		return result
	}
	node, reason := graphFailureDetails(instance, receipt, runErr)
	result.State = contract.StateNeedsHumanReview
	result.CurrentNode = node
	result.StopReason = reason
	result.NodeStopReason = reason
	result.LoopState.CurrentNode = node
	result.LoopState.Status = "stopped"
	result.LoopState.StopReason = reason
	result.Receipt = aipruntime.BuildVerificationReceipt(request, result)
	return result
}

func graphFailureDetails(instance graph.GraphInstance, receipt graph.NodeReceipt, runErr error) (string, string) {
	node := ""
	reason := ""
	if receipt.Status == graph.Failed || receipt.Status == graph.Blocked {
		node = strings.TrimSpace(receipt.NodeID)
		reason = strings.TrimSpace(receipt.StopReason)
	}
	for _, candidate := range instance.Template.Nodes {
		state := instance.State[candidate.ID]
		if state.Status != graph.Failed && state.Status != graph.Blocked {
			continue
		}
		if node == "" {
			node = candidate.ID
		}
		if reason == "" {
			reason = strings.TrimSpace(state.Reason)
		}
		if node != "" && reason != "" {
			break
		}
	}
	if node == "" {
		node = "graph"
	}
	if reason == "" && runErr != nil {
		reason = strings.TrimSpace(runErr.Error())
	}
	if reason == "" {
		reason = "graph-stopped"
	}
	return node, reason
}

func persistExecutionArtifacts(store *aipruntime.SessionStore, request aipruntime.ExecutionRequest, result aipruntime.ExecutionResult) (string, error) {
	resultPath, err := store.WriteJSON("execution-result.json", result)
	if err != nil {
		return "", err
	}
	if len(result.FinalDiff) > 0 {
		if _, err := store.Write("delivery.diff", result.FinalDiff); err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(request.ArtifactsDir) == "" {
		return resultPath, nil
	}
	data, err := json.MarshalIndent(result.Receipt, "", "  ")
	if err != nil {
		return "", err
	}
	if err := aipruntime.WriteArtifact(filepath.Join(request.ArtifactsDir, "verification-receipt.json"), append(data, '\n')); err != nil {
		return "", err
	}
	return resultPath, nil
}
