package product_test

import (
	"path/filepath"
	"testing"

	"reasonix/internal/aip/product"
)

func TestLayoutWritesOnlyUnderExplicitAIPHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "aip-home")
	layout, err := product.ResolveLayout(home)
	if err != nil {
		t.Fatal(err)
	}
	if layout.Home != filepath.Clean(home) {
		t.Fatalf("home = %q", layout.Home)
	}
	for name, path := range map[string]string{
		"state": layout.StateRoot, "candidates": layout.CandidateRoot, "conversations": layout.ConversationRoot,
	} {
		relative, err := filepath.Rel(layout.Home, path)
		if err != nil || relative == "." || relative == ".." || filepath.IsAbs(relative) || len(relative) >= 3 && relative[:3] == ".."+string(filepath.Separator) {
			t.Fatalf("%s path %q escaped AIP home %q", name, path, layout.Home)
		}
	}
}

func TestDefaultHomeUsesAIPHomeAndIgnoresLegacyHome(t *testing.T) {
	aipHome := filepath.Join(t.TempDir(), "aip")
	legacyHome := filepath.Join(t.TempDir(), "legacy")
	t.Setenv("AIP_HOME", aipHome)
	t.Setenv("REASONIX_HOME", legacyHome)
	got, err := product.DefaultHome()
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Clean(aipHome) {
		t.Fatalf("DefaultHome = %q, want %q", got, filepath.Clean(aipHome))
	}
}
