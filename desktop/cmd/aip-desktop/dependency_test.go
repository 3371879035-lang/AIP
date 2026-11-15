package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAIPDesktopEntryExcludesLegacyProductOwners(t *testing.T) {
	goName := "go"
	if runtime.GOOS == "windows" {
		goName += ".exe"
	}
	command := exec.Command(filepath.Join(runtime.GOROOT(), "bin", goName), "list", "-deps", ".")
	data, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("inspect AIP desktop dependencies: %v\n%s", err, data)
	}
	for _, dependency := range strings.Fields(string(data)) {
		switch dependency {
		case "reasonix/internal/boot", "reasonix/internal/control", "reasonix/internal/recovery", "reasonix/desktop":
			t.Fatalf("AIP desktop imports legacy product owner %s", dependency)
		}
	}
}
