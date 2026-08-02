package runtime

import (
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/scope"
)

func compileFixture(t *testing.T) (CompileInput, contract.Program) {
	t.Helper()
	trusted := scope.TrustedContract{
		ProjectRoot:    "C:/workspace/project",
		SnapshotSHA256: "snapshot",
		ReadPaths:      []string{"src/a.go", "src/a_test.go"},
		WritePaths:     []string{"src/a.go"},
		Commands:       []scope.TrustedCommand{{ID: "test", Command: "go test ./..."}},
	}
	sp, err := scope.Propose(trusted, scope.Candidate{ID: "scope", ReadPaths: trusted.ReadPaths, WritePaths: trusted.WritePaths, CommandIDs: []string{"test"}})
	if err != nil {
		t.Fatal(err)
	}
	approval, err := scope.Approve(sp, "user", "nonce")
	if err != nil {
		t.Fatal(err)
	}
	in := CompileInput{
		Brief:    contract.IdeaBrief{ID: "brief", IntentSummary: "Fix retry behavior", Requirements: []string{"retry once after a transient failure"}, EvidenceRefs: []string{"source:a"}},
		Proposal: ChangeProposal{IntentSummary: "Fix retry behavior", CandidatePaths: []string{"src/a.go"}},
		Scope:    sp, Approval: approval, CurrentSnapshot: "snapshot",
	}
	p, _, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	return in, p
}

func TestCompileIsDeterministicAndComplete(t *testing.T) {
	in, first := compileFixture(t)
	second, manifest, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	h1, _ := contract.SHA256(first)
	h2, _ := contract.SHA256(second)
	if h1 != h2 || h1 != manifest.ProgramSHA256 {
		t.Fatalf("program hashes differ: %s %s %s", h1, h2, manifest.ProgramSHA256)
	}
	if len(first.Tasks) != 8 || first.Tasks[0].Kind != "inspect" {
		t.Fatalf("unexpected deterministic task graph: %+v", first.Tasks)
	}
	if err := ValidateProgram(first); err != nil {
		t.Fatal(err)
	}
}

func TestCompileUsesFrozenIntentAcceptance(t *testing.T) {
	in, _ := compileFixture(t)
	in.Intent = contract.IntentDraft{
		ID: "intent-1", Goal: "parse retry minutes", ObservableOutcomes: []string{"2m returns 120"},
		Requirements: []contract.IntentRequirement{{ID: "req-minutes", Description: "convert minute suffixes to seconds"}},
	}
	in.Acceptance = contract.AcceptanceBundle{
		IntentID: "intent-1", Frozen: true,
		Criteria: []contract.AcceptanceCriterion{{ID: "criterion-minutes", RequirementIDs: []string{"req-minutes"}, Kind: "command", CommandID: "test", Description: "minute suffix test passes", Expected: "pytest exits 0"}},
	}
	program, manifest, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	if program.Outcome != "parse retry minutes" || len(program.Requirements) != 1 || program.Requirements[0].ID != "req-minutes" {
		t.Fatalf("program intent mapping = %+v", program)
	}
	if len(program.Assertions) != 1 || program.Assertions[0].ID != "criterion-minutes" || manifest.IntentSHA256 == "" {
		t.Fatalf("program acceptance mapping = %+v manifest=%+v", program.Assertions, manifest)
	}

	in.Intent.Unknowns = []contract.IntentUnknown{{ID: "u1", Impact: contract.ImpactHigh, Question: "Which behavior?"}}
	if _, _, err := Compile(in); err == nil {
		t.Fatal("compile accepted unresolved high-impact intent")
	}
}

func TestValidateProgramRejectsCycleAndMissingAssertion(t *testing.T) {
	_, p := compileFixture(t)
	p.Tasks[0].DependsOn = []string{p.Tasks[len(p.Tasks)-1].ID}
	if err := ValidateProgram(p); err == nil {
		t.Fatal("cycle was accepted")
	}
	_, p = compileFixture(t)
	p.Assertions = nil
	if err := ValidateProgram(p); err == nil {
		t.Fatal("requirement without assertion was accepted")
	}
}

func TestStateMachineRejectsSkippedSafetyStages(t *testing.T) {
	if err := Transition(contract.StateChat, contract.StateAligning); err != nil {
		t.Fatal(err)
	}
	if err := Transition(contract.StateAligning, contract.StateGuiding); err != nil {
		t.Fatal(err)
	}
	if err := Transition(contract.StateGuiding, contract.StateNeedsInput); err != nil {
		t.Fatal(err)
	}
	if err := Transition(contract.StateNeedsInput, contract.StateAligning); err != nil {
		t.Fatal(err)
	}
	if err := Transition(contract.StateCompiled, contract.StateExecuting); err == nil {
		t.Fatal("compiled program skipped precheck")
	}
}
