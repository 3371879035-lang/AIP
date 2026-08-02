package runtime

import (
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/semantic"
)

func canonicalProjectionInput(t *testing.T) (semantic.CompileResult, contract.ScopeProposal) {
	t.Helper()
	requirements := semantic.RequirementRevision{
		ID: "req-rev-1", Version: 1, Status: semantic.Frozen,
		Source:       semantic.SourceRecord{RawRequest: "normalize a title"},
		Requirements: []semantic.Requirement{{ID: "req-1", Description: "normalize a title", SourceRefs: []string{"source:user-request"}}},
	}
	acceptance := semantic.AcceptanceRevision{
		ID: "acc-rev-1", RequirementRevisionID: requirements.ID, Status: semantic.Frozen,
		Cases: []semantic.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: "positive", Given: "Hello World", When: "normalize", Then: "hello-world"},
			{ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: "boundary", Given: "---", When: "normalize", Then: "empty"},
		},
		Assertions: []semantic.Acceptance{{ID: "assert-1", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"positive", "boundary"}, Mode: "command", CommandID: "test", Description: "examples pass", Expected: "exit 0"}},
	}
	implementation := semantic.Implementation{Kind: "repository_change", Repository: []semantic.RepositoryChange{{
		ID: "change-1", TargetBehavior: []string{"req-1"}, ReadPaths: []string{"string_tools.py", "test_string_tools.py"},
		WritePaths: []string{"string_tools.py"}, ForbiddenPaths: []string{".git", ".env"}, Effects: []string{"filesystem"},
	}}}
	compiled, err := semantic.Compile(requirements, acceptance, implementation)
	if err != nil {
		t.Fatal(err)
	}
	scope := contract.ScopeProposal{
		Version: contract.Version, ID: "scope-1", ProjectRoot: "C:/fixture", SnapshotSHA256: "snapshot",
		ReadPaths: []string{"string_tools.py", "test_string_tools.py"}, WritePaths: []string{"string_tools.py"}, CommandIDs: []string{"test"}, Risk: contract.ScopeLow,
	}
	return compiled, scope
}

func TestProjectExecutionUsesCanonicalProgramAsAuthority(t *testing.T) {
	compiled, scope := canonicalProjectionInput(t)
	program, manifest, err := ProjectExecution(compiled, scope)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.SemanticSHA256 != compiled.SemanticSHA256 || manifest.AuditSHA256 != compiled.AuditSHA256 {
		t.Fatalf("projection lost canonical hashes: %#v", manifest)
	}
	if len(program.Capabilities) != 1 || len(program.Capabilities[0].WritePaths) != 1 || program.Capabilities[0].WritePaths[0] != "string_tools.py" {
		t.Fatalf("unexpected projected capability: %#v", program.Capabilities)
	}
	if len(program.Assertions) != 1 || program.Assertions[0].CommandID != "test" {
		t.Fatalf("unexpected projected assertions: %#v", program.Assertions)
	}
}

func TestProjectExecutionRejectsScopeWiderThanCanonicalProgram(t *testing.T) {
	compiled, scope := canonicalProjectionInput(t)
	scope.WritePaths = append(scope.WritePaths, "unapproved.py")
	if _, _, err := ProjectExecution(compiled, scope); err == nil {
		t.Fatal("scope wider than canonical program was accepted")
	}
}
