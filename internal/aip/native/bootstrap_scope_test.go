package native

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
)

func TestBootstrapExperimentScopeAllowsOnlyExactNewExperimentFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "experiments", "platform"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("platform root"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "experiments", "platform", "README.md"), []byte("platform"), 0o600); err != nil {
		t.Fatal(err)
	}
	inspection, err := aipruntime.InspectProject(root)
	if err != nil {
		t.Fatal(err)
	}
	request := "Implement the experiment.\n" +
		"AIP bootstrap create paths (exact): experiments/unified_memory_moe/memory_moe.py, experiments/unified_memory_moe/test_memory_moe.py, experiments/unified_memory_moe/README.md\n" +
		"AIP bootstrap read paths (exact): README.md\n" +
		"AIP bootstrap verification: python -m unittest discover -s experiments/unified_memory_moe"
	inspection, err = applyBootstrapVerificationContract(inspection, request)
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := deriveScopeForFrozenIntent(inspection, contract.IntentDraft{RawRequest: request})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(discovery.Candidate.CreatePaths, []string{"experiments/unified_memory_moe/README.md", "experiments/unified_memory_moe/memory_moe.py", "experiments/unified_memory_moe/test_memory_moe.py"}) {
		t.Fatalf("create scope = %#v", discovery.Candidate.CreatePaths)
	}
	if !slices.Equal(discovery.Candidate.ReadPaths, []string{"README.md"}) || discovery.Commands[0].ID != "bootstrap-unittest" {
		t.Fatalf("bootstrap discovery = %#v", discovery)
	}
}

func TestBootstrapExperimentScopeRejectsDirectoryWildcards(t *testing.T) {
	_, enabled, err := bootstrapExperimentContractFromRequest("AIP bootstrap create paths (exact): experiments/demo/*.py\nAIP bootstrap read paths (exact): README.md\nAIP bootstrap verification: python -m unittest")
	if !enabled || err == nil {
		t.Fatalf("wildcard contract enabled=%t err=%v", enabled, err)
	}
}

func TestBootstrapExperimentContractForcesProgrammingRoute(t *testing.T) {
	request := "discussion only\n" +
		"AIP bootstrap create paths (exact): experiments/demo/main.py\n" +
		"AIP bootstrap read paths (exact): README.md\n" +
		"AIP bootstrap verification: python -m unittest"
	if !(&Coordinator{}).ShouldHandle(request) {
		t.Fatal("valid bootstrap contract did not enter AIP")
	}
	route, err := routeForRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	if route.Kind != scope.RouteProgramming || route.Reason != "bootstrap-experiment-contract" {
		t.Fatalf("route = %#v, want bootstrap programming route", route)
	}
}

func TestInvalidBootstrapExperimentContractCannotEnterAIP(t *testing.T) {
	request := "AIP bootstrap create paths (exact): experiments/demo/*.py\n" +
		"AIP bootstrap read paths (exact): README.md\n" +
		"AIP bootstrap verification: python -m unittest"
	if (&Coordinator{}).ShouldHandle(request) {
		t.Fatal("invalid bootstrap contract entered AIP")
	}
	if _, err := routeForRequest(request); err == nil {
		t.Fatal("invalid bootstrap contract did not return an error")
	}
}
