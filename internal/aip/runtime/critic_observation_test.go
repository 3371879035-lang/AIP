package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

type interactionCritic struct {
	cases  []contract.BehaviorCase
	hidden []contract.InteractionCase
}

func (c interactionCritic) Review(context.Context, CriticInput) (CriticResult, error) {
	return CriticResult{SessionID: "independent-critic", Cases: c.cases, InteractionCases: c.hidden}, nil
}

type patchCritic struct{ patch []byte }

func (c patchCritic) Review(context.Context, CriticInput) (CriticResult, error) {
	return CriticResult{
		SessionID: "independent-critic", HiddenPatch: c.patch, HiddenPaths: []string{"test.ps1"},
		Cases: []contract.BehaviorCase{{ID: "hidden", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "boundary", When: "checked", Then: "requirement holds"}},
	}, nil
}

type repairingPatchCritic struct {
	patch       []byte
	repairPatch []byte
	repairs     int
}

type sourceCapturingCritic struct {
	sources []CriticTestSource
}

func (c *sourceCapturingCritic) Review(_ context.Context, input CriticInput) (CriticResult, error) {
	c.sources = append([]CriticTestSource(nil), input.PublicTestSources...)
	return CriticResult{SessionID: "independent-critic", Findings: []string{"no mechanically testable gap"}}, nil
}

func (c *repairingPatchCritic) Review(context.Context, CriticInput) (CriticResult, error) {
	return patchCritic{patch: c.patch}.Review(context.Background(), CriticInput{})
}

func (c *repairingPatchCritic) RepairPatch(_ context.Context, input CriticInput, invalid CriticResult, validationError string) (CriticResult, error) {
	c.repairs++
	if !strings.Contains(string(input.PublicTestPatch), "public acceptance") {
		return CriticResult{}, errors.New("repair did not receive frozen public acceptance")
	}
	if !strings.Contains(validationError, "critic-hidden-test-patch-invalid") {
		return CriticResult{}, errors.New("repair did not receive mechanical validation evidence")
	}
	invalid.HiddenPatch = c.repairPatch
	invalid.SessionID = "independent-critic-repair"
	return invalid, nil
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

func TestPrepareHiddenOverlayRepairsUnapplicablePatchOnce(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	publicPatch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n+# public acceptance\n")
	validRepair := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1,2 +1,3 @@\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n # public acceptance\n+# hidden boundary\n")
	critic := &repairingPatchCritic{
		patch:       []byte("--- a/test.ps1\n+++ b/test.ps1\n@@ -99,1 +99,2 @@\n missing\n+bad\n"),
		repairPatch: validRepair,
	}
	plan := contract.AcceptancePlan{
		IntentID: "intent", Mode: contract.VerificationRegressionOnly, CommandID: "test", Frozen: true,
		Cases: []contract.BehaviorCase{{ID: "public", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "app", When: "checked", Then: "it works"}},
	}
	result, err := PrepareHiddenOverlay(context.Background(), HiddenOverlayPreparationRequest{
		Intent: contract.IntentDraft{ID: "intent", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "app works"}}},
		Plan:   plan, Workspace: workspace, PublicPatch: publicPatch, AllowedTestPaths: []string{"test.ps1"}, Critic: critic,
	})
	if err != nil {
		t.Fatal(err)
	}
	if critic.repairs != 1 || result.Overlay.SessionID != "independent-critic-repair" || string(result.Overlay.Patch) != string(validRepair) {
		t.Fatalf("bounded repair was not frozen: repairs=%d overlay=%+v", critic.repairs, result.Overlay)
	}
}

func TestPrepareHiddenOverlayPublishesPostPublicTestSourceToCritic(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	publicPatch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n+# frozen public acceptance\n")
	critic := &sourceCapturingCritic{}
	_, err = PrepareHiddenOverlay(context.Background(), HiddenOverlayPreparationRequest{
		Intent: contract.IntentDraft{ID: "intent", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "app works"}}},
		Plan: contract.AcceptancePlan{
			IntentID: "intent", Mode: contract.VerificationRegressionOnly, CommandID: "test", Frozen: true,
			Cases: []contract.BehaviorCase{{ID: "public", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "app", When: "checked", Then: "it works"}},
		},
		Workspace: workspace, PublicPatch: publicPatch, AllowedTestPaths: []string{"test.ps1"}, Critic: critic,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(critic.sources) != 1 || critic.sources[0].Path != "test.ps1" || critic.sources[0].Truncated ||
		!strings.Contains(critic.sources[0].Content, "frozen public acceptance") || critic.sources[0].SHA256 == "" {
		t.Fatalf("Critic did not receive the Host-captured post-public source: %+v", critic.sources)
	}
}

func TestPrepareHiddenOverlayStopsAfterOneInvalidPatchRepair(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	critic := &repairingPatchCritic{
		patch:       []byte("--- a/test.ps1\n+++ b/test.ps1\n@@ -99,1 +99,2 @@\n missing\n+bad\n"),
		repairPatch: []byte("--- a/test.ps1\n+++ b/test.ps1\n@@ -98,1 +98,2 @@\n missing-again\n+bad\n"),
	}
	publicPatch := []byte("diff --git a/test.ps1 b/test.ps1\n--- a/test.ps1\n+++ b/test.ps1\n@@ -1 +1,2 @@\n if ((Get-Content app.txt -Raw).Trim() -ne 'good') { exit 1 }\n+# public acceptance\n")
	_, err = PrepareHiddenOverlay(context.Background(), HiddenOverlayPreparationRequest{
		Intent:    contract.IntentDraft{ID: "intent", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "app works"}}},
		Workspace: workspace, PublicPatch: publicPatch, AllowedTestPaths: []string{"test.ps1"}, Critic: critic,
	})
	if err == nil || !strings.Contains(err.Error(), "critic-hidden-test-patch-invalid") || critic.repairs != 1 {
		t.Fatalf("invalid repair did not fail closed after one call: repairs=%d err=%v", critic.repairs, err)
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

func TestPrepareHiddenOverlayFreezesCriticOwnedBehaviorForRuntimeCounterexample(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	intent := contract.IntentDraft{ID: "intent", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "every invocation advances exactly one"}}}
	plan := contract.AcceptancePlan{
		IntentID: "intent", Mode: contract.VerificationGeneratedFailure, CommandID: "test", Frozen: true,
		Cases: []contract.BehaviorCase{
			{ID: "public", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "zero", When: "clicked once", Then: "one"},
			{ID: "public-preserve", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorRegression, Given: "the app starts", When: "observed", Then: "zero remains visible"},
		},
		InteractionCases:          []contract.InteractionCase{{ID: "public-click", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"public"}, PlanID: "windows", Actions: []contract.InteractionAction{{ID: "click", Kind: contract.InteractionInvoke, Selector: contract.InteractionSelector{AutomationID: "IncrementButton"}}}, Assertions: []contract.InteractionAssertion{{ID: "one", Kind: contract.InteractionEquals, Selector: contract.InteractionSelector{AutomationID: "CounterDisplay"}, Expected: "Count: 1"}}}},
		ObservationPlans:          []contract.ObservationPlan{{ID: "windows", Target: contract.ObservationWindows, StartCommandID: "start", CaseIDs: []string{"public-click"}}},
		ObservationBaselineSHA256: "public-baseline",
	}
	hiddenCase := contract.BehaviorCase{ID: "hidden-second", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "one", When: "clicked again", Then: "two"}
	hiddenInteraction := contract.InteractionCase{ID: "hidden-two", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"hidden-second"}, PlanID: "windows", Actions: []contract.InteractionAction{{ID: "click-1", Kind: contract.InteractionInvoke, Selector: contract.InteractionSelector{AutomationID: "IncrementButton"}}, {ID: "click-2", Kind: contract.InteractionInvoke, Selector: contract.InteractionSelector{AutomationID: "IncrementButton"}}}, Assertions: []contract.InteractionAssertion{{ID: "two", Kind: contract.InteractionEquals, Selector: contract.InteractionSelector{AutomationID: "CounterDisplay"}, Expected: "Count: 2"}}}
	result, err := PrepareHiddenOverlay(context.Background(), HiddenOverlayPreparationRequest{
		Intent: intent, Plan: plan, Workspace: workspace, Critic: interactionCritic{cases: []contract.BehaviorCase{hiddenCase}, hidden: []contract.InteractionCase{hiddenInteraction}},
		ArtifactsDir:      filepath.Join(t.TempDir(), "critic"),
		ObservationStarts: map[string]observation.StartSpec{"start": {CommandID: "start", Executable: "fixture"}},
		Observers:         map[semantic.InteractionTarget]observation.RuntimeObserver{semantic.TargetWindows: harnessObserver{fail: true}},
	})
	if err != nil {
		t.Fatalf("critic-owned hidden behavior was rejected: %v", err)
	}
	if len(result.Overlay.Cases) != 1 || result.Overlay.Cases[0].ID != "hidden-second" || result.Overlay.SHA256 == "" {
		t.Fatalf("critic-owned behavior was not frozen into the overlay: %+v", result.Overlay)
	}
	if err := validateFrozenHiddenOverlay(result.Overlay); err != nil {
		t.Fatalf("critic-owned hidden overlay is invalid: %v", err)
	}
}
