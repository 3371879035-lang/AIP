package native

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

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
	inspection.Commands[0].ExecutableOverride = filepath.Join(root, ".toolchains", "python.exe")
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
	if discovery.Commands[0].ExecutableOverride != inspection.Commands[0].ExecutableOverride {
		t.Fatalf("bootstrap discovery lost managed Python pin: %#v", discovery.Commands[0])
	}
}

func TestBootstrapExperimentScopeFreezesBoundedSmokeSeparately(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("platform root"), 0o600); err != nil {
		t.Fatal(err)
	}
	inspection, err := aipruntime.InspectProject(root)
	if err != nil {
		t.Fatal(err)
	}
	request := "Implement and run the experiment.\n" +
		"AIP bootstrap create paths (exact): experiments/demo/run_platform_smoke.py, experiments/demo/test_demo.py\n" +
		"AIP bootstrap read paths (exact): README.md\n" +
		"AIP bootstrap verification: python -m unittest discover -s experiments/demo\n" +
		"AIP bootstrap smoke verification: python experiments/demo/run_platform_smoke.py"
	inspection, err = applyBootstrapVerificationContract(inspection, request)
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := deriveScopeForFrozenIntent(inspection, contract.IntentDraft{RawRequest: request})
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := []string{"bootstrap-smoke", "bootstrap-unittest"}
	if !slices.Equal(discovery.Candidate.CommandIDs, wantIDs) {
		t.Fatalf("command ids = %#v, want %#v", discovery.Candidate.CommandIDs, wantIDs)
	}
	if len(discovery.Commands) != 2 || discovery.Commands[1].Command != "python experiments/demo/run_platform_smoke.py" {
		t.Fatalf("commands = %#v", discovery.Commands)
	}
	if discovery.Commands[1].Timeout != 15*time.Minute {
		t.Fatalf("bootstrap smoke timeout = %s, want 15m", discovery.Commands[1].Timeout)
	}
	if !bootstrapScopeExplicitlyAuthorized(request, contract.ScopeProposal{
		Risk:        contract.ScopeMedium,
		ReadPaths:   []string{"README.md"},
		CreatePaths: []string{"experiments/demo/run_platform_smoke.py", "experiments/demo/test_demo.py"},
		CommandIDs:  wantIDs,
	}) {
		t.Fatal("exact two-command bootstrap proposal was not recognized")
	}
}

func TestBootstrapExperimentScopeRejectsSmokeOutsideCreateScope(t *testing.T) {
	request := "AIP bootstrap create paths (exact): experiments/demo/test_demo.py\n" +
		"AIP bootstrap read paths (exact): README.md\n" +
		"AIP bootstrap verification: python -m unittest discover -s experiments/demo\n" +
		"AIP bootstrap smoke verification: python scripts/unapproved.py"
	_, enabled, err := bootstrapExperimentContractFromRequest(request)
	if !enabled || err == nil {
		t.Fatalf("out-of-scope smoke enabled=%t err=%v", enabled, err)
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

func TestBootstrapScopeExplicitAuthorizationRequiresExactProposal(t *testing.T) {
	request := "AIP bootstrap create paths (exact): experiments/demo/main.py, experiments/demo/README.md\n" +
		"AIP bootstrap read paths (exact): README.md\n" +
		"AIP bootstrap verification: python -m unittest discover -s experiments/demo"
	proposal := contract.ScopeProposal{
		Risk: contract.ScopeMedium, ReadPaths: []string{"README.md"},
		CreatePaths: []string{"experiments/demo/README.md", "experiments/demo/main.py"},
		CommandIDs:  []string{"bootstrap-unittest"},
	}
	if !bootstrapScopeExplicitlyAuthorized(request, proposal) {
		t.Fatal("exact bootstrap proposal was not recognized as user-authorized")
	}
	proposal.CreatePaths = append(proposal.CreatePaths, "experiments/demo/extra.py")
	if bootstrapScopeExplicitlyAuthorized(request, proposal) {
		t.Fatal("expanded bootstrap proposal was auto-authorized")
	}
	proposal.CreatePaths = []string{"experiments/demo/README.md", "experiments/demo/main.py"}
	proposal.WritePaths = []string{"README.md"}
	if bootstrapScopeExplicitlyAuthorized(request, proposal) {
		t.Fatal("bootstrap proposal that writes an existing file was auto-authorized")
	}
}
