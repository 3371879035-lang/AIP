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
