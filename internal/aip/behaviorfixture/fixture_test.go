package behaviorfixture

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	aipruntime "reasonix/internal/aip/runtime"
)

func TestWriteIsDeterministicAndBaselineCommandsPass(t *testing.T) {
	for _, kind := range []Kind{Web, Windows} {
		t.Run(string(kind), func(t *testing.T) {
			left, right := filepath.Join(t.TempDir(), "left"), filepath.Join(t.TempDir(), "right")
			first, err := Write(left, kind, 4317)
			if err != nil {
				t.Fatal(err)
			}
			second, err := Write(right, kind, 4317)
			if err != nil {
				t.Fatal(err)
			}
			leftSnapshot, err := aipruntime.SnapshotProject(left, nil)
			if err != nil {
				t.Fatal(err)
			}
			rightSnapshot, err := aipruntime.SnapshotProject(right, nil)
			if err != nil {
				t.Fatal(err)
			}
			if leftSnapshot.SHA256 != rightSnapshot.SHA256 || first.Request != second.Request {
				t.Fatalf("fixture is not deterministic: %s != %s", leftSnapshot.SHA256, rightSnapshot.SHA256)
			}
			inspection, err := aipruntime.InspectProject(left)
			if err != nil {
				t.Fatal(err)
			}
			if len(inspection.Commands) != 1 {
				t.Fatalf("trusted commands = %+v", inspection.Commands)
			}
			commands := append([]aipruntime.CommandSpec(nil), inspection.Commands...)
			commands[0].EnforceSandbox = false // Unit test binaries do not expose the CLI helper dispatch route.
			results, err := aipruntime.RunCommands(context.Background(), left, commands)
			if err != nil || len(results) != 1 || results[0].ExitCode != 0 {
				t.Fatalf("baseline command = %+v, %v", results, err)
			}
			if _, err := os.Stat(filepath.Join(left, ".aip", "project.yaml")); err != nil {
				t.Fatal("trusted observation config missing")
			}
		})
	}
}

func TestFixturesContainAnObservableOldBehaviorFailure(t *testing.T) {
	webRoot := t.TempDir()
	web, err := Write(webRoot, Web, 4318)
	if err != nil {
		t.Fatal(err)
	}
	webSource, _ := os.ReadFile(filepath.Join(webRoot, web.ImplementationPath))
	if !strings.Contains(string(webSource), `return "Access denied"`) || !strings.Contains(web.CorrectedSource, `return "Welcome, student"`) {
		t.Fatalf("web old/corrected behavior is not explicit")
	}

	windowsRoot := t.TempDir()
	windows, err := Write(windowsRoot, Windows, 0)
	if err != nil {
		t.Fatal(err)
	}
	windowsSource, _ := os.ReadFile(filepath.Join(windowsRoot, windows.ImplementationPath))
	if !strings.Contains(string(windowsSource), "$script:count += 2") || !strings.Contains(windows.CorrectedSource, "$script:count++") {
		t.Fatalf("Windows old/corrected behavior is not explicit")
	}
}

func TestWriteRejectsUnknownKind(t *testing.T) {
	if _, err := Write(t.TempDir(), Kind("unknown"), 0); err == nil {
		t.Fatal("unknown fixture kind was accepted")
	}
}
