package verification

import (
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/semantic"
)

func TestValidateProposalRejectsProductionPath(t *testing.T) {
	proposal := TestProposal{
		SessionID:     "verifier-1",
		BehaviorCases: []contract.BehaviorCase{{ID: "case-1", Given: "x", When: "y", Then: "z"}},
		PublicPaths:   []string{"app.py"},
	}
	if err := ValidateProposal(proposal, []string{"tests/test_app.py"}, HiddenOverlay{}); err == nil {
		t.Fatal("verifier proposal modified a production path")
	}
}

func TestValidateProposalRejectsHiddenOverlayLeak(t *testing.T) {
	proposal := TestProposal{
		SessionID:     "verifier-1",
		BehaviorCases: []contract.BehaviorCase{{ID: "case-1", Given: "x", When: "y", Then: "z"}},
		PublicPaths:   []string{"tests/test_app.py"},
		UnifiedDiff:   []byte("secret hidden assertion"),
	}
	if err := ValidateProposal(proposal, []string{"tests/test_app.py"}, HiddenOverlay{TestContent: "secret hidden assertion"}); err == nil {
		t.Fatal("hidden overlay leaked into worker-facing proposal")
	}
}

func TestFreezeTestsProducesImmutableMetadata(t *testing.T) {
	plan := contract.AcceptancePlan{IntentID: "intent-1", Frozen: true, Cases: []contract.BehaviorCase{{ID: "case-1", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "x", When: "y", Then: "z"}}}
	proposal := TestProposal{SessionID: "verifier-1", BehaviorCases: plan.Cases, PublicPaths: []string{"tests/test_app.py"}}
	frozen, err := FreezeTests(plan, proposal, []string{"tests/test_app.py"}, "public-hash", "hidden-hash")
	if err != nil {
		t.Fatal(err)
	}
	if !frozen.Frozen || frozen.PlanHash == "" || frozen.PublicPatchSHA != "public-hash" || frozen.OverlaySHA != "hidden-hash" {
		t.Fatalf("unexpected frozen tests: %+v", frozen)
	}
}

func TestFreezeVerifierOutputRequiresBaselineFailure(t *testing.T) {
	revision := semantic.RequirementRevision{ID: "req-rev-1", Requirements: []semantic.Requirement{{ID: "req-1", Description: "behavior"}}}
	input := VerifierInput{SessionID: "verifier-1", Source: semantic.SourceRecord{ID: "source-1", RawRequest: "behavior"}, Requirements: revision, AllowedTestPaths: []string{"tests/test_app.py"}}
	proposal := TestProposal{SessionID: "verifier-1", BehaviorCases: []contract.BehaviorCase{
		{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "input", When: "call", Then: "output"},
		{ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "call", Then: "safe"},
	}, PublicPaths: []string{"tests/test_app.py"}}
	if _, err := FreezeVerifierOutput(input, proposal, contract.VerificationGeneratedFailure, "behavior-test", []BaselineResult{{CommandID: "behavior-test", ExitCode: 0}}, HiddenOverlay{}); err == nil {
		t.Fatal("verifier froze a test that was green on baseline")
	}
	frozen, err := FreezeVerifierOutput(input, proposal, contract.VerificationGeneratedFailure, "behavior-test", []BaselineResult{{CommandID: "behavior-test", ExitCode: 1}}, HiddenOverlay{})
	if err != nil || !frozen.Frozen || frozen.PlanHash == "" {
		t.Fatalf("valid verifier output rejected: %v", err)
	}
}
