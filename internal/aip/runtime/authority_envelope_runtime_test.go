package runtime

import (
	"slices"
	"testing"

	"reasonix/internal/aip/contract"
)

func TestValidateChangesWithAuthorityAllowsOnlyBoundedDynamicPaths(t *testing.T) {
	paths, findings := ValidateChangesWithAuthority([]WorkspaceChange{
		{Status: " M", Path: "src/existing.go"},
		{Status: "??", Path: "src/new.go"},
		{Status: "??", Path: "src/private/key.go"},
		{Status: "??", Path: "outside.go"},
	}, contract.ScopeProposal{}, contract.AuthorityEnvelope{
		WriteRoots: []string{"src"}, CreateRoots: []string{"src"}, DeniedRoots: []string{"src/private"},
	})
	if !slices.Equal(paths, []string{"outside.go", "src/existing.go", "src/new.go", "src/private/key.go"}) {
		t.Fatalf("paths = %#v", paths)
	}
	if !slices.Equal(findings, []string{"unauthorized_create:outside.go", "unauthorized_create:src/private/key.go"}) {
		t.Fatalf("findings = %#v", findings)
	}
}

func TestValidateChangesWithAuthorityAllowsAuthorizedCheckpointOutsideMethodProjection(t *testing.T) {
	_, findings := ValidateChangesWithAuthority([]WorkspaceChange{
		{Status: "??", Path: "checkpoints/model.ckpt.json"},
	}, contract.ScopeProposal{CreatePaths: []string{"memory_recall.py", "train.py"}}, contract.AuthorityEnvelope{
		CreateRoots: []string{"."},
	})
	if len(findings) != 0 {
		t.Fatalf("directory-authorized checkpoint was rejected: %#v", findings)
	}
}
