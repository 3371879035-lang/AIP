package semantic

import "testing"

func validInput() (RequirementRevision, AcceptanceRevision, Implementation) {
	r := RequirementRevision{ID: "req-rev-1", Version: 1, Status: Frozen, Source: SourceRecord{RawRequest: "reverse text"}, Requirements: []Requirement{{ID: "req-1", Description: "reverse text"}}}
	a := AcceptanceRevision{ID: "acc-rev-1", RequirementRevisionID: r.ID, Status: Frozen,
		Cases:      []BehaviorCase{{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: "positive", Given: "abc", When: "reverse", Then: "cba"}, {ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: "boundary", Given: "empty", When: "reverse", Then: "empty"}},
		Assertions: []Acceptance{{ID: "assert-1", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"positive", "boundary"}, Mode: "command", Description: "reversal behavior holds", Expected: "all cases pass"}}}
	i := Implementation{Kind: "pure_function", PureFunctions: []PureFunction{{ID: "reverse", Parameters: map[string]ValueType{"input": TypeString}, Returns: TypeString, Body: Expr{Kind: "parameter", Type: TypeString, Name: "input"}}}}
	return r, a, i
}

func TestCompileIsDeterministic(t *testing.T) {
	r, a, i := validInput()
	one, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	two, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	if one.ProgramSHA256 != two.ProgramSHA256 || one.GraphSHA256 != two.GraphSHA256 || one.Program.ID != two.Program.ID {
		t.Fatalf("compile is not deterministic: %+v vs %+v", one, two)
	}
	if len(one.Program.Execution) != 7 {
		t.Fatalf("execution graph length = %d", len(one.Program.Execution))
	}
}

func TestCompileReturnsAuthoritativeBehaviorProgram(t *testing.T) {
	r, a, i := validInput()
	compiled, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	var program BehaviorProgram = compiled.Program
	if program.Authority != BehaviorProgramAuthority {
		t.Fatalf("behavior program authority = %q", program.Authority)
	}
}

func TestCompileSeparatesSemanticAndAuditHashes(t *testing.T) {
	r, a, i := validInput()
	r.Source = SourceRecord{ID: "source-a", RawRequest: "please reverse text", Evidence: []string{"issue:1"}}
	one, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}

	r.Source = SourceRecord{ID: "source-b", RawRequest: "把文本倒过来", Evidence: []string{"chat:2"}}
	two, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	if one.SemanticSHA256 == "" || one.AuditSHA256 == "" {
		t.Fatalf("missing semantic or audit hash: %#v", one)
	}
	if one.SemanticSHA256 != two.SemanticSHA256 {
		t.Fatalf("equivalent semantics produced different hashes: %s != %s", one.SemanticSHA256, two.SemanticSHA256)
	}
	if one.AuditSHA256 == two.AuditSHA256 {
		t.Fatal("different source records produced the same audit hash")
	}
}

func TestCompileSemanticHashIgnoresReferenceNames(t *testing.T) {
	r, a, i := validInput()
	one, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}

	r.ID = "requirements-renamed"
	r.Requirements[0].ID = "requirement-renamed"
	a.ID = "acceptance-renamed"
	a.RequirementRevisionID = r.ID
	for index := range a.Cases {
		a.Cases[index].ID = "case-renamed-" + a.Cases[index].Kind
		a.Cases[index].RequirementIDs = []string{r.Requirements[0].ID}
	}
	a.Assertions[0].ID = "assertion-renamed"
	a.Assertions[0].RequirementIDs = []string{r.Requirements[0].ID}
	a.Assertions[0].BehaviorIDs = []string{a.Cases[0].ID, a.Cases[1].ID}
	two, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	if one.SemanticSHA256 != two.SemanticSHA256 {
		t.Fatalf("alpha-equivalent programs produced different semantic hashes: %s != %s", one.SemanticSHA256, two.SemanticSHA256)
	}
	if one.GraphSHA256 != two.GraphSHA256 {
		t.Fatalf("alpha-equivalent programs produced different graph hashes: %s != %s", one.GraphSHA256, two.GraphSHA256)
	}
	if one.AuditSHA256 == two.AuditSHA256 {
		t.Fatal("renamed audit records unexpectedly produced the same audit hash")
	}
}

func TestCompileRejectsUncoveredRequirementAndUnfrozenAcceptance(t *testing.T) {
	r, a, i := validInput()
	r.Requirements = append(r.Requirements, Requirement{ID: "req-2", Description: "missing behavior"})
	if _, err := Compile(r, a, i); err == nil {
		t.Fatal("uncovered requirement accepted")
	}
	r, a, i = validInput()
	a.Status = Draft
	if _, err := Compile(r, a, i); err == nil {
		t.Fatal("unfrozen acceptance accepted")
	}
}

func TestCompileRejectsUnknownsAndMissingAssertion(t *testing.T) {
	r, a, i := validInput()
	r.Unknowns = []string{"whether errors are retried"}
	if _, err := Compile(r, a, i); err == nil {
		t.Fatal("unresolved unknown accepted")
	}
	r, a, i = validInput()
	a.Assertions = nil
	if _, err := Compile(r, a, i); err == nil {
		t.Fatal("requirement without assertion accepted")
	}
}

func TestCompileBuildsRequirementCoverageMatrix(t *testing.T) {
	r, a, i := validInput()
	result, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	if result.CoverageSHA256 == "" || len(result.Coverage.Rows) != 1 {
		t.Fatalf("missing coverage evidence: %#v", result)
	}
	row := result.Coverage.Rows[0]
	if row.RequirementID != "req-1" || len(row.BehaviorIDs) != 2 || len(row.AssertionIDs) != 1 || len(row.Verification) != 1 {
		t.Fatalf("unexpected coverage row: %#v", row)
	}
}

func TestCompileRejectsRequirementWithoutProvenanceOrVerification(t *testing.T) {
	r, a, i := validInput()
	r.Source = SourceRecord{}
	if _, err := Compile(r, a, i); err == nil {
		t.Fatal("requirement without provenance was accepted")
	}
	r, a, i = validInput()
	a.Assertions[0].Mode = ""
	if _, err := Compile(r, a, i); err == nil {
		t.Fatal("requirement without verification mode was accepted")
	}
}
