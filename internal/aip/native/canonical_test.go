package native

import (
	"slices"
	"testing"

	"reasonix/internal/aip/contract"
)

func TestBuilderScopeKeepsFrozenPublicTestsReadOnly(t *testing.T) {
	scope := contract.ScopeProposal{
		ID:          "scope",
		ReadPaths:   []string{"README.md"},
		WritePaths:  []string{"existing.go", "test_existing.go"},
		CreatePaths: []string{"feature.go", "test_feature.go"},
		CommandIDs:  []string{"test"},
	}
	worker := builderScopeWithReadOnlyPublicTests(scope, []string{"test_existing.go", "test_feature.go"})
	if !slices.Equal(worker.WritePaths, []string{"existing.go"}) || !slices.Equal(worker.CreatePaths, []string{"feature.go"}) {
		t.Fatalf("builder authority retained verifier-owned tests: %+v", worker)
	}
	if !slices.Equal(worker.ReadPaths, []string{"README.md", "test_existing.go", "test_feature.go"}) {
		t.Fatalf("builder could not read public acceptance tests: %+v", worker)
	}
	if !slices.Equal(scope.WritePaths, []string{"existing.go", "test_existing.go"}) || !slices.Equal(scope.CreatePaths, []string{"feature.go", "test_feature.go"}) {
		t.Fatalf("delivery scope was mutated: %+v", scope)
	}
}
