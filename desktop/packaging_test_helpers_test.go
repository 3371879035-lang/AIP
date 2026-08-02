package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func bashTestPath(t *testing.T, path string) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return path
	}

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("find bash: %v", err)
	}
	systemBash := filepath.Join(os.Getenv("SystemRoot"), "System32", "bash.exe")
	if !strings.EqualFold(filepath.Clean(bash), filepath.Clean(systemBash)) {
		return filepath.ToSlash(path)
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("resolve bash test path %q: %v", path, err)
	}
	volume := filepath.VolumeName(abs)
	if len(volume) != 2 || volume[1] != ':' {
		t.Fatalf("convert Windows path for WSL bash: unsupported volume %q", volume)
	}
	rest := strings.TrimPrefix(filepath.ToSlash(abs), filepath.ToSlash(volume))
	return "/mnt/" + strings.ToLower(volume[:1]) + "/" + strings.TrimPrefix(rest, "/")
}
