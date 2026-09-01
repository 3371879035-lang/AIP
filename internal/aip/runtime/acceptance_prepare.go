package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/intent"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/shellparse"
)

type AcceptancePreparationRequest struct {
	Intent             contract.IntentDraft
	Scope              contract.ScopeProposal
	Workspace          Workspace
	Commands           []CommandSpec
	Verifier           VerifierPort
	AllowedTestPaths   []string
	RequireObservation bool
	ArtifactsDir       string
	ObservationStarts  map[string]observation.StartSpec
	Observers          map[semantic.InteractionTarget]observation.RuntimeObserver
}

type AcceptancePreparationResult struct {
	Plan                 contract.AcceptancePlan `json:"plan"`
	PlanSHA256           string                  `json:"plan_sha256"`
	PublicPatch          []byte                  `json:"-"`
	PublicPatchSHA       string                  `json:"public_patch_sha256,omitempty"`
	PublicTestPaths      []string                `json:"public_test_paths"`
	OriginalBaseline     []CommandResult         `json:"original_baseline"`
	FrozenBaseline       []CommandResult         `json:"frozen_baseline"`
	VerifierSession      string                  `json:"verifier_session"`
	Transcript           string                  `json:"transcript,omitempty"`
	BaselineObservations []observation.Receipt   `json:"baseline_observations,omitempty"`
}

// PrepareAcceptance gives the independent Verifier the project baseline and
// freezes its mechanically proven behavior contract before a Program exists.
// It always restores the workspace to the source baseline before returning.
func PrepareAcceptance(ctx context.Context, request AcceptancePreparationRequest) (AcceptancePreparationResult, error) {
	if request.Verifier == nil {
		return AcceptancePreparationResult{}, errors.New("verifier is required before canonical compilation")
	}
	if len(request.Commands) == 0 {
		return AcceptancePreparationResult{}, errors.New("verification-unavailable")
	}
	if err := request.Workspace.Reset(); err != nil {
		return AcceptancePreparationResult{}, err
	}
	defer func() { _ = request.Workspace.Reset() }()

	original, err := RunCommands(ctx, request.Workspace.Root, request.Commands)
	if err != nil {
		return AcceptancePreparationResult{}, err
	}
	if request.ArtifactsDir != "" {
		if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "original-baseline.json"), original); writeErr != nil {
			return AcceptancePreparationResult{}, writeErr
		}
	}
	if stop := commandInfrastructureStop(original); stop != "" {
		return AcceptancePreparationResult{}, errors.New(stop)
	}
	if err := preflightAcceptanceObservers(ctx, request); err != nil {
		return AcceptancePreparationResult{}, err
	}
	references, err := captureVerifierObservationReferences(ctx, request)
	if err != nil {
		return AcceptancePreparationResult{}, err
	}
	if request.ArtifactsDir != "" && len(references) > 0 {
		if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "verifier-observation-references.json"), references); writeErr != nil {
			return AcceptancePreparationResult{}, writeErr
		}
	}
	greenfield, err := greenfieldAcceptanceScope(request.Workspace.SourceRoot, request.Scope)
	if err != nil {
		return AcceptancePreparationResult{}, err
	}
	commandOracleIDs := []string(nil)
	if greenfield {
		commandOracleIDs = independentCommandOracleIDs(request.Workspace.Root, request.Scope, request.Commands, original, request.AllowedTestPaths)
		if len(request.AllowedTestPaths) == 0 && len(observationCapabilities(request.ObservationStarts, request.Observers, request.RequireObservation)) == 0 && len(commandOracleIDs) == 0 {
			return AcceptancePreparationResult{}, errors.New("verification-unavailable:no-trusted-test-path")
		}
	}
	verified, err := request.Verifier.Prepare(ctx, VerifierInput{
		Intent: request.Intent, Scope: request.Scope, Baseline: original, Commands: request.Commands,
		AllowedTestPaths:        request.AllowedTestPaths,
		CommandOracleIDs:        commandOracleIDs,
		Greenfield:              greenfield,
		ObservationCapabilities: observationCapabilities(request.ObservationStarts, request.Observers, request.RequireObservation),
		ObservationReferences:   references,
	})
	if err != nil {
		return AcceptancePreparationResult{}, fmt.Errorf("verifier-error: %w", err)
	}
	// Persist the untrusted Verifier response before semantic validation. A
	// rejected plan is still evidence and must remain diagnosable.
	if request.ArtifactsDir != "" {
		if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "verifier-candidate.json"), verified); writeErr != nil {
			return AcceptancePreparationResult{}, writeErr
		}
		if verified.Transcript != "" {
			if writeErr := WriteArtifact(filepath.Join(request.ArtifactsDir, "verifier.jsonl"), []byte(verified.Transcript)); writeErr != nil {
				return AcceptancePreparationResult{}, writeErr
			}
		}
		if len(verified.PublicPatch) > 0 {
			if writeErr := WriteArtifact(filepath.Join(request.ArtifactsDir, "verifier-candidate.diff"), verified.PublicPatch); writeErr != nil {
				return AcceptancePreparationResult{}, writeErr
			}
		}
	}
	if strings.TrimSpace(verified.SessionID) == "" {
		return AcceptancePreparationResult{}, errors.New("verifier-session-boundary-invalid")
	}

	plan := verified.Plan
	if strings.TrimSpace(plan.IntentID) != strings.TrimSpace(request.Intent.ID) {
		return AcceptancePreparationResult{}, errors.New("verifier intent boundary is invalid")
	}
	requirements := make([]contract.Requirement, 0, len(request.Intent.Requirements))
	for _, requirement := range request.Intent.Requirements {
		requirements = append(requirements, contract.Requirement{ID: requirement.ID, Description: requirement.Description})
	}
	if err := intent.ValidateAcceptanceDraft(requirements, plan); err != nil {
		return AcceptancePreparationResult{}, fmt.Errorf("verifier-acceptance-invalid: %w", err)
	}
	if request.RequireObservation && len(plan.ObservationPlans) == 0 {
		return AcceptancePreparationResult{}, errors.New("verifier-observation-required")
	}
	if request.RequireObservation && len(bytes.TrimSpace(verified.PublicPatch)) > 0 {
		return AcceptancePreparationResult{}, errors.New("verifier-observation-public-test-forbidden")
	}
	paths := []string{}
	if len(bytes.TrimSpace(verified.PublicPatch)) > 0 {
		paths, err = patchPaths(verified.PublicPatch)
		if err != nil || len(paths) == 0 {
			return AcceptancePreparationResult{}, errors.New("verifier-test-patch-invalid")
		}
		if len(request.AllowedTestPaths) == 0 || !allPathsWithin(paths, request.AllowedTestPaths) {
			return AcceptancePreparationResult{}, errors.New("verifier-test-scope-invalid")
		}
		if len(verified.PublicTestPaths) > 0 && !samePathSet(paths, verified.PublicTestPaths) {
			return AcceptancePreparationResult{}, errors.New("verifier test path evidence does not match patch")
		}
	}
	baselineObservations, observationHash, err := proveBaselineObservations(ctx, request, plan)
	if err != nil {
		return AcceptancePreparationResult{}, err
	}
	plan.ObservationBaselineSHA256 = observationHash

	frozen := original
	switch plan.Mode {
	case contract.VerificationGeneratedFailure:
		originalCommand, found := commandResultByID(original, plan.CommandID)
		if !found {
			return AcceptancePreparationResult{}, errors.New("verifier-command-not-found")
		}
		if commandResultFailed(originalCommand) && !greenfield {
			return AcceptancePreparationResult{}, errors.New("generated_failure baseline already fails")
		}
		if greenfield && len(paths) == 0 {
			return AcceptancePreparationResult{}, errors.New("greenfield generated_failure requires an independent public failing test")
		}
		if len(paths) == 0 && len(baselineObservations) == 0 {
			return AcceptancePreparationResult{}, errors.New("generated_failure requires a public failing test or observation")
		}
		if len(paths) > 0 {
			if applyErr := request.Workspace.ApplyPatch(verified.PublicPatch); applyErr != nil {
				normalized, changed, normalizeErr := normalizeReplacementPadding(request.Workspace.Root, verified.PublicPatch)
				if normalizeErr != nil || !changed {
					return AcceptancePreparationResult{}, fmt.Errorf("verifier-test-patch-invalid: %w", applyErr)
				}
				verified.PublicPatch = normalized
				if request.ArtifactsDir != "" {
					if writeErr := WriteArtifact(filepath.Join(request.ArtifactsDir, "verifier-normalized.diff"), normalized); writeErr != nil {
						return AcceptancePreparationResult{}, writeErr
					}
				}
				if err := request.Workspace.ApplyPatch(verified.PublicPatch); err != nil {
					return AcceptancePreparationResult{}, fmt.Errorf("verifier-test-patch-invalid: %w", err)
				}
			}
			frozen, err = RunCommands(ctx, request.Workspace.Root, request.Commands)
			if err != nil {
				return AcceptancePreparationResult{}, err
			}
			frozenCommand, found := commandResultByID(frozen, plan.CommandID)
			if !found {
				return AcceptancePreparationResult{}, errors.New("verifier-command-not-found")
			}
			if !commandResultFailed(frozenCommand) {
				return AcceptancePreparationResult{}, errors.New("verifier-test-did-not-fail")
			}
			if dependency := generatedAcceptanceUnavailableDependency(frozenCommand, request.Scope); dependency != "" {
				return AcceptancePreparationResult{}, fmt.Errorf("verifier-acceptance-unavailable-dependency: %s", dependency)
			}
			if greenfield && commandResultFailed(originalCommand) && sameCommandFailureEvidence(originalCommand, frozenCommand) {
				return AcceptancePreparationResult{}, errors.New("verifier-test-not-collected")
			}
		}
	case contract.VerificationExistingFailure:
		if greenfield && !containsNormalized(commandOracleIDs, plan.CommandID) {
			return AcceptancePreparationResult{}, errors.New("greenfield task cannot use an existing failure")
		}
		if !commandFailed(original, plan.CommandID) {
			return AcceptancePreparationResult{}, errors.New("existing failure is not reproducible")
		}
		fingerprint, hashErr := contract.SHA256(commandEvidence(original))
		if hashErr != nil {
			return AcceptancePreparationResult{}, hashErr
		}
		plan.BaselineFingerprint = fingerprint
	case contract.VerificationRegressionOnly:
		if greenfield {
			return AcceptancePreparationResult{}, errors.New("greenfield task cannot use regression-only verification")
		}
		if commandFailed(original, plan.CommandID) {
			return AcceptancePreparationResult{}, errors.New("regression baseline is not green")
		}
		if len(paths) > 0 {
			return AcceptancePreparationResult{}, errors.New("regression_only cannot replace the frozen oracle")
		}
	case contract.VerificationManual:
		return AcceptancePreparationResult{}, errors.New("manual verification cannot authorize an automatic worker")
	default:
		return AcceptancePreparationResult{}, fmt.Errorf("unsupported verification mode %q", plan.Mode)
	}

	plan.PublicTestPatchSHA256 = rawSHA256(verified.PublicPatch)
	plan.Frozen = true
	plan, planHash, err := intent.FreezeAcceptancePlan(requirements, plan)
	if err != nil {
		return AcceptancePreparationResult{}, fmt.Errorf("acceptance-not-frozen: %w", err)
	}

	result := AcceptancePreparationResult{
		Plan: plan, PlanSHA256: planHash, PublicPatch: append([]byte(nil), verified.PublicPatch...),
		PublicPatchSHA: plan.PublicTestPatchSHA256, PublicTestPaths: paths,
		OriginalBaseline: original, FrozenBaseline: frozen,
		VerifierSession: verified.SessionID, Transcript: verified.Transcript,
		BaselineObservations: baselineObservations,
	}
	if request.ArtifactsDir != "" {
		if err := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "acceptance-preparation.json"), result); err != nil {
			return AcceptancePreparationResult{}, err
		}
		if len(result.PublicPatch) > 0 {
			if err := WriteArtifact(filepath.Join(request.ArtifactsDir, "public-acceptance.diff"), result.PublicPatch); err != nil {
				return AcceptancePreparationResult{}, err
			}
		}
		if result.Transcript != "" {
			if err := WriteArtifact(filepath.Join(request.ArtifactsDir, "verifier.jsonl"), []byte(result.Transcript)); err != nil {
				return AcceptancePreparationResult{}, err
			}
		}
	}
	return result, nil
}

// independentCommandOracleIDs identifies Host-approved static commands whose
// baseline failure can prove a greenfield behavior is absent without directly
// executing a file the Builder is about to create or modify. The rule is based
// on command structure and frozen scope, not on a language, framework, or file
// naming convention. The independent Verifier still decides whether one of
// these commands actually covers the confirmed requirements.
func independentCommandOracleIDs(workspaceRoot string, scope contract.ScopeProposal, commands []CommandSpec, baseline []CommandResult, allowedTestPaths []string) []string {
	failed := make(map[string]bool, len(baseline))
	for _, result := range baseline {
		if commandResultFailed(result) && !result.TimedOut {
			failed[strings.TrimSpace(result.ID)] = true
		}
	}
	changedPaths := contract.NormalizeStrings(append(append([]string{}, scope.WritePaths...), scope.CreatePaths...))
	unmaterializedTestPaths := unmaterializedRegularPaths(workspaceRoot, allowedTestPaths)
	ids := make([]string, 0, len(commands))
	for _, command := range commands {
		if !failed[strings.TrimSpace(command.ID)] ||
			commandDirectlyNamesAnyPath(command.Command, changedPaths) ||
			commandDirectlyNamesAnyPath(command.Command, unmaterializedTestPaths) {
			continue
		}
		ids = append(ids, command.ID)
	}
	return contract.NormalizeStrings(ids)
}

func unmaterializedRegularPaths(root string, paths []string) []string {
	missing := make([]string, 0, len(paths))
	for _, value := range contract.NormalizeStrings(paths) {
		clean := filepath.ToSlash(filepath.Clean(value))
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			missing = append(missing, clean)
			continue
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(clean)))
		if err != nil || !info.Mode().IsRegular() {
			missing = append(missing, clean)
		}
	}
	return contract.NormalizeStrings(missing)
}

func commandDirectlyNamesAnyPath(raw string, paths []string) bool {
	static, err := shellparse.ParseStaticCommand(raw, shellparse.StaticCommandPolicy{})
	if err != nil || len(static.Argv) == 0 {
		return true
	}
	for _, argument := range static.Argv[1:] {
		values := []string{strings.TrimSpace(argument)}
		if _, value, ok := strings.Cut(argument, "="); ok {
			values = append(values, strings.TrimSpace(value))
		}
		for _, value := range values {
			clean := filepath.ToSlash(filepath.Clean(value))
			for _, candidate := range paths {
				if strings.EqualFold(clean, filepath.ToSlash(filepath.Clean(candidate))) {
					return true
				}
			}
		}
	}
	return false
}

func containsNormalized(values []string, target string) bool {
	target = strings.TrimSpace(target)
	for _, value := range values {
		if strings.TrimSpace(value) == target {
			return true
		}
	}
	return false
}

// greenfieldAcceptanceScope recognizes a new deliverable from Host-owned
// filesystem facts. A documentation update may accompany that deliverable,
// but editing an existing implementation file keeps the task on the normal
// existing-code path. A missing target command is expected in this state and
// must never be mistaken for an existing behavioral oracle.
func greenfieldAcceptanceScope(sourceRoot string, scope contract.ScopeProposal) (bool, error) {
	if strings.TrimSpace(sourceRoot) == "" || len(scope.CreatePaths) == 0 {
		return false, nil
	}
	hasCreatedDeliverable := false
	for _, path := range contract.NormalizeStrings(scope.CreatePaths) {
		if filepath.IsAbs(path) {
			return false, fmt.Errorf("greenfield create path must be relative: %s", path)
		}
		full := filepath.Join(sourceRoot, filepath.FromSlash(path))
		rel, err := filepath.Rel(sourceRoot, full)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return false, fmt.Errorf("greenfield create path escapes project: %s", path)
		}
		if _, err := os.Lstat(full); err == nil {
			return false, nil
		} else if !os.IsNotExist(err) {
			return false, err
		}
		if !greenfieldSupplementalPath(path) {
			hasCreatedDeliverable = true
		}
	}
	if !hasCreatedDeliverable {
		return false, nil
	}
	for _, path := range contract.NormalizeStrings(scope.WritePaths) {
		if filepath.IsAbs(path) {
			return false, fmt.Errorf("greenfield write path must be relative: %s", path)
		}
		full := filepath.Join(sourceRoot, filepath.FromSlash(path))
		rel, err := filepath.Rel(sourceRoot, full)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return false, fmt.Errorf("greenfield write path escapes project: %s", path)
		}
		if !greenfieldSupplementalPath(path) {
			return false, nil
		}
	}
	return true, nil
}

// greenfieldSupplementalPath names documentation that may be updated while
// creating a new deliverable. It is deliberately narrow: changing existing
// implementation, configuration, or dependency files must not inherit the
// greenfield verification exception.
func greenfieldSupplementalPath(path string) bool {
	clean := strings.ToLower(filepath.ToSlash(filepath.Clean(strings.TrimSpace(path))))
	base := filepath.Base(clean)
	if base == "readme" || strings.HasPrefix(base, "readme.") || base == "changelog" || strings.HasPrefix(base, "changelog.") {
		return true
	}
	return strings.HasPrefix(clean, "docs/")
}

func preflightAcceptanceObservers(ctx context.Context, request AcceptancePreparationRequest) error {
	capabilities := observationCapabilities(request.ObservationStarts, request.Observers, request.RequireObservation)
	for index, capability := range capabilities {
		target := semantic.InteractionTarget(capability.Target)
		observer := request.Observers[target]
		start := request.ObservationStarts[capability.StartCommandID]
		artifacts := filepath.Join(request.ArtifactsDir, "observer-preflight", fmt.Sprintf("%02d-%s", index+1, capability.StartCommandID))
		if strings.TrimSpace(request.ArtifactsDir) == "" {
			artifacts = filepath.Join(os.TempDir(), "aip-observer-preflight", capability.StartCommandID)
		}
		result, err := observer.Preflight(ctx, observation.Request{
			WorkspaceRoot: request.Workspace.Root, ArtifactsDir: artifacts,
			Plan:  semantic.ObservationPlan{ID: "preflight-" + capability.StartCommandID, Target: target, StartCommandID: capability.StartCommandID},
			Start: start,
		})
		if request.ArtifactsDir != "" {
			if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, fmt.Sprintf("observer-preflight-%02d.json", index+1)), result); writeErr != nil {
				return fmt.Errorf("persist observer preflight %d: %w", index+1, writeErr)
			}
		}
		if err != nil || !result.Ready {
			return fmt.Errorf("runtime-observer-preflight-failed: %s", capability.StartCommandID)
		}
	}
	return nil
}

func captureVerifierObservationReferences(ctx context.Context, request AcceptancePreparationRequest) ([]ObservationReference, error) {
	references := []ObservationReference{}
	for index, capability := range observationCapabilities(request.ObservationStarts, request.Observers, request.RequireObservation) {
		if capability.Target != contract.ObservationWeb {
			continue
		}
		target := semantic.InteractionTarget(capability.Target)
		observer := request.Observers[target]
		start := request.ObservationStarts[capability.StartCommandID]
		if observer == nil {
			continue
		}
		capturer, ok := observer.(observation.ReferenceCapturer)
		if !ok {
			continue
		}
		artifacts := filepath.Join(request.ArtifactsDir, "verifier-observation-reference", fmt.Sprintf("%02d-%s", index+1, capability.StartCommandID))
		if strings.TrimSpace(request.ArtifactsDir) == "" {
			artifacts = filepath.Join(os.TempDir(), "aip-verifier-observation-reference", capability.StartCommandID)
		}
		observationRequest := observation.Request{
			WorkspaceRoot: request.Workspace.Root, ArtifactsDir: artifacts,
			Plan:  semantic.ObservationPlan{ID: "verifier-reference-" + capability.StartCommandID, Target: target, StartCommandID: capability.StartCommandID},
			Start: start,
		}
		data, captureErr := capturer.CaptureReference(ctx, observationRequest)
		if captureErr != nil {
			continue
		}
		const maxSnapshotBytes = 12 * 1024
		if len(data) > maxSnapshotBytes {
			data = data[:maxSnapshotBytes]
		}
		references = append(references, ObservationReference{
			Target: capability.Target, StartCommandID: capability.StartCommandID,
			Snapshot: string(data), SnapshotSHA256: rawSHA256(data),
		})
	}
	return references, nil
}

func observationCapabilities(starts map[string]observation.StartSpec, observers map[semantic.InteractionTarget]observation.RuntimeObserver, required ...bool) []ObservationCapability {
	requireObservation := len(required) > 0 && required[0]
	capabilities := make([]ObservationCapability, 0, len(starts))
	for id := range starts {
		start := starts[id]
		for _, target := range []semantic.InteractionTarget{semantic.TargetWeb, semantic.TargetWindows} {
			if observers[target] == nil {
				continue
			}
			if target == semantic.TargetWeb && strings.TrimSpace(start.BaseURL) == "" {
				continue
			}
			if target == semantic.TargetWindows && strings.TrimSpace(start.BaseURL) != "" {
				continue
			}
			capabilities = append(capabilities, ObservationCapability{Target: contract.ObservationTarget(target), StartCommandID: id, Required: requireObservation})
		}
	}
	sort.Slice(capabilities, func(i, j int) bool {
		if capabilities[i].Target == capabilities[j].Target {
			return capabilities[i].StartCommandID < capabilities[j].StartCommandID
		}
		return capabilities[i].Target < capabilities[j].Target
	})
	return capabilities
}

func proveBaselineObservations(ctx context.Context, request AcceptancePreparationRequest, plan contract.AcceptancePlan) ([]observation.Receipt, string, error) {
	if len(plan.ObservationPlans) == 0 {
		if len(plan.InteractionCases) != 0 {
			return nil, "", errors.New("verifier interaction cases require an observation plan")
		}
		return nil, "", nil
	}
	interactions, plans := semantic.InteractionsFromContract(plan.InteractionCases, plan.ObservationPlans)
	caseByPlan := make(map[string][]semantic.InteractionCase, len(plans))
	for _, item := range interactions {
		caseByPlan[item.PlanID] = append(caseByPlan[item.PlanID], item)
	}
	receipts := make([]observation.Receipt, 0, len(plans))
	observedFailure := false
	for index, observationPlan := range plans {
		observer := request.Observers[observationPlan.Target]
		start, ok := request.ObservationStarts[observationPlan.StartCommandID]
		if observer == nil || !ok {
			return nil, "", fmt.Errorf("verifier observation capability %q is not runtime-approved", observationPlan.StartCommandID)
		}
		artifacts := filepath.Join(request.ArtifactsDir, "baseline-observation", fmt.Sprintf("%02d-%s", index+1, observationPlan.ID))
		if strings.TrimSpace(request.ArtifactsDir) == "" {
			artifacts = filepath.Join(os.TempDir(), "aip-baseline-observation", observationPlan.ID)
		}
		receipt := observation.Run(ctx, observer, observation.Request{
			WorkspaceRoot: request.Workspace.Root, ArtifactsDir: artifacts,
			Plan: observationPlan, Cases: caseByPlan[observationPlan.ID], Start: start,
		})
		if receipt.Status == observation.StatusBlocked || receipt.Status == observation.StatusManualReview {
			return nil, "", fmt.Errorf("verifier baseline observation %q is not mechanically reproducible: %s", observationPlan.ID, receipt.StopReason)
		}
		if caseID, actionID := failedObservationAction(receipt); actionID != "" {
			return nil, "", fmt.Errorf("verifier-observation-setup-invalid: plan=%s case=%s action=%s", observationPlan.ID, caseID, actionID)
		}
		if caseID, assertionID := failedObservationAssertion(receipt); assertionID != "" {
			return nil, "", fmt.Errorf("verifier-observation-setup-invalid: plan=%s case=%s assertion=%s", observationPlan.ID, caseID, assertionID)
		}
		switch plan.Mode {
		case contract.VerificationGeneratedFailure, contract.VerificationExistingFailure:
			observedFailure = observedFailure || !receipt.Passed
		case contract.VerificationRegressionOnly:
			if !receipt.Passed {
				return nil, "", fmt.Errorf("regression observation baseline failed: %s", observationPlan.ID)
			}
		}
		receipts = append(receipts, receipt)
	}
	if (plan.Mode == contract.VerificationGeneratedFailure || plan.Mode == contract.VerificationExistingFailure) && !observedFailure {
		return nil, "", errors.New("verifier-observation-did-not-fail: all-plans")
	}
	hash, err := observationOutcomeSHA256(receipts)
	if err != nil {
		return nil, "", err
	}
	return receipts, hash, nil
}

func failedObservationAction(receipt observation.Receipt) (string, string) {
	for _, interaction := range receipt.Cases {
		for _, action := range interaction.Actions {
			if !action.Passed {
				return interaction.CaseID, action.ActionID
			}
		}
	}
	return "", ""
}

func failedObservationAssertion(receipt observation.Receipt) (string, string) {
	for _, interaction := range receipt.Cases {
		for _, assertion := range interaction.Assertions {
			if !assertion.Passed && strings.TrimSpace(assertion.Error) != "" {
				return interaction.CaseID, assertion.AssertionID
			}
		}
	}
	return "", ""
}

func commandFailed(results []CommandResult, commandID string) bool {
	result, ok := commandResultByID(results, commandID)
	return !ok || commandResultFailed(result)
}

func commandResultByID(results []CommandResult, commandID string) (CommandResult, bool) {
	for _, result := range results {
		if result.ID == commandID {
			return result, true
		}
	}
	return CommandResult{}, false
}

func commandResultFailed(result CommandResult) bool {
	return result.TimedOut || result.ExitCode != 0
}

func sameCommandFailureEvidence(before, after CommandResult) bool {
	return before.ID == after.ID &&
		before.Command == after.Command &&
		before.ExitCode == after.ExitCode &&
		before.TimedOut == after.TimedOut &&
		before.Stdout == after.Stdout &&
		before.Stderr == after.Stderr
}

// generatedAcceptanceUnavailableDependency rejects a verifier-owned red test
// that can only fail because the selected runtime lacks an external Python
// module. A missing project module that the approved scope creates remains a
// valid greenfield red signal.
func generatedAcceptanceUnavailableDependency(result CommandResult, scope contract.ScopeProposal) string {
	module := pythonMissingModuleName(result)
	if module == "" || scopeProvidesPythonModule(scope, module) {
		return ""
	}
	return module
}

func pythonMissingModuleName(result CommandResult) string {
	const marker = "no module named"
	output := strings.ToLower(strings.Join([]string{result.Stdout, result.Stderr}, "\n"))
	index := strings.Index(output, marker)
	if index < 0 {
		return ""
	}
	tail := strings.TrimLeft(output[index+len(marker):], " \t:'\"`")
	end := 0
	for end < len(tail) {
		character := tail[end]
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') || character == '_' || character == '.' {
			end++
			continue
		}
		break
	}
	return strings.Trim(tail[:end], ".")
}

func scopeProvidesPythonModule(scope contract.ScopeProposal, module string) bool {
	module = strings.Split(strings.TrimSpace(module), ".")[0]
	if module == "" {
		return false
	}
	paths := append(append([]string(nil), scope.CreatePaths...), scope.WritePaths...)
	for _, path := range paths {
		clean := filepath.ToSlash(filepath.Clean(path))
		for _, segment := range strings.Split(clean, "/") {
			name := strings.TrimSuffix(segment, filepath.Ext(segment))
			if strings.EqualFold(name, module) {
				return true
			}
		}
	}
	return false
}

func samePathSet(left, right []string) bool {
	left = contract.NormalizeStrings(left)
	right = contract.NormalizeStrings(right)
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if filepath.ToSlash(filepath.Clean(left[i])) != filepath.ToSlash(filepath.Clean(right[i])) {
			return false
		}
	}
	return true
}

func rawSHA256(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
