package runtime

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

type interactionCritic struct{ hidden []contract.InteractionCase }

func (c interactionCritic) Review(context.Context, CriticInput) (CriticResult, error) {
	return CriticResult{SessionID: "independent-critic", InteractionCases: c.hidden}, nil
}

type patchCritic struct{ patch []byte }

func (c patchCritic) Review(context.Context, CriticInput) (CriticResult, error) {
	return CriticResult{
		SessionID: "independent-critic", HiddenPatch: c.patch, HiddenPaths: []string{"test.ps1"},
		Cases: []contract.BehaviorCase{{ID: "hidden", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "boundary", When: "checked", Then: "requirement holds"}},
	}, nil
}

func TestPrepareHiddenOverlayRejectsUnapplicablePatchBeforeWorker(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = PrepareHiddenOverlay(context.Background(), HiddenOverlayPreparationRequest{
		Intent:    contract.IntentDraft{ID: "intent", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "app works"}}},
		Workspace: workspace, AllowedTestPaths: []string{"test.ps1"},
		Critic: patchCritic{patch: []byte("--- a/test.ps1\n+++ b/test.ps1\n@@ -99,1 +99,2 @@\n missing\n+bad\n")},
	})
	if err == nil || !strings.Contains(err.Error(), "critic-hidden-test-patch-invalid") {
		t.Fatalf("unapplicable hidden patch reached the worker boundary: %v", err)
	}
}

func TestPrepareHiddenOverlayFreezesReproducibleRuntimeCounterexample(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	intent := contract.IntentDraft{ID: "intent", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "status is visible"}}}
	plan := contract.AcceptancePlan{
		IntentID: "intent", Mode: contract.VerificationGeneratedFailure, CommandID: "test", Frozen: true,
		Cases: []contract.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "page", When: "opened", Then: "status visible"},
			{ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "empty", When: "opened", Then: "status visible"},
		},
		InteractionCases: []contract.InteractionCase{{
			ID: "public", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"positive"}, PlanID: "web",
			Actions:    []contract.InteractionAction{{ID: "open", Kind: contract.InteractionNavigate, Path: "/"}},
			Assertions: []contract.InteractionAssertion{{ID: "status", Kind: contract.InteractionExists, Selector: contract.InteractionSelector{Role: "status"}}},
		}},
		ObservationPlans:          []contract.ObservationPlan{{ID: "web", Target: contract.ObservationWeb, StartCommandID: "serve", CaseIDs: []string{"public"}}},
		ObservationBaselineSHA256: "public-baseline",
	}
	hidden := []contract.InteractionCase{{
		ID: "hidden-empty", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"boundary"}, PlanID: "web",
		Actions:    []contract.InteractionAction{{ID: "open-empty", Kind: contract.InteractionNavigate, Path: "/empty"}},
		Assertions: []contract.InteractionAssertion{{ID: "empty-status", Kind: contract.InteractionContains, Selector: contract.InteractionSelector{Role: "status"}, Expected: "Empty"}},
	}}
	result, err := PrepareHiddenOverlay(context.Background(), HiddenOverlayPreparationRequest{
		Intent: intent, Plan: plan, Workspace: workspace, Critic: interactionCritic{hidden: hidden},
		ArtifactsDir:      filepath.Join(t.TempDir(), "critic"),
		ObservationStarts: map[string]observation.StartSpec{"serve": {CommandID: "serve", Executable: "fixture", BaseURL: "http://127.0.0.1:4312"}},
		Observers:         map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWeb: harnessObserver{fail: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Overlay.SHA256 == "" || result.Overlay.ObservationBaselineSHA256 == "" || len(result.Overlay.InteractionCases) != 1 {
		t.Fatalf("hidden interaction was not frozen: %+v", result)
	}
	if err := validateFrozenHiddenOverlay(result.Overlay); err != nil {
		t.Fatalf("frozen hidden interaction is invalid: %v", err)
	}
}
