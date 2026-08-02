package semantic

import "testing"

func TestAlphaRenameSelfHostDiagnosticIsDevelopmentEvidenceOnly(t *testing.T) {
	requirements, acceptance, implementation := validInput()
	renamedRequirements, renamedAcceptance := requirements, acceptance
	renamedRequirements.ID = "renamed-requirement-revision"
	renamedRequirements.Requirements = append([]Requirement(nil), requirements.Requirements...)
	renamedRequirements.Requirements[0].ID = "renamed-requirement"
	renamedAcceptance.ID = "renamed-acceptance-revision"
	renamedAcceptance.RequirementRevisionID = renamedRequirements.ID
	renamedAcceptance.Cases = append([]BehaviorCase(nil), acceptance.Cases...)
	for index := range renamedAcceptance.Cases {
		renamedAcceptance.Cases[index].ID = "renamed-case-" + renamedAcceptance.Cases[index].Kind
		renamedAcceptance.Cases[index].RequirementIDs = []string{renamedRequirements.Requirements[0].ID}
	}
	renamedAcceptance.Assertions = append([]Acceptance(nil), acceptance.Assertions...)
	renamedAcceptance.Assertions[0].ID = "renamed-assertion"
	renamedAcceptance.Assertions[0].RequirementIDs = []string{renamedRequirements.Requirements[0].ID}
	renamedAcceptance.Assertions[0].BehaviorIDs = []string{renamedAcceptance.Cases[0].ID, renamedAcceptance.Cases[1].ID}

	record, err := DiagnoseAlphaRename(requirements, acceptance, renamedRequirements, renamedAcceptance, implementation)
	if err != nil {
		t.Fatal(err)
	}
	if !record.DevelopmentEvidence || record.ExternalEvidence || !record.DefectReproduced || !record.FixVerified {
		t.Fatalf("diagnostic = %+v", record)
	}
}
