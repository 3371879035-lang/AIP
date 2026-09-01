package scope

import (
	"errors"
	"testing"

	"reasonix/internal/aip/contract"
)

func fixture() TrustedContract {
	return TrustedContract{
		ProjectRoot:    "C:/workspace/project",
		SnapshotSHA256: "snapshot",
		ReadPaths:      []string{"src/a.go", "src/a_test.go"},
		WritePaths:     []string{"src/a.go"},
		CreatePaths:    []string{"src/new_test.go"},
		Commands:       []TrustedCommand{{ID: "test", Command: "go test ./..."}},
		ProtectedPaths: []string{".git", ".env"},
	}
}

func TestProposeCannotExpandTrustedPathsOrCommands(t *testing.T) {
	_, err := Propose(fixture(), Candidate{WritePaths: []string{"src/other.go"}})
	if !errors.Is(err, ErrScopeExpansionRequired) {
		t.Fatalf("error = %v, want scope expansion", err)
	}
	_, err = Propose(fixture(), Candidate{WritePaths: []string{"src/a.go"}, CommandIDs: []string{"publish"}})
	if !errors.Is(err, ErrScopeExpansionRequired) {
		t.Fatalf("error = %v, want command scope expansion", err)
	}
}

func TestProposeAndApprovalBindSnapshotAndHash(t *testing.T) {
	p, err := Propose(fixture(), Candidate{ID: "scope-1", WritePaths: []string{"src/a.go"}, CommandIDs: []string{"test"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Risk != contract.ScopeLow {
		t.Fatalf("risk = %q, want low", p.Risk)
	}
	a, err := Approve(p, "user", "nonce")
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateApproval(p, a, "snapshot"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateApproval(p, a, "changed"); err == nil {
		t.Fatal("stale approval unexpectedly validated")
	}
}

func TestRiskFactsDoNotTreatOneDependencyFilenameAsAuthorityViolation(t *testing.T) {
	trusted := fixture()
	trusted.WritePaths = append(trusted.WritePaths, "package.json")
	p, err := Propose(trusted, Candidate{WritePaths: []string{"package.json"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Risk != contract.ScopeLow || len(p.BlockedReasons) != 0 {
		t.Fatalf("one authorized file was classified by filename instead of impact facts: %+v", p)
	}
	if p.RiskFacts.AffectedPathCount != 1 || len(p.RiskFacts.AffectedPaths) != 1 {
		t.Fatalf("risk facts = %+v, want one affected path", p.RiskFacts)
	}
}

func TestExternalEffectIsHighRiskFactButScopePackageDoesNotDecideForUser(t *testing.T) {
	p, err := Propose(fixture(), Candidate{
		WritePaths: []string{"src/a.go"}, CommandIDs: []string{"test"},
		NetworkPublish: true, NetworkDestinations: []string{"https://example.invalid/upload"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Risk != contract.ScopeHigh || !p.RiskFacts.DataLeavesMachine || len(p.BlockedReasons) != 0 {
		t.Fatalf("external effect facts = %+v, proposal = %+v", p.RiskFacts, p)
	}
	if _, err := Approve(p, "aip-host", "nonce"); err != nil {
		t.Fatalf("scope package took product approval ownership: %v", err)
	}
}
