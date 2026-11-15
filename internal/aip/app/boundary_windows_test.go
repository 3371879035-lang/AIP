//go:build windows

package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfiguredBoundaryNeverFallsBackForInvalidCredentials(t *testing.T) {
	root := t.TempDir()
	boundary, err := configuredBoundary(root)
	if err != nil || boundary != nil {
		t.Fatal("unprovisioned state changed", err)
	}
	if err := os.WriteFile(filepath.Join(root, "execution-identity.json"), []byte(`{"PasswordProtected":"not-a-valid-protected-value"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if boundary, err := configuredBoundary(root); err == nil || boundary != nil {
		t.Fatal("invalid configured identity fell back to Host")
	}
}
