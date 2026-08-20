package graph

import (
	"strings"
	"testing"
)

func TestValidateClaimSetRequiresHarnessAndCheckerForVerifiedClaims(t *testing.T) {
	evidence := []ClaimEvidence{{ID: "harness", Kind: "harness", SupportsVerified: true}, {ID: "checker", Kind: "checker", SupportsVerified: true}}
	valid := L1DeliveryReport{Claims: []DeliveryClaim{{Statement: "tests passed", Status: ClaimVerified, EvidenceIDs: []string{"harness", "checker"}}}, EvidenceIDs: []string{"harness", "checker"}}
	if err := ValidateClaimSet(valid, evidence); err != nil {
		t.Fatal(err)
	}
	invalid := valid
	invalid.Claims[0].EvidenceIDs = []string{"harness"}
	if err := ValidateClaimSet(invalid, evidence); err == nil {
		t.Fatal("verified claim without checker was accepted")
	}
	invalid = valid
	invalid.Claims[0].EvidenceIDs = []string{"hidden-overlay"}
	if err := ValidateClaimSet(invalid, evidence); err == nil {
		t.Fatal("hidden evidence was accepted")
	}
}

func TestDowngradeUncorroboratedVerifiedClaimsNeverAddsEvidence(t *testing.T) {
	evidence := []ClaimEvidence{{ID: "harness", Kind: "harness", SupportsVerified: true}, {ID: "checker", Kind: "checker", SupportsVerified: true}}
	report := L1DeliveryReport{Claims: []DeliveryClaim{
		{Statement: "command completed", Status: ClaimVerified, EvidenceIDs: []string{"harness"}},
		{Statement: "overall verification passed", Status: ClaimVerified, EvidenceIDs: []string{"harness", "checker"}},
	}}
	normalized, downgraded := DowngradeUncorroboratedVerifiedClaims(report, evidence)
	if len(downgraded) != 1 || normalized.Claims[0].Status != ClaimPartial || normalized.Claims[1].Status != ClaimVerified {
		t.Fatalf("unexpected normalization: report=%#v downgraded=%#v", normalized, downgraded)
	}
	if got := normalized.Claims[0].EvidenceIDs; len(got) != 1 || got[0] != "harness" {
		t.Fatalf("normalization invented evidence: %#v", got)
	}
}

func TestValidateDeliveryExplanationRequiresGreenfieldModulesAndRealChangedFiles(t *testing.T) {
	context := L1DeliveryContext{WorkKind: DeliveryGreenfield, Goal: "create helper", CreatePaths: []string{"helper.py"}, Forecast: DeliveryForecast{Low: 0.6, High: 0.8, RecordedBeforeRun: true}}
	publication := L3OutcomePublication{ChangedPaths: []string{"helper.py", "test_helper.py"}}
	report := L1DeliveryReport{
		WorkKind: DeliveryGreenfield, Summary: "Created a bounded helper.", Forecast: context.Forecast,
		Modules: []DeliveryModule{{Name: "helper", Purpose: "provide the requested behavior", Files: []string{"helper.py"}, Functions: []string{"normalize input"}}},
		FileChanges: []DeliveryFileChange{
			{Path: "helper.py", ChangeKind: "created", Purpose: "implementation", Details: []string{"adds normalize"}},
			{Path: "test_helper.py", ChangeKind: "created", Purpose: "verification", Details: []string{"covers normalize"}},
		},
		Decisions: []DeliveryDecision{{Choice: "small module", Why: "bounded scope", Basis: []string{"frozen task"}, Benefits: []string{"simple"}, Drawbacks: []string{"narrow"}, Alternatives: []string{"inline implementation"}, Risks: []string{"edge cases"}, Mitigations: []string{"tests"}, Reversibility: "delete the new file"}},
	}
	if err := ValidateDeliveryExplanation(report, context, publication); err != nil {
		t.Fatal(err)
	}
	report.FileChanges[0].Path = "invented.py"
	if err := ValidateDeliveryExplanation(report, context, publication); err == nil {
		t.Fatal("delivery explanation accepted an unchanged file")
	}
}

func TestValidateDeliveryExplanationSeparatesVerifierAcceptanceAssets(t *testing.T) {
	context := L1DeliveryContext{WorkKind: DeliveryGreenfield, Goal: "create helper", CreatePaths: []string{"helper.py", "test_helper.py"}}
	publication := L3OutcomePublication{
		ChangedPaths:       []string{"helper.py", "test_helper.py"},
		WorkerChangedPaths: []string{"helper.py"},
		AcceptancePaths:    []string{"test_helper.py"},
	}
	report := L1DeliveryReport{
		WorkKind: DeliveryGreenfield, Summary: "Created the helper and its frozen acceptance asset.",
		Modules:            []DeliveryModule{{Name: "helper", Purpose: "provide the requested behavior", Files: []string{"helper.py"}, Functions: []string{"normalize input"}}},
		FileChanges:        []DeliveryFileChange{{Path: "helper.py", ChangeKind: "created", Purpose: "implementation", Details: []string{"adds normalize"}}},
		VerificationAssets: []DeliveryFileChange{{Path: "test_helper.py", ChangeKind: "created", Purpose: "Verifier acceptance", Details: []string{"checks normalize"}}},
		Decisions:          []DeliveryDecision{{Choice: "small module", Why: "bounded scope", Basis: []string{"frozen task"}, Benefits: []string{"simple"}, Drawbacks: []string{"narrow"}, Alternatives: []string{"inline implementation"}, Risks: []string{"edge cases"}, Mitigations: []string{"tests"}, Reversibility: "delete the new file"}},
	}
	if err := ValidateDeliveryExplanation(report, context, publication); err != nil {
		t.Fatal(err)
	}
	report.FileChanges = append(report.FileChanges, DeliveryFileChange{Path: "test_helper.py", ChangeKind: "created", Purpose: "incorrect ownership", Details: []string{"acceptance"}})
	if err := ValidateDeliveryExplanation(report, context, publication); err == nil {
		t.Fatal("delivery explanation treated a Verifier acceptance asset as Worker code")
	}
}

func TestValidateDeliveryExplanationRequiresLocationsForExistingCode(t *testing.T) {
	context := L1DeliveryContext{WorkKind: DeliveryModification, Goal: "fix retry"}
	publication := L3OutcomePublication{ChangedPaths: []string{"retry.go"}}
	report := L1DeliveryReport{
		WorkKind: DeliveryModification, Summary: "Changed retry behavior.",
		FileChanges: []DeliveryFileChange{{Path: "retry.go", ChangeKind: "modified", Purpose: "fix retry", Details: []string{"bounds retries"}}},
		Decisions:   []DeliveryDecision{{Choice: "bounded retries", Why: "avoid loops", Basis: []string{"failure"}, Benefits: []string{"terminates"}, Drawbacks: []string{"may stop early"}, Alternatives: []string{"time budget"}, Risks: []string{"transient failure"}, Mitigations: []string{"clear error"}, Reversibility: "revert the change"}},
	}
	if err := ValidateDeliveryExplanation(report, context, publication); err == nil {
		t.Fatal("existing-code delivery omitted code locations")
	}
	report.FileChanges[0].Locations = []string{"RetryPolicy.Next"}
	if err := ValidateDeliveryExplanation(report, context, publication); err != nil {
		t.Fatal(err)
	}
}

func TestValidateDeliveryExplanationNamesIncompleteDecisionAndFields(t *testing.T) {
	context := L1DeliveryContext{WorkKind: DeliveryModification, Goal: "add acceptance coverage"}
	publication := L3OutcomePublication{ChangedPaths: []string{"test_feature.py"}}
	report := L1DeliveryReport{
		WorkKind: DeliveryModification, Summary: "Added acceptance coverage.",
		FileChanges: []DeliveryFileChange{{Path: "test_feature.py", ChangeKind: "modified", Purpose: "verify behavior", Locations: []string{"FeatureAcceptance"}, Details: []string{"adds an acceptance case"}}},
		Decisions:   []DeliveryDecision{{Choice: "extend the existing test", Why: "reuse the approved runner", Basis: []string{"approved command"}, Benefits: []string{"bounded"}, Drawbacks: []string{"narrow"}, Risks: []string{"hidden branches"}, Mitigations: []string{"run the suite"}, Reversibility: "remove the test class"}},
	}
	err := ValidateDeliveryExplanation(report, context, publication)
	if err == nil {
		t.Fatal("delivery explanation accepted a decision without alternatives")
	}
	message := err.Error()
	for _, want := range []string{`decision 1`, `extend the existing test`, `alternatives`} {
		if !strings.Contains(message, want) {
			t.Fatalf("validation error %q omitted %q", message, want)
		}
	}
}
