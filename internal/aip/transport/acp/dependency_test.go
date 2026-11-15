package acp

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTransportExcludesLegacyACPAndController(t *testing.T) {
	goName := "go"
	if runtime.GOOS == "windows" {
		goName += ".exe"
	}
	command := exec.Command(filepath.Join(runtime.GOROOT(), "bin", goName), "list", "-deps", ".")
	data, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, data)
	}
	for _, dependency := range strings.Fields(string(data)) {
		switch dependency {
		case "reasonix/internal/acp", "reasonix/internal/control", "reasonix/internal/boot":
			t.Fatalf("AIP ACP transport imports legacy product owner %s", dependency)
		}
	}
}
