package cli

import (
	"bytes"
	"strings"
	"testing"

	"reasonix/internal/config"
	"reasonix/internal/telemetry"
)

func TestAIPProductIdentityHasNoEnvironmentFallback(t *testing.T) {
	t.Setenv("AIP_PRODUCT_SURFACE", "")
	if !aipProductSurfaceEnabled() {
		t.Fatal("AIP product surface must be enabled for this distribution")
	}
	if got := assistantProductName(); got != "AIP" {
		t.Fatalf("assistantProductName() = %q, want AIP", got)
	}
	if got := cliCommandName(); got != "aip" {
		t.Fatalf("cliCommandName() = %q, want aip", got)
	}
}

func TestProductSurfaceTextRemovesLegacyIdentity(t *testing.T) {
	got := productSurfaceText("Reasonix uses reasonix.toml and .reasonix")
	if got != "AIP uses aip.toml and .aip" {
		t.Fatalf("productSurfaceText() = %q", got)
	}
}

func TestAIPNeverStartsUpstreamCLITelemetry(t *testing.T) {
	previousStart := startCLITelemetryReporter
	t.Cleanup(func() { startCLITelemetryReporter = previousStart })
	startCLITelemetryReporter = func(telemetry.Options) *telemetry.Reporter {
		t.Fatal("AIP attempted to start the upstream telemetry reporter")
		return nil
	}

	var out, errOut bytes.Buffer
	got := startCLITelemetryWithIO(config.Default(), telemetry.Options{
		Version: "v1.0.0-alpha.5", Interactive: true, CLIMode: "tui",
	}, strings.NewReader("yes\n"), &out, &errOut)
	if got != nil || out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("AIP telemetry start = %p, stdout=%q, stderr=%q", got, out.String(), errOut.String())
	}
}

func TestAIPTopLevelRemoteCommandIsDisabled(t *testing.T) {
	_, errOut := captureCLIOutput(t, func() {
		if rc := Run([]string{"remote", "list"}, "v1.0.0-alpha.5"); rc != 1 {
			t.Fatalf("aip remote rc = %d, want 1", rc)
		}
	})
	if !strings.Contains(errOut, aipRemoteRuntimeDisabled) {
		t.Fatalf("aip remote error = %q", errOut)
	}
}
