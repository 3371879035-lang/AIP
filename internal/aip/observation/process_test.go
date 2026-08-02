package observation

import (
	"path/filepath"
	"testing"
)

func TestResolveProcessExecutableKeepsBareCommandsAndContainsRelativePaths(t *testing.T) {
	root := t.TempDir()
	if got, err := resolveProcessExecutable(root, "node"); err != nil || got != "node" {
		t.Fatalf("bare command = %q, %v", got, err)
	}
	got, err := resolveProcessExecutable(root, filepath.Join("bin", "app.exe"))
	if err != nil || got != filepath.Join(root, "bin", "app.exe") {
		t.Fatalf("relative executable = %q, %v", got, err)
	}
	if _, err := resolveProcessExecutable(root, filepath.Join("..", "outside.exe")); err == nil {
		t.Fatal("escaping relative executable was accepted")
	}
}
