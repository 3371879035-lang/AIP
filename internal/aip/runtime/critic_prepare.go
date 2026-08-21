package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/intent"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

// ErrAcceptanceCriticInconclusive means the bounded Critic produced neither a
// mechanically testable counterexample nor an explicit no-gap explanation.
// It is not evidence that no gap exists. Reversible A3 work may defer this
// missing advisory to the post-Harness L2 OutcomeCritic; higher assurance work
// must stop.
var ErrAcceptanceCriticInconclusive = errors.New("acceptance-critic-inconclusive")

type HiddenOverlayPreparationRequest struct {
	Intent            contract.IntentDraft
	Scope             contract.ScopeProposal
	Acceptance        contract.AcceptanceBundle
	Plan              contract.AcceptancePlan
	Workspace         Workspace
	PublicPatch       []byte
	AllowedTestPaths  []string
	Critic            CriticPort
	ArtifactsDir      string
	ObservationStarts map[string]observation.StartSpec
	Observers         map[semantic.InteractionTarget]observation.RuntimeObserver
}

type HiddenOverlayPreparationResult struct {
	Plan       contract.AcceptancePlan `json:"plan"`
	PlanSHA256 string                  `json:"plan_sha256"`
	Overlay    FrozenHiddenOverlay     `json:"overlay"`
	Transcript string                  `json:"transcript,omitempty"`
}

func PrepareHiddenOverlay(ctx context.Context, request HiddenOverlayPreparationRequest) (HiddenOverlayPreparationResult, error) {
	if request.Critic == nil {
		return HiddenOverlayPreparationResult{}, errors.New("critic is required for complex task")
	}
	if err := restoreFrozenWorkspace(request.Workspace, request.PublicPatch); err != nil {
		return HiddenOverlayPreparationResult{}, err
	}
	publicTestSources, err := captureCriticTestSources(request.Workspace.Root, request.AllowedTestPaths)
	if err != nil {
		return HiddenOverlayPreparationResult{}, err
	}
	defer func() { _ = request.Workspace.Reset() }()
	result, err := request.Critic.Review(ctx, CriticInput{
		Intent: request.Intent, Scope: request.Scope, Acceptance: request.Acceptance,
		AcceptancePlan: request.Plan, AllowedTestPaths: request.AllowedTestPaths,
		PublicTestPatch:   append([]byte(nil), request.PublicPatch...),
		PublicTestSources: publicTestSources,
	})
	if request.ArtifactsDir != "" {
		if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "critic-candidate.json"), result); writeErr != nil {
			return HiddenOverlayPreparationResult{}, writeErr
		}
		if result.Transcript != "" {
			if writeErr := WriteArtifact(filepath.Join(request.ArtifactsDir, "critic.jsonl"), []byte(result.Transcript)); writeErr != nil {
				return HiddenOverlayPreparationResult{}, writeErr
			}
		}
	}
	if err != nil {
		return HiddenOverlayPreparationResult{}, fmt.Errorf("critic-error: %w", err)
	}
	if len(result.Cases) > 0 {
		if err := validateCriticCases(request.Intent, result.Cases); err != nil {
			return HiddenOverlayPreparationResult{}, err
		}
	}
	if strings.TrimSpace(result.SessionID) == "" {
		return HiddenOverlayPreparationResult{}, errors.New("critic-session-boundary-invalid")
	}
	overlay, patchErr := applyCriticPatchCandidate(request, result)
	if patchErr != nil && strings.Contains(patchErr.Error(), "critic-hidden-test-patch-invalid") {
		repairer, ok := request.Critic.(CriticPatchRepairPort)
		if ok {
			if restoreErr := restoreFrozenWorkspace(request.Workspace, request.PublicPatch); restoreErr != nil {
				return HiddenOverlayPreparationResult{}, restoreErr
			}
			criticInput := CriticInput{
				Intent: request.Intent, Scope: request.Scope, Acceptance: request.Acceptance,
				AcceptancePlan: request.Plan, AllowedTestPaths: request.AllowedTestPaths,
				PublicTestPatch:   append([]byte(nil), request.PublicPatch...),
				PublicTestSources: publicTestSources,
			}
			repaired, repairErr := repairer.RepairPatch(ctx, criticInput, result, patchErr.Error())
			if request.ArtifactsDir != "" {
				if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "critic-patch-repair-candidate.json"), repaired); writeErr != nil {
					return HiddenOverlayPreparationResult{}, writeErr
				}
			}
			if repairErr != nil {
				return HiddenOverlayPreparationResult{}, fmt.Errorf("critic-hidden-test-patch-repair-failed: %w", repairErr)
			}
			if err := validateCriticPatchRepairPreservesAuthority(result, repaired); err != nil {
				return HiddenOverlayPreparationResult{}, err
			}
			repaired.Transcript = result.Transcript + repaired.Transcript
			result = repaired
			overlay, patchErr = applyCriticPatchCandidate(request, result)
		}
	}
	if patchErr != nil {
		return HiddenOverlayPreparationResult{}, patchErr
	}
	overlay.Cases = append([]contract.BehaviorCase(nil), result.Cases...)
	if len(result.InteractionCases) > 0 {
		hiddenPlans, validationErr := validateHiddenInteractionCases(request.Intent, request.Plan, result.Cases, result.InteractionCases)
		if validationErr != nil {
			return HiddenOverlayPreparationResult{}, validationErr
		}
		baselineReceipts, baselineHash, baselineErr := proveHiddenObservationBaseline(ctx, request, result.InteractionCases, hiddenPlans)
		if baselineErr != nil {
			return HiddenOverlayPreparationResult{}, baselineErr
		}
		overlay.InteractionCases = append([]contract.InteractionCase(nil), result.InteractionCases...)
		overlay.ObservationBaselineSHA256 = baselineHash
		if request.ArtifactsDir != "" {
			if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "hidden-observation-baseline.json"), baselineReceipts); writeErr != nil {
				return HiddenOverlayPreparationResult{}, fmt.Errorf("persist hidden observation baseline: %w", writeErr)
			}
		}
	}
	overlay.SHA256, err = hiddenOverlaySHA256(overlay.Patch, overlay.InteractionCases, overlay.Cases)
	if err != nil {
		return HiddenOverlayPreparationResult{}, err
	}
	if err := validateFrozenHiddenOverlay(overlay); err != nil {
		return HiddenOverlayPreparationResult{}, err
	}
	plan := request.Plan
	plan.HiddenOverlaySHA256 = overlay.SHA256
	requirements := make([]contract.Requirement, 0, len(request.Intent.Requirements))
	for _, requirement := range request.Intent.Requirements {
		requirements = append(requirements, contract.Requirement{ID: requirement.ID, Description: requirement.Description})
	}
	plan, planHash, err := intent.FreezeAcceptancePlan(requirements, plan)
	if err != nil {
		return HiddenOverlayPreparationResult{}, err
	}
	prepared := HiddenOverlayPreparationResult{Plan: plan, PlanSHA256: planHash, Overlay: overlay, Transcript: result.Transcript}
	if request.ArtifactsDir != "" {
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "critic-preparation.json"), prepared); err != nil {
			return HiddenOverlayPreparationResult{}, err
		}
		if len(overlay.Patch) > 0 {
			if err := WriteArtifact(filepath.Join(request.ArtifactsDir, "hidden-overlay.diff"), overlay.Patch); err != nil {
				return HiddenOverlayPreparationResult{}, err
			}
		}
		if result.Transcript != "" {
			if err := WriteArtifact(filepath.Join(request.ArtifactsDir, "critic.jsonl"), []byte(result.Transcript)); err != nil {
				return HiddenOverlayPreparationResult{}, err
			}
		}
	}
	return prepared, nil
}

const maxCriticTestSourceBytes = 256 * 1024

func captureCriticTestSources(root string, allowedPaths []string) ([]CriticTestSource, error) {
	var sources []CriticTestSource
	for _, path := range contract.NormalizeStrings(allowedPaths) {
		clean := filepath.ToSlash(filepath.Clean(path))
		full, err := resolveInside(root, clean)
		if err != nil {
			return nil, err
		}
		info, err := os.Lstat(full)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("critic public test source %q is not a regular file", clean)
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		truncated := len(data) > maxCriticTestSourceBytes
		if truncated {
			data = data[:maxCriticTestSourceBytes]
		}
		sources = append(sources, CriticTestSource{
			Path: clean, Content: string(data), SHA256: hex.EncodeToString(sum[:]), Truncated: truncated,
		})
	}
	return sources, nil
}

func applyCriticPatchCandidate(request HiddenOverlayPreparationRequest, result CriticResult) (FrozenHiddenOverlay, error) {
	overlay := FrozenHiddenOverlay{SessionID: result.SessionID}
	if len(result.HiddenPatch) == 0 {
		return overlay, nil
	}
	paths, pathErr := patchPaths(result.HiddenPatch)
	if pathErr != nil || len(paths) == 0 || len(request.AllowedTestPaths) == 0 || !allPathsWithin(paths, request.AllowedTestPaths) {
		return FrozenHiddenOverlay{}, errors.New("critic-hidden-test-scope-invalid")
	}
	if len(result.HiddenPaths) > 0 && !samePathSet(paths, result.HiddenPaths) {
		return FrozenHiddenOverlay{}, errors.New("critic hidden path evidence does not match patch")
	}
	if err := validateCriticCases(request.Intent, result.Cases); err != nil {
		return FrozenHiddenOverlay{}, err
	}
	if err := request.Workspace.ApplyPatch(result.HiddenPatch); err != nil {
		return FrozenHiddenOverlay{}, fmt.Errorf("critic-hidden-test-patch-invalid: %w", err)
	}
	overlay.Patch = append([]byte(nil), result.HiddenPatch...)
	overlay.Paths = paths
	overlay.Cases = append([]contract.BehaviorCase(nil), result.Cases...)
	overlay.SHA256 = rawSHA256(result.HiddenPatch)
	return overlay, nil
}

func validateCriticPatchRepairPreservesAuthority(original, repaired CriticResult) error {
	originalAuthority, err := contract.CanonicalJSON(struct {
		Cases            []contract.BehaviorCase    `json:"cases"`
		InteractionCases []contract.InteractionCase `json:"interaction_cases"`
	}{original.Cases, original.InteractionCases})
	if err != nil {
		return err
	}
	repairedAuthority, err := contract.CanonicalJSON(struct {
		Cases            []contract.BehaviorCase    `json:"cases"`
		InteractionCases []contract.InteractionCase `json:"interaction_cases"`
	}{repaired.Cases, repaired.InteractionCases})
	if err != nil {
		return err
	}
	if string(originalAuthority) != string(repairedAuthority) {
		return errors.New("critic-hidden-test-patch-repair-changed-counterexample")
	}
	if len(repaired.HiddenPatch) == 0 {
		return errors.New("critic-hidden-test-patch-repair-removed-counterexample")
	}
	if strings.TrimSpace(repaired.SessionID) == "" || repaired.SessionID == original.SessionID {
		return errors.New("critic-hidden-test-patch-repair-session-boundary-invalid")
	}
	return nil
}

func validateHiddenInteractionCases(draft contract.IntentDraft, plan contract.AcceptancePlan, hiddenBehaviors []contract.BehaviorCase, hidden []contract.InteractionCase) ([]contract.ObservationPlan, error) {
	publicIDs := map[string]bool{}
	for _, item := range plan.InteractionCases {
		publicIDs[item.ID] = true
	}
	caseIDsByPlan := map[string][]string{}
	for _, item := range hidden {
		if publicIDs[item.ID] {
			return nil, fmt.Errorf("critic hidden interaction duplicates public case %q", item.ID)
		}
		caseIDsByPlan[item.PlanID] = append(caseIDsByPlan[item.PlanID], item.ID)
	}
	var hiddenPlans []contract.ObservationPlan
	for _, publicPlan := range plan.ObservationPlans {
		ids := caseIDsByPlan[publicPlan.ID]
		if len(ids) == 0 {
			continue
		}
		publicPlan.CaseIDs = ids
		hiddenPlans = append(hiddenPlans, publicPlan)
		delete(caseIDsByPlan, publicPlan.ID)
	}
	if len(caseIDsByPlan) != 0 {
		return nil, errors.New("critic hidden interaction references an unknown public observation plan")
	}
	requirements := make([]contract.Requirement, 0, len(draft.Requirements))
	for _, item := range draft.Requirements {
		requirements = append(requirements, contract.Requirement{ID: item.ID, Description: item.Description})
	}
	behaviorCases := append([]contract.BehaviorCase(nil), plan.Cases...)
	behaviorCases = append(behaviorCases, hiddenBehaviors...)
	if err := semantic.ValidateContractInteractions(requirements, behaviorCases, hidden, hiddenPlans); err != nil {
		return nil, fmt.Errorf("critic hidden interaction is invalid: %w", err)
	}
	return hiddenPlans, nil
}

func proveHiddenObservationBaseline(ctx context.Context, request HiddenOverlayPreparationRequest, cases []contract.InteractionCase, plans []contract.ObservationPlan) ([]observation.Receipt, string, error) {
	semanticCases, semanticPlans := semantic.InteractionsFromContract(cases, plans)
	taskView := WorkerTaskView{InteractionCases: semanticCases, ObservationPlans: semanticPlans}
	execution := ExecutionRequest{
		TaskView: taskView, Workspace: request.Workspace, ObservationStarts: request.ObservationStarts,
		Observers: request.Observers, ArtifactsDir: filepath.Join(request.ArtifactsDir, "hidden-observation-baseline"),
	}
	receipts, passed, manual, stop, err := runRuntimeObservations(ctx, execution, 0)
	if err != nil {
		return nil, "", err
	}
	if manual || stop != "" {
		return nil, "", fmt.Errorf("critic hidden observation is not mechanically reproducible: %s", firstNonEmpty(stop, "manual-observation-required"))
	}
	if passed {
		return nil, "", errors.New("critic-hidden-observation-did-not-fail")
	}
	hash, err := observationOutcomeSHA256(receipts)
	return receipts, hash, err
}

func validateCriticCases(draft contract.IntentDraft, cases []contract.BehaviorCase) error {
	known := map[string]struct{}{}
	for _, requirement := range draft.Requirements {
		known[requirement.ID] = struct{}{}
	}
	if len(cases) == 0 {
		return errors.New("critic hidden overlay requires counterexample cases")
	}
	for _, item := range cases {
		if item.ID == "" || item.Given == "" || item.When == "" || item.Then == "" || len(item.RequirementIDs) == 0 {
			return fmt.Errorf("critic case %q is incomplete", item.ID)
		}
		for _, requirementID := range item.RequirementIDs {
			if _, ok := known[requirementID]; !ok {
				return fmt.Errorf("critic case %q references unknown requirement %q", item.ID, requirementID)
			}
		}
	}
	return nil
}
