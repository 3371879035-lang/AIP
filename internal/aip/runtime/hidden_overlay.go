package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

func validateFrozenHiddenOverlay(overlay FrozenHiddenOverlay) error {
	if len(overlay.Patch) == 0 && len(overlay.InteractionCases) == 0 {
		if overlay.SHA256 != "" || len(overlay.Paths) > 0 || len(overlay.Cases) > 0 || overlay.ObservationBaselineSHA256 != "" {
			return errors.New("hidden overlay evidence is incomplete")
		}
		return nil
	}
	expected, err := hiddenOverlaySHA256(overlay.Patch, overlay.InteractionCases, overlay.Cases)
	if err != nil || overlay.SHA256 == "" || expected != overlay.SHA256 {
		return errors.New("hidden overlay hash does not match frozen content")
	}
	if len(overlay.Patch) > 0 {
		paths, err := patchPaths(overlay.Patch)
		if err != nil || len(paths) == 0 || !samePathSet(paths, overlay.Paths) {
			return errors.New("hidden overlay paths do not match frozen patch")
		}
		if len(overlay.Cases) == 0 {
			return errors.New("hidden test overlay requires structured behavior cases")
		}
	} else if len(overlay.Paths) > 0 {
		return errors.New("hidden test paths exist without a patch")
	}
	if len(overlay.InteractionCases) > 0 && strings.TrimSpace(overlay.ObservationBaselineSHA256) == "" {
		return errors.New("hidden interaction overlay requires a frozen baseline observation")
	}
	return nil
}

func hiddenOverlaySHA256(patch []byte, interactions []contract.InteractionCase, caseSets ...[]contract.BehaviorCase) (string, error) {
	var cases []contract.BehaviorCase
	if len(caseSets) > 0 {
		cases = caseSets[0]
	}
	if len(interactions) == 0 && len(cases) == 0 {
		return rawSHA256(patch), nil
	}
	return contract.SHA256(struct {
		PatchSHA256  string                     `json:"patch_sha256,omitempty"`
		Cases        []contract.BehaviorCase    `json:"cases,omitempty"`
		Interactions []contract.InteractionCase `json:"interactions"`
	}{PatchSHA256: rawSHA256(patch), Cases: cases, Interactions: interactions})
}

func runHiddenOverlay(ctx context.Context, request ExecutionRequest, implementationDiff []byte, attempt int) ([]CommandResult, bool, error) {
	if len(request.HiddenOverlay.Patch) == 0 {
		return nil, true, nil
	}
	if err := validateFrozenHiddenOverlay(request.HiddenOverlay); err != nil {
		return nil, false, err
	}
	workspace, cleanup, err := prepareEphemeralValidationWorkspace(request.Workspace.SourceRoot, "aip-hv-")
	if err != nil {
		return nil, false, err
	}
	defer cleanup()
	if err := workspace.ApplyPatch(implementationDiff); err != nil {
		return nil, false, fmt.Errorf("apply implementation to hidden validation copy: %w", err)
	}
	if err := workspace.ApplyPatch(request.HiddenOverlay.Patch); err != nil {
		return nil, false, fmt.Errorf("apply hidden overlay: %w", err)
	}
	results, err := RunCommands(ctx, workspace.Root, request.Commands)
	if err != nil {
		return nil, false, err
	}
	if request.ArtifactsDir != "" {
		if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, fmt.Sprintf("attempt-%d-hidden-commands.json", attempt)), results); writeErr != nil {
			return nil, false, fmt.Errorf("persist hidden command evidence for attempt %d: %w", attempt, writeErr)
		}
	}
	return results, commandResultsPass(results), nil
}

func hiddenOverlayExecutionError(results []CommandResult, hiddenPaths, productionPaths []string) string {
	for _, result := range results {
		if result.ExitCode == 0 || result.TimedOut {
			continue
		}
		output := result.Stdout + "\n" + result.Stderr
		lower := strings.ToLower(output)
		if !strings.Contains(lower, "failed (errors=") || !traceContainsPath(output, hiddenPaths) {
			continue
		}
		if traceContainsPath(output, productionPaths) {
			continue
		}
		if hiddenCallBoundaryContractFailure(lower) {
			continue
		}
		return "hidden test raised an unhandled error before entering an approved production file"
	}
	return ""
}

func traceContainsPath(output string, paths []string) bool {
	for _, line := range strings.Split(output, "\n") {
		lowerLine := strings.ToLower(strings.TrimSpace(line))
		if !strings.HasPrefix(lowerLine, "file \"") {
			continue
		}
		quoted := strings.TrimPrefix(lowerLine, "file \"")
		end := strings.Index(quoted, "\"")
		if end < 0 {
			continue
		}
		tracePath := strings.ReplaceAll(quoted[:end], "\\", "/")
		traceBase := tracePath
		if separator := strings.LastIndex(tracePath, "/"); separator >= 0 {
			traceBase = tracePath[separator+1:]
		}
		for _, path := range paths {
			base := strings.ToLower(filepath.Base(filepath.Clean(path)))
			if base != "." && base != "" && traceBase == base {
				return true
			}
		}
	}
	return false
}

func hiddenCallBoundaryContractFailure(lowerOutput string) bool {
	if !strings.Contains(lowerOutput, "typeerror:") {
		return false
	}
	for _, marker := range []string{
		"required positional argument",
		"unexpected keyword argument",
		"required keyword-only argument",
		"positional arguments but",
		"multiple values for argument",
	} {
		if strings.Contains(lowerOutput, marker) {
			return true
		}
	}
	return false
}

func runHiddenObservationOverlay(ctx context.Context, request ExecutionRequest, implementationDiff []byte, attempt int) ([]observation.Receipt, bool, bool, string, error) {
	if len(request.HiddenOverlay.InteractionCases) == 0 {
		return nil, true, false, "", nil
	}
	workspace, cleanup, err := prepareEphemeralValidationWorkspace(request.Workspace.SourceRoot, "aip-ho-")
	if err != nil {
		return nil, false, false, "", err
	}
	defer cleanup()
	if err := workspace.ApplyPatch(implementationDiff); err != nil {
		return nil, false, false, "", fmt.Errorf("apply implementation to hidden observation copy: %w", err)
	}
	publicPlans := make(map[string]semantic.ObservationPlan, len(request.TaskView.ObservationPlans))
	for _, plan := range request.TaskView.ObservationPlans {
		publicPlans[plan.ID] = plan
	}
	hiddenContractPlans := map[string]contract.ObservationPlan{}
	for _, item := range request.HiddenOverlay.InteractionCases {
		plan, ok := publicPlans[item.PlanID]
		if !ok {
			return nil, false, false, "", fmt.Errorf("hidden interaction references unknown plan %q", item.PlanID)
		}
		hidden := hiddenContractPlans[item.PlanID]
		hidden.ID, hidden.Target, hidden.StartCommandID = plan.ID, contract.ObservationTarget(plan.Target), plan.StartCommandID
		hidden.ManualFallback = plan.ManualFallback
		hidden.CaseIDs = append(hidden.CaseIDs, item.ID)
		hiddenContractPlans[item.PlanID] = hidden
	}
	plans := make([]contract.ObservationPlan, 0, len(hiddenContractPlans))
	for _, plan := range hiddenContractPlans {
		plans = append(plans, plan)
	}
	semanticCases, semanticPlans := semantic.InteractionsFromContract(request.HiddenOverlay.InteractionCases, plans)
	hiddenRequest := request
	hiddenRequest.Workspace = workspace
	hiddenRequest.TaskView.InteractionCases = semanticCases
	hiddenRequest.TaskView.ObservationPlans = semanticPlans
	hiddenRequest.ArtifactsDir = filepath.Join(request.ArtifactsDir, fmt.Sprintf("attempt-%d-hidden-observation", attempt))
	receipts, passed, manual, stop, err := runRuntimeObservations(ctx, hiddenRequest, attempt)
	return receipts, passed, manual, stop, err
}

func prepareEphemeralValidationWorkspace(sourceRoot, prefix string) (Workspace, func(), error) {
	parent, err := os.MkdirTemp("", prefix)
	if err != nil {
		return Workspace{}, func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(parent) }
	workspace, err := PrepareIsolatedWorkspace(sourceRoot, filepath.Join(parent, "w"))
	if err != nil {
		cleanup()
		return Workspace{}, func() {}, err
	}
	return workspace, cleanup, nil
}

func hiddenFailureFindings(overlay FrozenHiddenOverlay) []string {
	if len(overlay.Cases)+len(overlay.InteractionCases) == 0 {
		return nil
	}
	// Hidden acceptance may influence the mechanical pass/fail signal, but its
	// identifiers, expectations and counterexample semantics must never become
	// repair guidance for Builder, L2 Critic or L1. They must generalize from
	// the frozen public contract instead of iterating against the hidden oracle.
	return []string{"hidden verification failed; repair the public failures and generalize the implementation to the frozen requirements without hidden-case details"}
}
