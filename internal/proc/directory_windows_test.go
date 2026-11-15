//go:build windows

package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeepLaunchDirectoryPreservesTargetAndCleanup(t *testing.T) {
	root := t.TempDir()
	for len(root) < 300 {
		root = filepath.Join(root, strings.Repeat("directory", 3))
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	directory, close, err := PrepareLaunchDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	defer close()
	before, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	alias, err := os.Stat(directory)
	if err != nil || !os.SameFile(before, alias) {
		t.Fatal("different working directory selected", err)
	}
	child := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/D", "/C", "echo native-directory>result.txt")
	child.Dir = directory
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("actual launch failed: %s %v", out, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "result.txt")); err != nil || !strings.Contains(string(data), "native-directory") {
		t.Fatal("launch wrote outside original directory", err)
	}
	close()
	if _, err := os.Lstat(directory); !os.IsNotExist(err) {
		t.Fatal("launch alias was not removed", err)
	}
	if _, err := os.Stat(filepath.Join(root, "result.txt")); err != nil {
		t.Fatal("cleanup removed target content", err)
	}
}

func TestOrdinaryLaunchDirectoryDoesNotCreateAlias(t *testing.T) {
	root := t.TempDir()
	directory, close, err := PrepareLaunchDirectory(root)
	if err != nil || directory != root {
		t.Fatal(directory, err)
	}
	close()
	if _, err := os.Stat(root); err != nil {
		t.Fatal(err)
	}
}
