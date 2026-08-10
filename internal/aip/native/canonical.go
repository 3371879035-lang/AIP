package native

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
)

// compileCanonicalExecution freezes the language-level program first and only
// then derives the compatibility runtime view. There is deliberately no path
// from an untyped legacy Program back into the canonical source.
func compileCanonicalExecution(intent contract.IntentDraft, acceptance contract.AcceptanceBundle, approvedScope contract.ScopeProposal) (semantic.CompileResult, contract.Program, aipruntime.ProjectionManifest, error) {
	targetBehavior := make([]string, 0, len(intent.Requirements))
	for _, requirement := range intent.Requirements {
		targetBehavior = append(targetBehavior, requirement.ID)
	}
	implementation := semantic.Implementation{
		Kind: "repository_change",
		Repository: []semantic.RepositoryChange{{
			ID:             "repository-change",
			TargetBehavior: targetBehavior,
			ReadPaths:      approvedScope.ReadPaths,
			WritePaths:     approvedScope.WritePaths,
			CreatePaths:    approvedScope.CreatePaths,
			ForbiddenPaths: []string{".git", ".env"},
			Effects:        []string{"filesystem"},
		}},
	}
	compiled, err := semantic.FromAcceptanceBundle(intent, acceptance, implementation)
	if err != nil {
		return semantic.CompileResult{}, contract.Program{}, aipruntime.ProjectionManifest{}, err
	}
	execution, manifest, err := aipruntime.ProjectExecution(compiled, approvedScope)
	if err != nil {
		return semantic.CompileResult{}, contract.Program{}, aipruntime.ProjectionManifest{}, err
	}
	return compiled, execution, manifest, nil
}

func scopeWithPublicTests(scope contract.ScopeProposal, sourceRoot string, testPaths []string) (contract.ScopeProposal, error) {
	execution := contract.NormalizeScope(scope)
	for _, path := range contract.NormalizeStrings(testPaths) {
		if filepath.IsAbs(path) {
			return contract.ScopeProposal{}, fmt.Errorf("public acceptance path must be relative: %s", path)
		}
		full := filepath.Join(sourceRoot, filepath.FromSlash(path))
		rel, err := filepath.Rel(sourceRoot, full)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return contract.ScopeProposal{}, fmt.Errorf("public acceptance path escapes project: %s", path)
		}
		info, err := os.Lstat(full)
		switch {
		case err == nil && info.Mode().IsRegular():
			execution.WritePaths = append(execution.WritePaths, path)
		case os.IsNotExist(err):
			execution.CreatePaths = append(execution.CreatePaths, path)
		case err != nil:
			return contract.ScopeProposal{}, err
		default:
			return contract.ScopeProposal{}, fmt.Errorf("public acceptance path is not a regular file: %s", path)
		}
	}
	return contract.NormalizeScope(execution), nil
}

// builderScopeWithReadOnlyPublicTests converts the user-approved delivery
// scope into L3 authority. Verifier-owned public tests stay visible as normal
// engineering evidence but are not writable by the Builder that must satisfy
// them. Hidden overlays never enter this scope.
func builderScopeWithReadOnlyPublicTests(scope contract.ScopeProposal, testPaths []string) contract.ScopeProposal {
	excluded := make(map[string]struct{}, len(testPaths))
	for _, path := range contract.NormalizeStrings(testPaths) {
		excluded[path] = struct{}{}
	}
	filter := func(paths []string) []string {
		kept := make([]string, 0, len(paths))
		for _, path := range contract.NormalizeStrings(paths) {
			if _, isFrozenTest := excluded[path]; !isFrozenTest {
				kept = append(kept, path)
			}
		}
		return kept
	}
	worker := contract.NormalizeScope(scope)
	worker.WritePaths = filter(worker.WritePaths)
	worker.CreatePaths = filter(worker.CreatePaths)
	worker.ReadPaths = append(worker.ReadPaths, contract.NormalizeStrings(testPaths)...)
	return contract.NormalizeScope(worker)
}
