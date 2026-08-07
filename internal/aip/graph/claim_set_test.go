package graph

import "testing"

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
